package radar

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeJobs struct {
	calls   []string
	results map[string][]JobResult
	errs    map[string]error
}

func (f *fakeJobs) Run(ctx context.Context, job string) ([]JobResult, error) {
	f.calls = append(f.calls, job)
	if err := f.errs[job]; err != nil {
		return nil, err
	}
	return f.results[job], nil
}

type memSink struct{ got []Event }

func (m *memSink) Write(e Event) error { m.got = append(m.got, e); return nil }

type deliveredJobs struct {
	fakeJobs
	delivered []Event
}

func (j *deliveredJobs) Delivered(e Event) { j.delivered = append(j.delivered, e) }

type failingSink struct{ writes int }

func (s *failingSink) Write(Event) error {
	s.writes++
	return errors.New("disk full")
}

func TestRunnerOnlyMarksWrittenPacketsDelivered(t *testing.T) {
	at := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	jobs := &deliveredJobs{fakeJobs: fakeJobs{results: map[string][]JobResult{
		JobFailures: {{Kind: "packet", Ref: "run-1", Line: `{"run":"run-1"}`}},
	}}}
	sink := &failingSink{}
	r := &Runner{Watch: NewWatch(&Schedule{}, at, time.UTC), Jobs: jobs, Sink: sink, Now: func() time.Time { return at }}
	if _, err := r.Step(context.Background()); err == nil {
		t.Fatal("sink error was not returned")
	}
	if len(jobs.delivered) != 0 || sink.writes != 1 {
		t.Fatalf("failed write advanced cursor: %+v, writes %d", jobs.delivered, sink.writes)
	}
	r.Sink = &memSink{}
	at = at.Add(11 * time.Minute)
	if _, err := r.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(jobs.delivered) != 1 || jobs.delivered[0].Kind != "packet" {
		t.Fatalf("written packet was not delivered: %+v", jobs.delivered)
	}
}

func TestRunnerStepsDueJobs(t *testing.T) {
	loc := time.UTC
	at := time.Date(2026, 12, 21, 5, 0, 0, 0, loc)
	jobs := &fakeJobs{results: map[string][]JobResult{
		JobFailures: {{Kind: "failure", Ref: "#a1", Line: "copy failed"}},
		JobRuns:     {{Kind: "run", Ref: "#b2"}},
	}, errs: map[string]error{JobDbx: errors.New("needs a login")}}
	sink := &memSink{}
	r := &Runner{Watch: NewWatch(&Schedule{}, at, loc), Jobs: jobs, Sink: sink, Now: func() time.Time { return at }}
	events, err := r.Step(context.Background())
	if err == nil || !strings.Contains(err.Error(), "dbx") {
		t.Errorf("err = %v (one job failing is reported)", err)
	}
	if len(jobs.calls) != 5 {
		t.Errorf("calls = %v (one job failing must not stop the others)", jobs.calls)
	}
	if len(events) != 3 || len(sink.got) != 3 {
		t.Fatalf("events = %+v, written = %+v", events, sink.got)
	}
	// Sequenced, and the failure's event comes with an error record.
	for i, e := range events {
		if e.Seq != int64(i+1) {
			t.Errorf("event %d has seq %d", i, e.Seq)
		}
	}
	if events[0].Kind != "error" || events[0].Ref != JobDbx {
		t.Errorf("the dbx error = %+v", events[0])
	}
	if events[1].Kind != "failure" || events[1].Ref != "#a1" {
		t.Errorf("second = %+v", events[1])
	}
	if events[2].Kind != "run" {
		t.Errorf("third = %+v", events[2])
	}
	// Nothing is due a second later.
	events, err = r.Step(context.Background())
	if err != nil || len(events) != 0 {
		t.Errorf("second step = %+v, %v", events, err)
	}
}

func TestRunnerPreservesStructuredEventsAndRejectsOversize(t *testing.T) {
	at := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	payload := `{"node":"` + strings.Repeat("x", 400) + `"}`
	jobs := &fakeJobs{results: map[string][]JobResult{
		JobRuns: {{Kind: "run", Ref: "r1", Line: payload}},
		JobMap:  {{Kind: "map", Ref: "n1", Line: strings.Repeat("x", 1301)}},
	}}
	sink := &memSink{}
	r := &Runner{Watch: NewWatch(&Schedule{}, at, time.UTC), Jobs: jobs, Sink: sink, Now: func() time.Time { return at }}
	events, err := r.Step(context.Background())
	if err == nil || !strings.Contains(err.Error(), "exceeds 1300 bytes") {
		t.Fatalf("oversized map was not rejected: %v", err)
	}
	if len(events) != 1 || events[0].Line != payload || len(sink.got) != 1 {
		t.Fatalf("structured event was truncated or oversized event written: %+v", events)
	}
}

func TestFileSinkReplayRepairsOnlyTornTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	sink, err := NewFileSink(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := sink.Write(Event{Seq: 7, Kind: "packet", Ref: "run-1", Line: `{"run":"run-1","state":"failed"}`}); err != nil {
		t.Fatal(err)
	}
	if _, err := sink.f.Write([]byte(`{"seq":8,"kind":"packet"`)); err != nil {
		t.Fatal(err)
	}
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}
	sink, err = NewFileSink(path)
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	var got []Event
	last, err := sink.Replay(func(e Event) error { got = append(got, e); return nil })
	if err != nil || last != 7 || len(got) != 1 {
		t.Fatalf("replay = seq %d, events %+v, %v", last, got, err)
	}
	if err := sink.Write(Event{Seq: 8, Kind: "run", Ref: "next"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || strings.Count(string(b), "\n") != 2 || strings.Contains(string(b), `"kind":"packet"{"seq"`) {
		t.Fatalf("repaired log = %q, %v", b, err)
	}
}

func TestFileSinkReplayRejectsCorruptCompleteEvent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(path, []byte(`{"seq":1,"kind":"run"}`+"\n"+`{"seq":1,"kind":"run"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sink, err := NewFileSink(path)
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	if _, err := sink.Replay(nil); err == nil || !strings.Contains(err.Error(), "sequence") {
		t.Fatalf("duplicate sequence was accepted: %v", err)
	}
	if err := os.WriteFile(path, []byte(`{"seq":1,"kind":"run"}`+"\n"+`not-json`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := sink.Replay(nil); err == nil || !strings.Contains(err.Error(), "byte") {
		t.Fatalf("corrupt event was accepted: %v", err)
	}
}

func TestFileSink(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watch", "events.jsonl")
	sink, err := NewFileSink(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		if err := sink.Write(Event{Seq: int64(i), Kind: "failure", Ref: "#a"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines = %d: %s", len(lines), b)
	}
	var e Event
	if err := json.Unmarshal([]byte(lines[1]), &e); err != nil || e.Seq != 2 {
		t.Errorf("second line = %+v, %v", e, err)
	}
}

func TestFileSinkPendingRespectsHubCursorAndBatchLimit(t *testing.T) {
	sink, err := NewFileSink(filepath.Join(t.TempDir(), "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	for i := int64(1); i <= 4; i++ {
		if err := sink.Write(Event{Seq: i, Kind: "run", Ref: "run"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		after int64
		want  []int64
	}{{0, []int64{1, 2}}, {2, []int64{3, 4}}, {4, nil}} {
		batch, err := sink.Pending(tc.after, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(batch) != len(tc.want) {
			t.Fatalf("after %d: %+v", tc.after, batch)
		}
		for i, event := range batch {
			if event.Seq != tc.want[i] {
				t.Fatalf("after %d: %+v", tc.after, batch)
			}
		}
	}
	if _, err := sink.Pending(0, 101); err == nil {
		t.Fatal("oversized batch was accepted")
	}
}

func TestFileSinkPendingDeepBacklogAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	sink, err := NewFileSink(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := int64(1); i <= 350; i++ {
		if err := sink.Write(Event{Seq: i, Kind: "run", Ref: "run"}); err != nil {
			t.Fatal(err)
		}
	}
	check := func() {
		t.Helper()
		for _, tc := range []struct {
			after, first, count int64
		}{{0, 1, 100}, {99, 100, 100}, {298, 299, 52}, {350, 0, 0}} {
			batch, err := sink.Pending(tc.after, 100)
			if err != nil || int64(len(batch)) != tc.count {
				t.Fatalf("after %d: %d events, %v", tc.after, len(batch), err)
			}
			if len(batch) > 0 && batch[0].Seq != tc.first {
				t.Fatalf("after %d: first event is %d", tc.after, batch[0].Seq)
			}
		}
	}
	check()
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}
	sink, err = NewFileSink(path)
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	if last, err := sink.Replay(nil); err != nil || last != 350 {
		t.Fatalf("replay = %d, %v", last, err)
	}
	check()
}
