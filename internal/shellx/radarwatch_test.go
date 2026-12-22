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

func TestRadarWatchRestoresDeliveredFailureAndSequence(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "radar.json")
	if err := os.WriteFile(config, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "events.jsonl")
	const id = "11111111-1111-1111-1111-111111111111"
	sink, err := radar.NewFileSink(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := sink.Write(radar.Event{Seq: 7, Kind: "packet", Ref: id,
		Line: `{"run":"` + id + `","state":"failed"}`}); err != nil {
		t.Fatal(err)
	}
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}
	s, _ := recipeSvc(t, map[string]string{
		"datafactory pipeline-run query-by-factory": `{"value":[{"pipelineName":"PL_Orders","status":"Failed",
				"runStart":"2026-03-10T05:00:00Z","runId":"` + id + `","isLatest":true}]}`,
	})
	rw, err := StartRadarWatch(s, config, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	jobs := rw.Runner.Jobs.(*RadarJobs)
	if got, err := jobs.Run(context.Background(), radar.JobFailures); err != nil || len(got) != 0 {
		t.Fatalf("delivered failure was retriaged: %+v, %v", got, err)
	}
	rw.Runner.Jobs = &fakeWatchJobs{}
	events, err := rw.Now(context.Background())
	if err != nil || len(events) != 5 || events[0].Seq != 8 {
		t.Fatalf("next events = %+v, %v", events, err)
	}
	if err := rw.Close(); err != nil {
		t.Fatal(err)
	}
	rw, err = StartRadarWatch(s, config, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	rw.Runner.Jobs = &fakeWatchJobs{}
	events, err = rw.Now(context.Background())
	if err != nil || len(events) != 5 || events[0].Seq != 13 {
		t.Fatalf("second restart = %+v, %v", events, err)
	}
}

func TestRadarWatchRejectsInvalidPersistedPacket(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "radar.json")
	if err := os.WriteFile(config, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "events.jsonl")
	if err := os.WriteFile(path, []byte(`{"seq":1,"kind":"packet","ref":"run-1","line":"{\"run\":\"run-2\",\"state\":\"failed\"}"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, _ := newTestService(t, "az", nil)
	if _, err := StartRadarWatch(s, config, path, nil); err == nil || !strings.Contains(err.Error(), "invalid run or state") {
		t.Fatalf("invalid packet accepted: %v", err)
	}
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
