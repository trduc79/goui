package shellx

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"goui/internal/shellx/radar"
)

// RadarWatch is the helper's watch as one object: the schedule, the jobs it
// runs and the event log. The host can only pause, resume or force it once;
// it can never add a command over the link.
type RadarWatch struct {
	Runner *radar.Runner
	sink   *radar.FileSink
}

// StartRadarWatch loads radar.json, opens events.jsonl next to it and makes the
// watch. The caller ticks Step on a timer; now is injectable for tests.
func StartRadarWatch(s *Service, radarJSON, eventsPath string, now func() time.Time) (*RadarWatch, error) {
	sched, err := radar.LoadSchedule(radarJSON)
	if err != nil {
		return nil, err
	}
	if sched.MapSQLHost != "" {
		if !s.cfg.Has("sql") {
			return nil, fmt.Errorf("radar: map_sql_host needs the sql family")
		}
		if _, ok := s.cfg.SQLHosts[sched.MapSQLHost]; !ok {
			return nil, fmt.Errorf("radar: map_sql_host %q is not an allowed SQL alias", sched.MapSQLHost)
		}
	}
	var probes *radar.ProbeFile
	if sched.Probes != "" {
		aliases := make(map[string]bool, len(sched.Targets))
		for alias := range sched.Targets {
			aliases[alias] = true
		}
		probes, err = radar.LoadProbes(filepath.Join(filepath.Dir(radarJSON), sched.Probes), aliases)
		if err != nil {
			return nil, err
		}
		for _, p := range probes.Probes {
			if p.Kind != "fs" || p.Time != "fs.arrived" || p.Period != "name:yyyyMMdd" ||
				len(p.DS) > 128 || len(p.ID) > 128 ||
				p.Fallback != "" || p.Cross != "" || strings.ContainsAny(p.Prefix, "{}") ||
				(p.Prefix != "" && !filepath.IsLocal(filepath.FromSlash(p.Prefix))) ||
				strings.ContainsAny(p.Complete.Marker, `/\`) ||
				strings.ContainsAny(strings.ReplaceAll(p.Complete.Marker, "{name}", ""), "{}") {
				return nil, fmt.Errorf("probe %q: watch supports fs.arrived, name:yyyyMMdd and local literal prefixes only", p.ID)
			}
		}
	}
	sink, err := radar.NewFileSink(eventsPath)
	if err != nil {
		return nil, err
	}
	if now == nil {
		now = time.Now
	}
	loc := time.UTC // the business zone of radar.json is the next step
	w := radar.NewWatch(sched, now(), loc)
	jobs := &RadarJobs{S: s, PerFailure: sched.Followups.PerFailure, PerHour: sched.Followups.PerHour,
		Probes: probes, Targets: sched.Targets, Now: now, MapSQLHost: sched.MapSQLHost}
	last, err := sink.Replay(func(e radar.Event) error {
		if e.Kind == "packet" {
			var p failurePacket
			if err := json.Unmarshal([]byte(e.Line), &p); err != nil {
				return fmt.Errorf("packet %q: %w", e.Ref, err)
			}
			if p.Run != e.Ref || (p.State != "failed" && p.State != "recovered") {
				return fmt.Errorf("packet %q: invalid run or state", e.Ref)
			}
		}
		jobs.Delivered(e)
		return nil
	})
	if err != nil {
		sink.Close()
		return nil, err
	}
	w.SetSequence(last)
	return &RadarWatch{
		Runner: &radar.Runner{Watch: w, Jobs: jobs, Sink: sink, Now: now},
		sink:   sink,
	}, nil
}

// Step runs what is due (the timer's tick).
func (r *RadarWatch) Step(ctx context.Context) ([]radar.Event, error) { return r.Runner.Step(ctx) }

// Now forces every job once (the host's "radar now").
func (r *RadarWatch) Now(ctx context.Context) ([]radar.Event, error) { return r.Runner.ForceNow(ctx) }

// Pause stops the jobs until Resume.
func (r *RadarWatch) Pause() { r.Runner.Watch.Pause() }

// Resume restarts from the current time (no catch-up burst).
func (r *RadarWatch) Resume() { r.Runner.Watch.Resume(r.Runner.Now()) }

// Paused reports the state.
func (r *RadarWatch) Paused() bool { return r.Runner.Watch.Paused() }

// Close closes the event log.
func (r *RadarWatch) Close() error { return r.sink.Close() }

// Pending returns events not yet acknowledged by the Radar hub.
func (r *RadarWatch) Pending(after int64, limit int) ([]radar.Event, error) {
	return r.sink.Pending(after, limit)
}

// RadarControl is what the host can do to a running watch.
type RadarControl int

// The host controls.
const (
	RadarPause RadarControl = iota
	RadarResume
	RadarNow
)

// LoopEvent is one input of the loop: a timer tick or a control.
type LoopEvent struct {
	Tick    bool
	Control RadarControl
}

// Handle applies one loop input and returns the events it wrote. It is the
// loop's body, so a test drives it with a fake clock instead of waiting.
func (r *RadarWatch) Handle(ctx context.Context, ev LoopEvent) ([]radar.Event, error) {
	if ev.Tick {
		return r.Step(ctx)
	}
	switch ev.Control {
	case RadarPause:
		r.Pause()
	case RadarResume:
		r.Resume()
	case RadarNow:
		return r.Now(ctx)
	}
	return nil, nil
}

// Loop runs the watch until ctx is done: a timer ticks Step, and control
// carries pause, resume and now. It returns nil on a normal stop.
func (r *RadarWatch) Loop(ctx context.Context, tick time.Duration, control <-chan RadarControl) error {
	if tick <= 0 {
		tick = 30 * time.Second
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case ctrl := <-control:
			if _, err := r.Handle(ctx, LoopEvent{Control: ctrl}); err != nil {
				return err
			}
		case <-t.C:
			if _, err := r.Handle(ctx, LoopEvent{Tick: true}); err != nil {
				return err
			}
		}
	}
}
