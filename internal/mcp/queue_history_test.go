package mcp

import (
	"context"
	"errors"
	"testing"
	"time"

	"goui/internal/jobs"
	"goui/internal/jobstore"
)

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// A submitted job shows up in the active snapshot while it runs and moves to
// the history when it finishes, which is what the portal reads.
func TestQueueRecordsActiveAndHistory(t *testing.T) {
	store := jobstore.New(t.TempDir())
	release := make(chan struct{})
	reg := map[string]tool{
		"block": {Name: "block", run: func(args) (any, error) { <-release; return "ok", nil }},
		"fail":  {Name: "fail", run: func(args) (any, error) { return nil, errors.New("boom") }},
	}
	q := newQueueStateWithStore(reg, 1, store)
	t.Cleanup(q.shutdown)

	out, err := q.submit(args{"tool": "block", "name": "slow read"})
	if err != nil {
		t.Fatal(err)
	}
	id := out.(map[string]any)["job_id"].(uint64)
	waitFor(t, "running snapshot", func() bool {
		rs, _ := store.Active()
		return len(rs) == 1 && rs[0].ID == id && rs[0].State == jobs.Running && rs[0].Name == "slow read"
	})
	close(release)
	if _, err := q.byID[id].Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "finished history record", func() bool {
		rs, _ := store.History(0)
		return len(rs) == 1 && rs[0].ID == id && rs[0].State == jobs.Done
	})
	if rs, _ := store.Active(); len(rs) != 0 {
		t.Fatalf("active after finish = %+v", rs)
	}

	out, err = q.submit(args{"tool": "fail"})
	if err != nil {
		t.Fatal(err)
	}
	failID := out.(map[string]any)["job_id"].(uint64)
	if _, err := q.byID[failID].Wait(context.Background()); err == nil {
		t.Fatal("expected the failing tool to return an error")
	}
	waitFor(t, "failed history record", func() bool {
		rs, _ := store.History(0)
		return len(rs) == 2 && rs[1].ID == failID && rs[1].State == jobs.Failed && rs[1].Error == "boom"
	})
}
