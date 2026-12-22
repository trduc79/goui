// Package radar is the helper-side watch (docs/plan-radar.md 7.1): the fixed,
// read-only schedule from radar.json, its pause/resume/now controls, and the
// compact event log that goes back to the host.
package radar

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The jobs the watch can run.
const (
	JobFailures  = "failures"
	JobRuns      = "runs"
	JobDbx       = "dbx"
	JobPbi       = "pbi"
	JobMap       = "map"
	JobMapSQL    = "map-sql"
	JobProbes    = "probes"
	JobHeartbeat = "heartbeat"
)

var jobs = []string{JobFailures, JobRuns, JobDbx, JobPbi, JobMap}

// Factory is one ADF factory the watch reads.
type Factory struct {
	Sub string `json:"sub"`
	RG  string `json:"rg"`
	DF  string `json:"df"`
}

// Window is a busy period of the day (the morning), in the business time zone.
type Window struct {
	From  string `json:"from"` // HH:MM
	To    string `json:"to"`
	Every string `json:"every"`
}

// Every is the interval of each job, or "" for its default.
type Every struct {
	Failures string  `json:"failures,omitempty"`
	Peak     *Window `json:"peak,omitempty"`
	Runs     string  `json:"runs,omitempty"`
	Dbx      string  `json:"dbx,omitempty"`
	Pbi      string  `json:"pbi,omitempty"`
	Map      string  `json:"map,omitempty"`
	Probes   string  `json:"probes,omitempty"`
}

// Followups are the limits on what one failure may fetch.
type Followups struct {
	PerFailure int `json:"per_failure,omitempty"`
	PerHour    int `json:"per_hour,omitempty"`
}

// Schedule is radar.json on the remote. The host can only pause, resume or
// trigger it; it can never add a command over the link.
type Schedule struct {
	Factories   []Factory `json:"factories,omitempty"`
	Dbx         []string  `json:"dbx,omitempty"`
	Pbi         any       `json:"pbi,omitempty"`
	Every       Every     `json:"every,omitempty"`
	Followups   Followups `json:"followups,omitempty"`
	Probes      string    `json:"probes,omitempty"`  // operator-installed probes.json, relative to radar.json
	Targets     Targets   `json:"targets,omitempty"` // operator-approved target aliases
	MapSQLHost  string    `json:"map_sql_host,omitempty"`
	WhileLocked string    `json:"while_locked,omitempty"` // pause (default), run
	Heartbeat   bool      `json:"heartbeat,omitempty"`
}

// LoadSchedule reads and validates radar.json.
func LoadSchedule(path string) (*Schedule, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s Schedule
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("radar.json: %w", err)
	}
	if err := s.Validate(); err != nil {
		return nil, fmt.Errorf("radar.json: %w", err)
	}
	return &s, nil
}

// defaultEvery is the interval of a job when radar.json does not set one.
var defaultEvery = map[string]time.Duration{
	JobFailures:  10 * time.Minute,
	JobRuns:      time.Hour,
	JobDbx:       15 * time.Minute,
	JobPbi:       30 * time.Minute,
	JobMap:       24 * time.Hour,
	JobMapSQL:    24 * time.Hour,
	JobProbes:    5 * time.Minute,
	JobHeartbeat: time.Minute,
}

// Validate checks the whole file before the watch starts.
func (s *Schedule) Validate() error {
	for _, f := range s.Factories {
		if f.RG == "" || f.DF == "" {
			return fmt.Errorf("a factory needs rg and df")
		}
	}
	for _, d := range []struct{ name, v string }{
		{"every.failures", s.Every.Failures}, {"every.runs", s.Every.Runs},
		{"every.dbx", s.Every.Dbx}, {"every.pbi", s.Every.Pbi}, {"every.map", s.Every.Map},
		{"every.probes", s.Every.Probes},
	} {
		if d.v != "" {
			if _, err := time.ParseDuration(d.v); err != nil {
				return fmt.Errorf("%s=%q is not a duration (10m)", d.name, d.v)
			}
		}
	}
	if p := s.Every.Peak; p != nil {
		if _, ok := clockOf(p.From); !ok {
			return fmt.Errorf("every.peak.from=%q is not HH:MM", p.From)
		}
		if _, ok := clockOf(p.To); !ok {
			return fmt.Errorf("every.peak.to=%q is not HH:MM", p.To)
		}
		if _, err := time.ParseDuration(p.Every); err != nil {
			return fmt.Errorf("every.peak.every=%q is not a duration", p.Every)
		}
	}
	switch s.WhileLocked {
	case "", "pause", "run":
	default:
		return fmt.Errorf("while_locked=%q is pause or run", s.WhileLocked)
	}
	if s.Followups.PerFailure < 0 || s.Followups.PerHour < 0 {
		return fmt.Errorf("followups are not negative")
	}
	if s.Probes != "" {
		if !filepath.IsLocal(s.Probes) {
			return fmt.Errorf("probes=%q must be a relative local file", s.Probes)
		}
		for alias, target := range s.Targets {
			if target.Alias != alias || target.Kind != "fs" || !filepath.IsAbs(target.Root) {
				return fmt.Errorf("target %q must have matching alias, fs kind and absolute root", alias)
			}
		}
	}
	return nil
}

