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
