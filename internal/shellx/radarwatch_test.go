package shellx

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	hubradar "goui/internal/radar"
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

func TestRadarWatchFileProbePersistsAndReplaysUpdate(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "drop")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	when := time.Now().UTC().Add(-time.Minute)
	name := "orders_" + when.Format("20060102") + ".csv"
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, []byte("row"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
	probes := radar.ProbeFile{Probes: []radar.Probe{{
		ID: "orders", DS: "file:orders", Kind: "fs", Target: "drop",
		Match: "orders_{yyyy}{MM}{dd}.csv", Time: "fs.arrived",
		Period: "name:yyyyMMdd", Complete: radar.Complete{Marker: "{name}.done"},
	}}}
	b, err := json.Marshal(probes)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "probes.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	config := radar.Schedule{Probes: "probes.json", Targets: radar.Targets{
		"drop": {Alias: "drop", Kind: "fs", Root: root},
	}}
	b, err = json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "radar.json")
	if err := os.WriteFile(cfgPath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	s, _ := newTestService(t, "az", nil)
	logPath := filepath.Join(dir, "events.jsonl")
	open := func() *RadarWatch {
		t.Helper()
		rw, err := StartRadarWatch(s, cfgPath, logPath, time.Now)
		if err != nil {
			t.Fatal(err)
		}
		return rw
	}
	rw := open()
	s.SetRadarProbeTest(rw)
	testProbe := func(complete bool) {
		t.Helper()
		out, err := s.Recipe(context.Background(), recipeArg(t, "radar.probe-test", "orders"))
		if err != nil {
			t.Fatal(err)
		}
		_, observations := rows(t, out)
		if len(observations) != 1 || observations[0][3] != complete ||
			strings.Contains(strings.Join([]string{observations[0][0].(string), observations[0][1].(string)}, " "), name) {
			t.Fatalf("probe-test = %+v, want complete=%v and no filename", observations, complete)
		}
	}
	testProbe(false)
	if _, err := s.Recipe(context.Background(), recipeArg(t, "radar.probe-test", "missing")); err == nil {
		t.Fatal("unknown probe was accepted")
	}
	if next := rw.Runner.Watch.NextRun(radar.JobProbes); next.IsZero() {
		t.Fatal("configured probe job was not scheduled")
	}
	jobs := rw.Runner.Jobs.(*RadarJobs)
	if got, err := jobs.Run(context.Background(), radar.JobProbes); err != nil || len(got) != 0 {
		t.Fatalf("missing marker produced update: %+v, %v", got, err)
	}
	if err := os.WriteFile(path+".done", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	testProbe(true)
	got, err := jobs.Run(context.Background(), radar.JobProbes)
	if err != nil || len(got) != 1 {
		t.Fatalf("complete file did not produce update: %+v, %v", got, err)
	}
	var update struct {
		Period, Probe, Proof string
	}
	if err := json.Unmarshal([]byte(got[0].Line), &update); err != nil ||
		update.Period != when.Format("2006-01-02") || update.Probe != "orders" || update.Proof == "" {
		t.Fatalf("bad update: %+v, %v", update, err)
	}
	hub, err := hubradar.NewAPI(filepath.Join(dir, "hub"), "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	receipt, err := hub.IngestBatch("helper-a", []hubradar.WatchEvent{{
		Seq: 1, At: time.Now(), Kind: got[0].Kind, Ref: got[0].Ref, Line: got[0].Line,
	}})
	if err != nil || receipt.Accepted != 1 || receipt.Upto != 1 {
		t.Fatalf("hub rejected file observation: %+v, %v", receipt, err)
	}
	event := rw.Runner.Watch.Event(time.Now(), got[0].Kind, got[0].Ref, got[0].Line)
	if err := rw.Runner.Sink.Write(event); err != nil {
		t.Fatal(err)
	}
	jobs.Delivered(event)
	if got, err := jobs.Run(context.Background(), radar.JobProbes); err != nil || len(got) != 0 {
		t.Fatalf("repeat produced update: %+v, %v", got, err)
	}
	if err := rw.Close(); err != nil {
		t.Fatal(err)
	}
	rw = open()
	defer rw.Close()
	if got, err := rw.Runner.Jobs.(*RadarJobs).Run(context.Background(), radar.JobProbes); err != nil || len(got) != 0 {
		t.Fatalf("restart repeated update: %+v, %v", got, err)
	}
}

func TestRadarWatchRejectsUnsupportedProbe(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "radar.json")
	config := radar.Schedule{Probes: "probes.json", Targets: radar.Targets{
		"drop": {Alias: "drop", Kind: "fs", Root: dir},
	}}
	b, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []radar.Probe{
		{ID: "unsupported", DS: "file:orders", Kind: "blob", Target: "drop", Time: "blob.last_modified"},
		{ID: "escape", DS: "file:orders", Kind: "fs", Target: "drop", Prefix: "../other", Time: "fs.arrived", Period: "name:yyyyMMdd"},
	} {
		b, err := json.Marshal(radar.ProbeFile{Probes: []radar.Probe{p}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "probes.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		s, _ := newTestService(t, "az", nil)
		if rw, err := StartRadarWatch(s, cfgPath, filepath.Join(dir, "events.jsonl"), nil); err == nil {
			rw.Close()
			t.Errorf("accepted unsupported probe %+v", p)
		}
	}
}

func TestRadarWatchSQLMapRequiresApprovedAlias(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "radar.json")
	s, _ := newTestService(t, "az,sql", func(c *Config) { c.SQLHosts = testHosts })
	for _, alias := range []string{"unknown", "rpt"} {
		b, err := json.Marshal(radar.Schedule{MapSQLHost: alias})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		w, err := StartRadarWatch(s, path, filepath.Join(dir, "events.jsonl"), nil)
		if alias == "unknown" {
			if err == nil {
				w.Close()
				t.Fatal("unapproved SQL alias was accepted")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if w.Runner.Watch.NextRun(radar.JobMapSQL).IsZero() {
			t.Fatal("approved SQL map was not scheduled")
		}
		w.Close()
	}
}

func TestRadarWatchEmitsConfiguredHeartbeat(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "radar.json")
	if err := os.WriteFile(path, []byte(`{"heartbeat":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, _ := newTestService(t, "az", nil)
	w, err := StartRadarWatch(s, path, filepath.Join(dir, "events.jsonl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	results, err := w.Runner.Jobs.(*RadarJobs).Run(context.Background(), radar.JobHeartbeat)
	if err != nil || len(results) != 1 || results[0].Kind != "heartbeat" ||
		results[0].Ref != "" || results[0].Line != "" {
		t.Fatalf("heartbeat payload = %+v, %v", results, err)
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
