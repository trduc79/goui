package radar

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"time"
)

// OpenRead opens a Radar folder for reading only: no hub lock, because the hub
// may be writing while an MCP tool or the dashboard reads. The logs are
// append-only, so a reader never sees a half-written record as valid (the torn
// last line is cut by Replay).
func OpenRead(dir string) (*Store, error) { return &Store{dir: dir, readOnly: true}, nil }

// Session is what a query tool needs: the map, the timing model and the config.
type Session struct {
	Graph       *Graph
	Timing      *Timing
	Overrides   *Overrides
	Commitments []Commit
	Holidays    *Holidays
	Updates     map[string][]Event
	store       *Store
}

// OpenSession loads a folder read-only. Missing files are empty, as everywhere
// in the config loader.
func OpenSession(dir string) (*Session, error) {
	st, err := OpenRead(dir)
	if err != nil {
		return nil, err
	}
	g, err := LoadGraph(st)
	if err != nil {
		return nil, err
	}
	ov := &Overrides{}
	if err := LoadConfig(filepath.Join(dir, "config", "overrides.json"), ov); err != nil {
		return nil, err
	}
	var cf CommitFile
	if err := LoadConfig(filepath.Join(dir, "config", "commitments.json"), &cf); err != nil {
		return nil, err
	}
	tm := NewTiming()
	if err := st.Replay("runs", func(line []byte) error {
		var r Run
		if err := json.Unmarshal(line, &r); err != nil {
			return err
		}
		tm.Add(r)
		return nil
	}); err != nil {
		return nil, err
	}
	updates := map[string][]Event{}
	if err := st.Replay("updates", func(line []byte) error {
		var event Event
		if err := json.Unmarshal(line, &event); err != nil {
			return err
		}
		updates[event.DS] = append(updates[event.DS], event)
		return nil
	}); err != nil {
		return nil, err
	}
	hol := &Holidays{}
	if err := LoadConfig(filepath.Join(dir, "config", "holidays.json"), hol); err != nil {
		return nil, err
	}
	if err := hol.Prepare(); err != nil {
		return nil, err
	}
	return &Session{Graph: g, Timing: tm, Overrides: ov, Commitments: cf.Commitments, Holidays: hol, Updates: updates, store: st}, nil
}

// Find searches the nodes by key or display name, case-insensitively.
func (s *Session) Find(text string, max int) []Node {
	q := strings.ToLower(strings.TrimSpace(text))
	var out []Node
	if q == "" {
		return out
	}
	for _, n := range s.Graph.Nodes() {
		if strings.Contains(strings.ToLower(n.Key), q) || strings.Contains(strings.ToLower(n.Name), q) {
			out = append(out, n)
			if max > 0 && len(out) >= max {
				break
			}
		}
	}
	return out
}

// Lineage is everything upstream (or downstream) of a node.
func (s *Session) Lineage(key string, up bool, depth int) []string {
	if up {
		return s.Graph.Upstream(key, depth)
	}
	return s.Graph.Downstream(key, depth)
}

// LineageAt is Lineage as the map was at a past time.
func (s *Session) LineageAt(key string, up bool, depth int, at time.Time) []string {
	if up {
		return s.Graph.UpstreamAt(key, depth, at)
	}
	return s.Graph.DownstreamAt(key, depth, at)
}

// ETAReport is one target's expected finish.
type ETAReport struct {
	Target string   `json:"target"`
	ETA    string   `json:"eta"`
	Path   []string `json:"critical_path,omitempty"`
	Slack  *string  `json:"slack,omitempty"` // set when a due time was given
}

// ETA computes a target's expected finish, its critical path and, when due is
// given, the slack (negative means it cannot make it).
func (s *Session) ETA(target string, due, now time.Time) ETAReport {
	rep := ETAReport{Target: target, Path: s.Timing.CriticalPath(s.Graph, target, now)}
	if t, ok := s.Timing.ETA(s.Graph, now)[target]; ok {
		rep.ETA = t.UTC().Format("2006-01-02T15:04:05Z")
	}
	if !due.IsZero() {
		if d, ok := s.Timing.Slack(s.Graph, target, due, now); ok {
			v := d.Round(time.Minute).String()
			rep.Slack = &v
		}
	}
	return rep
}
