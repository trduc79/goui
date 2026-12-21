package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"

	"goui/internal/automation"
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

// TestServeQueueEndToEnd drives the queue tools through the real MCP protocol:
// submit a tool job, poll its status until done, and read its result.
func TestServeQueueEndToEnd(t *testing.T) {
	e := automation.NewEngine()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- Serve(e, inR, outW) }()
	sc := bufio.NewScanner(outR)

	call := func(id int, method, params string) map[string]any {
		t.Helper()
		p := ""
		if params != "" {
			p = `,"params":` + params
		}
		if _, err := io.WriteString(inW, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q%s}`+"\n", id, method, p)); err != nil {
			t.Fatal(err)
		}
		for sc.Scan() {
			var m map[string]any
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				t.Fatalf("bad response %q: %v", sc.Text(), err)
			}
			if got, _ := m["id"].(float64); int(got) == id {
				return m
			}
		}
		t.Fatal("no response")
		return nil
	}
	resultText := func(m map[string]any) string {
		t.Helper()
		res, _ := m["result"].(map[string]any)
		content, _ := res["content"].([]any)
		if len(content) == 0 {
			t.Fatalf("no content in %+v", m)
		}
		text, _ := content[0].(map[string]any)["text"].(string)
		return text
	}

	call(1, "initialize", `{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}`)
	sub := call(2, "tools/call", `{"name":"goui_queue_submit","arguments":{"tool":"goui_status"}}`)
	var submitted map[string]any
	if err := json.Unmarshal([]byte(resultText(sub)), &submitted); err != nil {
		t.Fatal(err)
	}
	id, _ := submitted["job_id"].(float64)
	if id == 0 {
		t.Fatalf("submitted = %+v", submitted)
	}

	state := ""
	for i := 0; i < 100 && state != "done"; i++ {
		st := call(3+i, "tools/call", fmt.Sprintf(`{"name":"goui_queue_status","arguments":{"job_id":%d}}`, int64(id)))
		var status map[string]any
		if err := json.Unmarshal([]byte(resultText(st)), &status); err != nil {
			t.Fatal(err)
		}
		state, _ = status["state"].(string)
		if state == "done" {
			if status["result"] == nil {
				t.Fatalf("done job without result: %+v", status)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if state != "done" {
		t.Fatalf("job state = %q", state)
	}

	_ = inW.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return after input closed")
	}
}
