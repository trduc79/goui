package shellx

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goui/internal/shellx/radar"
)

// fakeWatchJobs is a radar.Jobs for the loop test.
type fakeWatchJobs struct{ calls int }

func (f *fakeWatchJobs) Run(ctx context.Context, job string) ([]radar.JobResult, error) {
	f.calls++
	return []radar.JobResult{{Kind: "run", Ref: job}}, nil
}

func TestRadarWatchHandle(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "radar.json")
	if err := os.WriteFile(jsonPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }
	s, _ := newTestService(t, "az", nil)
	rw, err := StartRadarWatch(s, jsonPath, filepath.Join(dir, "events.jsonl"), now)
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeWatchJobs{}
	rw.Runner.Jobs = fake
	ctx := context.Background()

	if ev, err := rw.Handle(ctx, LoopEvent{Tick: true}); err != nil || len(ev) != 5 {
		t.Fatalf("tick = %v, %v", ev, err)
	}
	if _, err := rw.Handle(ctx, LoopEvent{Control: RadarPause}); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Hour)
	if ev, _ := rw.Handle(ctx, LoopEvent{Tick: true}); len(ev) != 0 {
		t.Errorf("paused tick = %v", ev)
	}
	if ev, err := rw.Handle(ctx, LoopEvent{Control: RadarNow}); err != nil || len(ev) != 5 {
		t.Errorf("now = %v, %v", ev, err)
	}
	if _, err := rw.Handle(ctx, LoopEvent{Control: RadarResume}); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Hour)
	if ev, _ := rw.Handle(ctx, LoopEvent{Tick: true}); len(ev) != 4 { // map is daily
		t.Errorf("resumed tick = %v", ev)
	}
	rw.Close()
}

func TestRadarWatchLoopStops(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "radar.json")
	if err := os.WriteFile(jsonPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, _ := newTestService(t, "az", nil)
	rw, err := StartRadarWatch(s, jsonPath, filepath.Join(dir, "events.jsonl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	rw.Runner.Jobs = &fakeWatchJobs{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- rw.Loop(ctx, time.Hour, make(chan RadarControl)) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("loop = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the loop did not stop")
	}
	rw.Close()
}

func TestRadarWatchLoop(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "radar.json")
	if err := os.WriteFile(jsonPath, []byte(`{"every":{"failures":"10m"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	eventsPath := filepath.Join(dir, "events.jsonl")
	clock := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }
	s, _ := newTestService(t, "az", nil)
	rw, err := StartRadarWatch(s, jsonPath, eventsPath, now)
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeWatchJobs{}
	rw.Runner.Jobs = fake

	if ev, err := rw.Step(context.Background()); err != nil || len(ev) != 5 {
		t.Fatalf("first step = %v, %v", ev, err)
	}
	clock = clock.Add(time.Minute)
	if ev, _ := rw.Step(context.Background()); len(ev) != 0 {
		t.Errorf("too early = %v", ev)
	}
	rw.Pause()
	clock = clock.Add(time.Hour)
	if ev, _ := rw.Step(context.Background()); len(ev) != 0 {
		t.Errorf("paused = %v", ev)
	}
	ev, err := rw.Now(context.Background())
	if err != nil || len(ev) != 5 {
		t.Errorf("now = %v, %v", ev, err)
	}
	if err := rw.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(eventsPath)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), "\n"); n != 10 {
		t.Errorf("events.jsonl has %d lines, want 10", n)
	}
	if !strings.Contains(string(b), `"seq":10`) {
		t.Errorf("the last event is not numbered: %s", b)
	}
}
