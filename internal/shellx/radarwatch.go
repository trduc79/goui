package shellx

import (
	"context"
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
	sink, err := radar.NewFileSink(eventsPath)
	if err != nil {
		return nil, err
	}
	if now == nil {
		now = time.Now
	}
	loc := time.UTC // the business zone of radar.json is the next step
	w := radar.NewWatch(sched, now(), loc)
	return &RadarWatch{
		Runner: &radar.Runner{Watch: w, Jobs: &RadarJobs{S: s}, Sink: sink, Now: now},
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
