package radar

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Running the probes (docs/plan-radar.md 6.11.4, 6.11.6): a probe names a
// target alias; the helper resolves it from its own allowlist, and one Prober
// per kind reads metadata only. Each kind has a fake for tests.

// Target is one allowed place a probe may read.
type Target struct {
	Alias string
	Kind  string // fs, blob, sql
	Root  string // fs: the folder; blob: account/container; sql: the server alias
}

// Targets is the helper's allowlist, by alias.
type Targets map[string]Target

// Observation is what one probe saw of one object.
type Observation struct {
	Key      string    `json:"key"`
	T        time.Time `json:"t"`
	How      string    `json:"how"`
	Prec     byte      `json:"prec"` // s, m, d
	Size     int64     `json:"size,omitempty"`
	Complete bool      `json:"complete,omitempty"`
}

// Prober reads one target kind. The blob and sql ones live in the parent shellx
// package, which owns those families.
type Prober interface {
	Probe(ctx context.Context, p Probe, t Target, period string) ([]Observation, error)
}

// FsProbe reads file attributes on a local or network folder.
type FsProbe struct{}

// Probe lists the target folder, keeps the names that match the probe, and
// reports the modification time and size of each. Marker completeness checks
// for the marker file next to the object.
func (FsProbe) Probe(ctx context.Context, p Probe, t Target, period string) ([]Observation, error) {
	if p.Prefix != "" && !filepath.IsLocal(filepath.FromSlash(p.Prefix)) {
		return nil, fmt.Errorf("%s: prefix must stay within its target", p.ID)
	}
	dir := filepath.Join(t.Root, filepath.FromSlash(strings.Trim(p.Prefix, "/")))
	root, err := filepath.EvalSymlinks(t.Root)
	if err != nil {
		return nil, err
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || (rel != "." && !filepath.IsLocal(rel)) {
		return nil, fmt.Errorf("%s: prefix resolves outside its target", p.ID)
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []Observation
	for _, e := range ents {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if e.IsDir() || !p.MatchName(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return nil, fmt.Errorf("%s: reading file attributes: %w", p.ID, err)
		}
		obs := Observation{
			Key:  filepath.ToSlash(filepath.Join(strings.Trim(p.Prefix, "/"), e.Name())),
			T:    arrivalTime(info),
			How:  p.Time,
			Prec: 's',
			Size: info.Size(),
		}
		if p.Complete.Stable != "" {
			stable, err := time.ParseDuration(p.Complete.Stable)
			if err != nil {
				return nil, fmt.Errorf("%s: invalid stable duration: %w", p.ID, err)
			}
			if time.Since(info.ModTime()) < stable {
				out = append(out, obs)
				continue
			}
		}
		if p.Complete.Marker != "" {
			marker := filepath.Join(dir, strings.ReplaceAll(p.Complete.Marker, "{name}", e.Name()))
			if _, err := os.Stat(marker); err == nil {
				obs.Complete = true
			} else if !os.IsNotExist(err) {
				return nil, fmt.Errorf("%s: reading completeness marker: %w", p.ID, err)
			}
		} else {
			obs.Complete = true // a file with no completeness rule is taken as it is
		}
		out = append(out, obs)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].T.Equal(out[j].T) {
			return out[i].T.Before(out[j].T)
		}
		return out[i].Key < out[j].Key
	})
	return out, nil
}

// RunProbes runs every probe of a dataset and returns the observations, each
// with the probe id that made it.
func RunProbes(ctx context.Context, pf *ProbeFile, ds string, targets Targets, probers map[string]Prober, period string) ([]Observation, error) {
	var out []Observation
	for _, p := range pf.For(ds) {
		t, ok := targets[p.Target]
		if !ok || t.Alias != p.Target {
			return nil, fmt.Errorf("%s: target %q is not allowed", p.ID, p.Target)
		}
		pr, ok := probers[p.Kind]
		if !ok {
			return nil, fmt.Errorf("%s: no prober for kind %q on this helper", p.ID, p.Kind)
		}
		obs, err := pr.Probe(ctx, p, t, period)
		if err != nil {
			return out, fmt.Errorf("%s: %w", p.ID, err)
		}
		out = append(out, obs...)
	}
	return out, nil
}