func clockOf(s string) (int, bool) {
	var h, m int
	if _, err := fmt.Sscanf(s, "%d:%d", &h, &m); err != nil || len(s) != 5 {
		return 0, false
	}
	if h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// inWindow says whether a time is inside the peak window (which may wrap midnight).
func inWindow(t time.Time, w *Window) bool {
	if w == nil {
		return false
	}
	from, ok1 := clockOf(w.From)
	to, ok2 := clockOf(w.To)
	if !ok1 || !ok2 {
		return false
	}
	m := t.Hour()*60 + t.Minute()
	if from <= to {
		return m >= from && m < to
	}
	return m >= from || m < to
}

// Interval is how often a job runs at a time: the peak window overrides the
// failures interval, and a job without a setting uses its default.
func (s *Schedule) Interval(job string, at time.Time, loc *time.Location) time.Duration {
	if loc == nil {
		loc = time.UTC
	}
	d := defaultEvery[job]
	var set string
	switch job {
	case JobFailures:
		set = s.Every.Failures
		if p := s.Every.Peak; p != nil && inWindow(at.In(loc), p) {
			set = p.Every
		}
	case JobRuns:
		set = s.Every.Runs
	case JobDbx:
		set = s.Every.Dbx
	case JobPbi:
		set = s.Every.Pbi
	case JobMap:
		set = s.Every.Map
	case JobProbes:
		set = s.Every.Probes
	}
	if set != "" {
		if p, err := time.ParseDuration(set); err == nil && p > 0 {
			d = p
		}
	}
	return d
}

// Event is one line of events.jsonl: compact, redacted, with a sequence number.
type Event struct {
	Seq  int64     `json:"seq"`
	At   time.Time `json:"at"`
	Kind string    `json:"kind"` // failure, recovered, late, run, refresh, map
	Ref  string    `json:"ref,omitempty"`
	Line string    `json:"line,omitempty"`
}

// Watch is the running schedule: the next time of each job, pause/resume/now,
// and the event sequence.
type Watch struct {
	sched  *Schedule
	loc    *time.Location
	next   map[string]time.Time
	paused bool
	seq    int64
}

// NewWatch starts every job at once (the caller may tick immediately).
func NewWatch(s *Schedule, at time.Time, loc *time.Location) *Watch {
	if loc == nil {
		loc = time.UTC
	}
	w := &Watch{sched: s, loc: loc, next: map[string]time.Time{}}
	for _, j := range jobs {
		w.next[j] = at
	}
	if s.Probes != "" {
		w.next[JobProbes] = at
	}
	if s.MapSQLHost != "" {
		w.next[JobMapSQL] = at
	}
	if s.Heartbeat {
		w.next[JobHeartbeat] = at
	}
	return w
}

// Jobs lists the jobs, sorted.
func (w *Watch) Jobs() []string {
	out := make([]string, 0, len(w.next))
	for j := range w.next {
		out = append(out, j)
	}
	sort.Strings(out)
	return out
}

// NextRun is when a job runs next.
func (w *Watch) NextRun(job string) time.Time { return w.next[job] }

// SetSequence continues numbering after the last complete on-disk event.
func (w *Watch) SetSequence(seq int64) { w.seq = seq }

// Pause stops every job until Resume.
func (w *Watch) Pause() { w.paused = true }

// Paused reports the state.
func (w *Watch) Paused() bool { return w.paused }

// Resume restarts the jobs from at (no catch-up burst).
func (w *Watch) Resume(at time.Time) {
	w.paused = false
	for j := range w.next {
		if w.next[j].Before(at) {
			w.next[j] = at
		}
	}
}

// Now makes every job due at once (the host's "radar now") and returns them.
// It works while paused: it is an explicit action, not a scheduled tick.
func (w *Watch) Now(at time.Time) []string {
	for j := range w.next {
		w.next[j] = at
	}
	paused := w.paused
	w.paused = false
	due := w.Tick(at)
	w.paused = paused
	return due
}

// Tick returns the jobs that are due at at, in order, and schedules the next run
// of each. Nothing is due while paused.
func (w *Watch) Tick(at time.Time) []string {
	if w.paused {
		return nil
	}
	var due []string
	for _, j := range w.Jobs() {
		if w.next[j].After(at) {
			continue
		}
		due = append(due, j)
		step := w.sched.Interval(j, at, w.loc)
		if step <= 0 {
			step = time.Hour
		}
		w.next[j] = at.Add(step)
	}
	return due
}

// Event makes the next event record (the caller writes it to events.jsonl).
func (w *Watch) Event(at time.Time, kind, ref, line string) Event {
	w.seq++
	limit := 300
	if kind == "packet" || kind == "run" || kind == "map" || kind == "update" {
		return Event{Seq: w.seq, At: at.UTC(), Kind: kind, Ref: ref, Line: strings.TrimSpace(line)}
	}
	if len(line) > limit {
		line = line[:limit]
	}
	return Event{Seq: w.seq, At: at.UTC(), Kind: kind, Ref: ref, Line: strings.TrimSpace(line)}
}
