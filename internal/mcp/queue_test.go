package mcp

import (
	"context"
	"errors"
	"testing"

	"goui/internal/jobs"
)

func testQueue(t *testing.T, maxParallel int, reg map[string]tool) *queueState {
	t.Helper()
	q := newQueueState(reg, maxParallel)
	t.Cleanup(q.shutdown)
	return q
}

func TestQueueSubmitRunsTool(t *testing.T) {
	var got args
	reg := map[string]tool{
		"echo": {Name: "echo", run: func(a args) (any, error) {
			got = a
			return "ok", nil
		}},
	}
	q := testQueue(t, 2, reg)
	out, err := q.submit(args{"tool": "echo", "arguments": map[string]any{"text": "hi"}})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	id := m["job_id"].(uint64)
	if m["mode"] != "background" || m["access"] != "exclusive" {
		t.Fatalf("submit = %+v", m)
	}
	if res := m["resources"].([]jobs.Resource); len(res) != 1 || res[0] != "app:goui" {
		t.Fatalf("resources = %v", m["resources"])
	}
	j := q.byID[id]
	res, err := j.Wait(context.Background())
	if err != nil || res != "ok" {
		t.Fatalf("wait = %v, %v", res, err)
	}
	if got.str("text") != "hi" {
		t.Fatalf("tool args = %+v", got)
	}
	st, err := q.status(args{"job_id": float64(id)})
	if err != nil {
		t.Fatal(err)
	}
	sm := st.(map[string]any)
	if sm["state"] != jobs.Done || sm["result"] != "ok" {
		t.Fatalf("status = %+v", sm)
	}
}

func TestQueueDefaultsFromHWND(t *testing.T) {
	reg := map[string]tool{"read": {Name: "read", run: func(args) (any, error) { return nil, nil }}}
	q := testQueue(t, 1, reg)
	out, err := q.submit(args{"tool": "read", "arguments": map[string]any{"hwnd": "0x1234"}})
	if err != nil {
		t.Fatal(err)
	}
	res := out.(map[string]any)["resources"].([]jobs.Resource)
	if len(res) != 1 || res[0] != "window:0x1234" {
		t.Fatalf("resources = %v", res)
	}
	out, err = q.submit(args{"tool": "read", "resources": []any{"window:1", "session:rdp"},
		"mode": "foreground", "access": "shared"})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	res = m["resources"].([]jobs.Resource)
	if len(res) != 2 || res[0] != "window:1" || res[1] != "session:rdp" {
		t.Fatalf("resources = %v", m["resources"])
	}
	if m["mode"] != "foreground" || m["access"] != "shared" {
		t.Fatalf("mode/access = %v/%v", m["mode"], m["access"])
	}
}

func TestQueueValidation(t *testing.T) {
	q := testQueue(t, 1, map[string]tool{"x": {Name: "x", run: func(args) (any, error) { return nil, nil }}})
	for _, tt := range []args{
		{},
		{"tool": "nope"},
		{"tool": "goui_queue_status"},
		{"tool": "x", "arguments": "not-an-object"},
	} {
		if _, err := q.submit(tt); err == nil {
			t.Errorf("submit(%v) succeeded, want error", tt)
		}
	}
	if _, err := q.status(args{"job_id": float64(999)}); err == nil {
		t.Error("status of unknown job succeeded")
	}
	if _, err := q.cancel(args{}); err == nil {
		t.Error("cancel without job_id succeeded")
	}
}

func TestQueueCancelQueuedAndRunning(t *testing.T) {
	blockStarted := make(chan struct{})
	release := make(chan struct{})
	reg := map[string]tool{
		"block": {Name: "block", run: func(args) (any, error) {
			close(blockStarted)
			<-release
			return "released", nil
		}},
		"quick": {Name: "quick", run: func(args) (any, error) { return "quick", nil }},
	}
	q := testQueue(t, 1, reg)
	out, err := q.submit(args{"tool": "block"})
	if err != nil {
		t.Fatal(err)
	}
	firstID := out.(map[string]any)["job_id"].(uint64)
	<-blockStarted
	out, err = q.submit(args{"tool": "quick"})
	if err != nil {
		t.Fatal(err)
	}
	secondID := out.(map[string]any)["job_id"].(uint64)

	if _, err := q.cancel(args{"job_id": float64(secondID)}); err != nil {
		t.Fatal(err)
	}
	if j := q.byID[secondID]; j.State() != jobs.Canceled {
		t.Fatalf("queued job state = %s", j.State())
	}

	// Cancelling a running job marks it canceled once the call returns.
	if _, err := q.cancel(args{"job_id": float64(firstID)}); err != nil {
		t.Fatal(err)
	}
	close(release)
	j := q.byID[firstID]
	if _, err := j.Wait(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatalf("running job wait err = %v", err)
	}
	if j.State() != jobs.Canceled {
		t.Fatalf("running job state = %s", j.State())
	}
}

func TestQueueStatusOverview(t *testing.T) {
	release := make(chan struct{})
	q := testQueue(t, 2, map[string]tool{"x": {Name: "x", run: func(args) (any, error) {
		<-release
		return nil, nil
	}}})
	out, err := q.submit(args{"tool": "x"})
	if err != nil {
		t.Fatal(err)
	}
	id := out.(map[string]any)["job_id"].(uint64)
	st, err := q.status(args{})
	if err != nil {
		t.Fatal(err)
	}
	status := st.(jobs.Status)
	if status.MaxParallel != 2 || status.Totals.Submitted != 1 {
		t.Fatalf("status = %+v", status)
	}
	if len(status.Running) != 1 || status.Running[0].Name != "x" {
		t.Fatalf("running = %+v", status.Running)
	}
	close(release)
	if _, err := q.byID[id].Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
}
