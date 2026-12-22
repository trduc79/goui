package radar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// The watch runner: on each step it asks the Watch which jobs are due, runs
// them through the helper families (Jobs), numbers their events and writes them
// to events.jsonl (EventSink). One job failing does not stop the others, and a
// write failure is reported, not hidden.

// JobResult is one thing a job found, before it is numbered.
type JobResult struct {
	Kind string // failure, recovered, late, run, refresh, map, error
	Ref  string
	Line string
}

// Jobs runs one named job (failures, runs, dbx, pbi, map). The helper's
// families implement it; tests use a fake.
type Jobs interface {
	Run(ctx context.Context, job string) ([]JobResult, error)
}

// EventSink receives the numbered events (events.jsonl).
type EventSink interface {
	Write(Event) error
}

// Runner executes the watch.
type Runner struct {
	Watch *Watch
	Jobs  Jobs
	Sink  EventSink
	Now   func() time.Time
}

// Step runs the jobs that are due now and returns the events it wrote. The
// errors of the jobs and of the sink are joined, so one report keeps them all.
func (r *Runner) Step(ctx context.Context) ([]Event, error) {
	at := r.Now()
	return r.runJobs(ctx, at, r.Watch.Tick(at))
}

// ForceNow forces every job once (the host's "radar now") and runs it.
func (r *Runner) ForceNow(ctx context.Context) ([]Event, error) {
	at := r.Now()
	return r.runJobs(ctx, at, r.Watch.Now(at))
}

func (r *Runner) runJobs(ctx context.Context, at time.Time, due []string) ([]Event, error) {
	var out []Event
	var errs []error
	for _, job := range due {
		results, err := r.Jobs.Run(ctx, job)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", job, err))
			out = append(out, r.Watch.Event(at, "error", job, err.Error()))
			continue
		}
		for _, res := range results {
			out = append(out, r.Watch.Event(at, res.Kind, res.Ref, res.Line))
		}
	}
	if r.Sink != nil {
		for _, e := range out {
			if err := r.Sink.Write(e); err != nil {
				errs = append(errs, fmt.Errorf("events.jsonl: %w", err))
				break // one write error is enough; the rest would fail too
			}
		}
	}
	return out, errors.Join(errs...)
}

// FileSink appends events as JSON lines to events.jsonl.
type FileSink struct {
	mu sync.Mutex
	f  *os.File
}

// NewFileSink opens (or creates) the file for appending.
func NewFileSink(path string) (*FileSink, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	return &FileSink{f: f}, nil
}

// Write appends one event line and flushes it.
func (s *FileSink) Write(e Event) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.f.Write(b); err != nil {
		return err
	}
	return s.f.Sync()
}

// Close closes the file.
func (s *FileSink) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.f.Close()
}
