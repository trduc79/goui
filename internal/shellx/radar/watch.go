package radar

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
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
			out = append(out, r.Watch.Event(at, "error", job, "watch job failed; see helper audit"))
			continue
		}
		for _, res := range results {
			if (res.Kind == "run" || res.Kind == "map" || res.Kind == "update") && len(res.Line) > 1300 {
				errs = append(errs, fmt.Errorf("%s: %s event exceeds 1300 bytes", job, res.Kind))
				continue
			}
			out = append(out, r.Watch.Event(at, res.Kind, res.Ref, res.Line))
		}
	}
	if r.Sink != nil {
		for _, e := range out {
			if err := r.Sink.Write(e); err != nil {
				errs = append(errs, fmt.Errorf("events.jsonl: %w", err))
				break // one write error is enough; the rest would fail too
			}
			if delivered, ok := r.Jobs.(interface{ Delivered(Event) }); ok {
				delivered.Delivered(e)
			}
		}
	}
	return out, errors.Join(errs...)
}

// FileSink appends events as JSON lines to events.jsonl.
type FileSink struct {
	mu          sync.Mutex
	f           *os.File
	checkpoints []eventOffset
}

type eventOffset struct {
	seq, offset int64
}

// NewFileSink opens (or creates) the file for appending.
func NewFileSink(path string) (*FileSink, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	return &FileSink{f: f}, nil
}

// Replay reads complete events in order. A final unterminated line is a
// crashed write and is removed before appending; a malformed complete line
// is an error, not silently skipped.
func (s *FileSink) Replay(accept func(Event) error) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.f.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	const maxLine = 64 << 10
	reader := bufio.NewReaderSize(s.f, maxLine)
	var offset, last int64
	s.checkpoints = nil
	for {
		line, err := reader.ReadSlice('\n')
		if errors.Is(err, io.EOF) {
			if len(line) > 0 {
				if err := s.f.Truncate(offset); err != nil {
					return 0, fmt.Errorf("events.jsonl: removing torn line: %w", err)
				}
				if err := s.f.Sync(); err != nil {
					return 0, fmt.Errorf("events.jsonl: syncing torn-line recovery: %w", err)
				}
			}
			break
		}
		if err != nil {
			return 0, fmt.Errorf("events.jsonl at byte %d: %w", offset, err)
		}
		var event Event
		if err := json.Unmarshal(line, &event); err != nil {
			return 0, fmt.Errorf("events.jsonl at byte %d: %w", offset, err)
		}
		if event.Seq <= last {
			return 0, fmt.Errorf("events.jsonl at byte %d: sequence %d follows %d", offset, event.Seq, last)
		}
		if accept != nil {
			if err := accept(event); err != nil {
				return 0, fmt.Errorf("events.jsonl at byte %d: %w", offset, err)
			}
		}
		if event.Seq%100 == 0 {
			s.checkpoints = append(s.checkpoints, eventOffset{event.Seq, offset})
		}
		last = event.Seq
		offset += int64(len(line))
	}
	return last, nil
}

// Pending returns at most limit complete events after the hub-applied
// sequence. The same lock as Write keeps the reader away from a partial line.
func (s *FileSink) Pending(after int64, limit int) ([]Event, error) {
	if limit < 1 || limit > 100 {
		return nil, fmt.Errorf("events.jsonl: batch limit must be 1..100")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var offset, previous int64
	idx := sort.Search(len(s.checkpoints), func(i int) bool {
		return s.checkpoints[i].seq > after
	})
	if idx > 0 {
		offset = s.checkpoints[idx-1].offset
		previous = s.checkpoints[idx-1].seq - 1
	}
	if _, err := s.f.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	reader := bufio.NewReaderSize(s.f, 64<<10)
	var out []Event
	for len(out) < limit {
		line, err := reader.ReadSlice('\n')
		if errors.Is(err, io.EOF) && len(line) == 0 {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("events.jsonl at byte %d: %w", offset, err)
		}
		var event Event
		if err := json.Unmarshal(line, &event); err != nil {
			return nil, fmt.Errorf("events.jsonl at byte %d: %w", offset, err)
		}
		if event.Seq <= previous {
			return nil, fmt.Errorf("events.jsonl at byte %d: sequence %d follows %d", offset, event.Seq, previous)
		}
		previous = event.Seq
		offset += int64(len(line))
		if event.Seq > after {
			out = append(out, event)
		}
	}
	return out, nil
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
	offset, err := s.f.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	if _, err := s.f.Write(b); err != nil {
		return err
	}
	if err := s.f.Sync(); err != nil {
		return err
	}
	if e.Seq%100 == 0 {
		s.checkpoints = append(s.checkpoints, eventOffset{e.Seq, offset})
	}
	return nil
}

// Close closes the file.
func (s *FileSink) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.f.Close()
}
