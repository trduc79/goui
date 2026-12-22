package radar

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

// probes.json (docs/plan-radar.md 6.11.4): how each dataset is observed, written
// down instead of guessed at run time. A probe names a target alias the helper
// resolves from its own allowlist, so it can never name a path, host or table
// the operator did not allow. The file is installed on the remote by a person.

// Complete is the rule that says a file is whole.
type Complete struct {
	Stable string `json:"stable,omitempty"` // size and time unchanged this long
	Marker string `json:"marker,omitempty"` // a marker file that must exist
}

// Probe is one entry.
type Probe struct {
	ID       string   `json:"id"`
	DS       string   `json:"ds"`
	Kind     string   `json:"kind"`   // fs, blob, s3, sftp, sharepoint, delta, snowflake, sql, feed
	Target   string   `json:"target"` // an alias of the helper's allowlist
	Match    string   `json:"match,omitempty"`
	Prefix   string   `json:"prefix,omitempty"`
	Table    string   `json:"table,omitempty"`
	Time     string   `json:"time"` // fs.arrived, blob.last_modified, delta.commit, col.max:<col>, ...
	Fallback string   `json:"fallback,omitempty"`
	Complete Complete `json:"complete,omitempty"`
	Period   string   `json:"period,omitempty"`
	Cross    string   `json:"cross,omitempty"`
}

// ProbeFile is probes.json.
type ProbeFile struct {
	Probes []Probe `json:"probes"`
}

var probeKinds = map[string]bool{
	"fs": true, "blob": true, "s3": true, "sftp": true, "sharepoint": true,
	"delta": true, "snowflake": true, "sql": true, "feed": true,
}

var probeTimes = map[string]bool{
	"fs.arrived": true, "fs.created": true, "fs.modified": true,
	"blob.last_modified": true, "blob.created": true, "blob.metrics": true,
	"s3.last_modified": true, "sftp.mtime": true, "delta.commit": true,
	"snowflake.last_altered": true, "adf.activity.end": true, "dbx.task.end": true,
}

// validProbeTime accepts the fixed names and the prefixed ones (col.max:x,
// marker:x).
func validProbeTime(s string) bool {
	if probeTimes[s] {
		return true
	}
	return strings.HasPrefix(s, "col.max:") || strings.HasPrefix(s, "marker:")
}

// LoadProbes reads and validates probes.json against the target aliases.
func LoadProbes(path string, targets map[string]bool) (*ProbeFile, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var pf ProbeFile
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&pf); err != nil {
		return nil, fmt.Errorf("probes.json: %w", err)
	}
	seen := map[string]bool{}
	for i, p := range pf.Probes {
		if err := p.Validate(targets); err != nil {
			return nil, fmt.Errorf("probes.json[%d]: %w", i, err)
		}
		if seen[p.ID] {
			return nil, fmt.Errorf("probes.json: probe %q is given twice", p.ID)
		}
		seen[p.ID] = true
	}
	return &pf, nil
}

// Validate checks one probe.
func (p Probe) Validate(targets map[string]bool) error {
	if p.ID == "" || p.DS == "" {
		return fmt.Errorf("a probe needs an id and a ds")
	}
	if !probeKinds[p.Kind] {
		return fmt.Errorf("%s: kind=%q is not one of fs, blob, s3, sftp, sharepoint, delta, snowflake, sql, feed", p.ID, p.Kind)
	}
	if p.Target == "" || !targets[p.Target] {
		return fmt.Errorf("%s: target=%q is not an alias of the helper's allowlist", p.ID, p.Target)
	}
	if !validProbeTime(p.Time) {
		return fmt.Errorf("%s: time=%q is not a known timestamp", p.ID, p.Time)
	}
	if p.Fallback != "" && !validProbeTime(p.Fallback) {
		return fmt.Errorf("%s: fallback=%q is not a known timestamp", p.ID, p.Fallback)
	}
	if p.Complete.Stable != "" {
		if d, err := time.ParseDuration(p.Complete.Stable); err != nil || d <= 0 {
			return fmt.Errorf("%s: complete.stable=%q is not a duration", p.ID, p.Complete.Stable)
		}
	}
	if p.Match != "" {
		if _, err := regexp.Compile(patternRe(p.Match)); err != nil {
			return fmt.Errorf("%s: match=%q: %v", p.ID, p.Match, err)
		}
	}
	return nil
}

// For returns the probes of one dataset.
func (pf *ProbeFile) For(ds string) []Probe {
	var out []Probe
	for _, p := range pf.Probes {
		if p.DS == ds {
			out = append(out, p)
		}
	}
	return out
}

// ByID returns one probe.
func (pf *ProbeFile) ByID(id string) (Probe, bool) {
	for _, p := range pf.Probes {
		if p.ID == id {
			return p, true
		}
	}
	return Probe{}, false
}

// patternRe turns a name pattern ({yyyy}, {MM}, {dd}, {HH}, {mm}, {runid},
// {guid}, {n}) into an anchored regular expression.
func patternRe(pattern string) string {
	re := regexp.QuoteMeta(pattern)
	for _, tok := range []struct{ p, r string }{
		{"{yyyy}", `\d{4}`}, {"{MM}", `\d{2}`}, {"{dd}", `\d{2}`}, {"{HH}", `\d{2}`}, {"{mm}", `\d{2}`},
		{"{runid}", `[A-Za-z0-9_-]+`}, {"{guid}", `[0-9a-fA-F-]{36}`}, {"{n}", `\d+`},
	} {
		re = strings.ReplaceAll(re, regexp.QuoteMeta(tok.p), tok.r)
	}
	return "^" + re + "$"
}

// MatchName says whether a file name fits a probe's match pattern.
func (p Probe) MatchName(name string) bool {
	if p.Match == "" {
		return true
	}
	ok, _ := regexp.MatchString(patternRe(p.Match), name)
	return ok
}

// Feed remembers where a cheap shared source stopped (a cursor), so a watch
// tick asks only for what is new.
type Feed struct {
	Name   string
	Cursor string
	At     time.Time
}

// Feeds are the cursors of the feeds in use.
type Feeds struct {
	feeds map[string]*Feed
}

// NewFeeds makes an empty cursor set.
func NewFeeds() *Feeds { return &Feeds{feeds: map[string]*Feed{}} }

// Advance moves a feed's cursor forward. An empty cursor keeps the old one,
// and the time only moves forward, so a replayed older record cannot rewind it.
func (f *Feeds) Advance(name, cursor string, at time.Time) {
	if f.feeds == nil {
		f.feeds = map[string]*Feed{}
	}
	cur := f.feeds[name]
	if cur == nil {
		f.feeds[name] = &Feed{Name: name, Cursor: cursor, At: at}
		return
	}
	if cursor != "" {
		cur.Cursor = cursor
	}
	if at.After(cur.At) {
		cur.At = at
	}
}

// Cursor returns a feed's cursor and when it was last read.
func (f *Feeds) Cursor(name string) (string, time.Time, bool) {
	cur, ok := f.feeds[name]
	if !ok {
		return "", time.Time{}, false
	}
	return cur.Cursor, cur.At, true
}

// Due says whether a feed should be read again: it never was, or every has
// passed since the last read.
func (f *Feeds) Due(name string, every time.Duration, at time.Time) bool {
	_, last, ok := f.Cursor(name)
	return !ok || at.Sub(last) >= every
}
