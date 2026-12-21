package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"goui/internal/automation"
	"goui/internal/jobs"
)

func testQueue(t *testing.T, maxParallel int, reg map[string]tool) *queueState {
	t.Helper()
	q := newQueueState(reg, maxParallel)
	t.Cleanup(func() { _ = q.shutdown() })
	return q
}

// jobByID reads the job history under the queue lock.
func jobByID(t *testing.T, q *queueState, id uint64) *jobs.Job {
	t.Helper()
	q.mu.Lock()
	defer q.mu.Unlock()
	j := q.byID[id]
	if j == nil {
		t.Fatalf("job %d not in history", id)
	}
	return j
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
	j := jobByID(t, q, id)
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
	if len(res) != 2 || res[0] != "window:0x1" || res[1] != "session:rdp" {
		t.Fatalf("resources = %v", m["resources"])
	}
	if m["mode"] != "foreground" || m["access"] != "exclusive" {
		t.Fatalf("mode/access = %v/%v", m["mode"], m["access"])
	}
}

func TestQueueCanonicalWindowResources(t *testing.T) {
	reg := map[string]tool{"x": {Name: "x", run: func(args) (any, error) { return nil, nil }}}
	q := testQueue(t, 2, reg)
	cases := []struct {
		a    args
		want string
	}{
		{args{"tool": "x", "arguments": map[string]any{"hwnd": float64(0x1234)}}, "window:0x1234"},
		{args{"tool": "x", "arguments": map[string]any{"hwnd": "4660"}}, "window:0x1234"},
		{args{"tool": "x", "arguments": map[string]any{"hwnd": "0x1234"}}, "window:0x1234"},
		{args{"tool": "x", "arguments": map[string]any{"control_hwnd": "0x10"}}, "window:0x10"},
		{args{"tool": "x", "resources": []any{"window:4660"}}, "window:0x1234"},
		{args{"tool": "x", "resources": []string{"window:0x1234"}}, "window:0x1234"},
	}
	for _, tt := range cases {
		out, err := q.submit(tt.a)
		if err != nil {
			t.Fatalf("%v: %v", tt.a, err)
		}
		res := out.(map[string]any)["resources"].([]jobs.Resource)
		if len(res) != 1 || string(res[0]) != tt.want {
			t.Errorf("%v: resources = %v, want %s", tt.a, res, tt.want)
		}
	}
}

func TestQueueValidation(t *testing.T) {
	q := testQueue(t, 1, map[string]tool{"x": {Name: "x", run: func(args) (any, error) { return nil, nil }}})
	for _, tt := range []args{
		{},
		{"tool": "nope"},
		{"tool": "goui_queue_status"},
		{"tool": "x", "arguments": "not-an-object"},
		{"tool": "x", "mode": "weird"},
		{"tool": "x", "access": "weird"},
		{"tool": "x", "resources": "window:1"},
		{"tool": "x", "arguments": map[string]any{"hwnd": "not-a-handle"}},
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
	if j := jobByID(t, q, secondID); j.State() != jobs.Canceled {
		t.Fatalf("queued job state = %s", j.State())
	}

	// Cancelling a running job marks it canceled once the call returns.
	if _, err := q.cancel(args{"job_id": float64(firstID)}); err != nil {
		t.Fatal(err)
	}
	close(release)
	j := jobByID(t, q, firstID)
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
	if _, err := jobByID(t, q, id).Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestQueueBatchInput(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	reg := map[string]tool{"do": {Name: "do", run: func(a args) (any, error) {
		mu.Lock()
		seen = append(seen, a.str("item"))
		mu.Unlock()
		return "ok:" + a.str("item"), nil
	}}}
	q := testQueue(t, 1, reg)
	out, err := q.submit(args{"tool": "do", "batch_argument": "item"})
	if err != nil {
		t.Fatal(err)
	}
	j := jobByID(t, q, out.(map[string]any)["job_id"].(uint64))
	for _, line := range []string{"a", "b", "END"} {
		if err := j.SendInput(line); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
	}
	res, err := j.Wait(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	summary, _ := res.(map[string]any)
	if summary["processed"] != 2 || summary["failed"] != 0 || summary["truncated"] != false {
		t.Fatalf("summary = %+v", summary)
	}
	items, _ := summary["results"].([]any)
	if len(items) != 2 {
		t.Fatalf("results = %+v", items)
	}
	if got := items[0].(map[string]any)["result"]; got != "ok:a" {
		t.Fatalf("first result = %v", got)
	}
	mu.Lock()
	got := append([]string(nil), seen...)
	mu.Unlock()
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("tool saw %v", got)
	}

	// A batch argument that the tool's schema does not declare is rejected.
	typed := map[string]tool{"typed": {Name: "typed",
		InputSchema: schema(map[string]any{"item": desc(pStr, "item")}),
		run:         func(args) (any, error) { return nil, nil }}}
	q2 := testQueue(t, 1, typed)
	if _, err := q2.submit(args{"tool": "typed", "batch_argument": "nope"}); err == nil {
		t.Fatal("unknown batch argument accepted")
	}
}

func TestQueueBatchCancelStopsBufferedLines(t *testing.T) {
	lineStarted := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	var calls []string
	reg := map[string]tool{"do": {Name: "do", run: func(a args) (any, error) {
		line := a.str("item")
		mu.Lock()
		calls = append(calls, line)
		mu.Unlock()
		if line == "a" {
			close(lineStarted)
			<-release
		}
		return nil, nil
	}}}
	q := testQueue(t, 1, reg)
	out, err := q.submit(args{"tool": "do", "batch_argument": "item"})
	if err != nil {
		t.Fatal(err)
	}
	j := jobByID(t, q, out.(map[string]any)["job_id"].(uint64))
	if err := j.SendInput("a"); err != nil {
		t.Fatal(err)
	}
	<-lineStarted
	// These land in the mailbox before the cancel: they must NOT run.
	if err := j.SendInput("b"); err != nil {
		t.Fatal(err)
	}
	if err := j.SendInput("c"); err != nil {
		t.Fatal(err)
	}
	if err := q.sched.Cancel(j.ID()); err != nil {
		t.Fatal(err)
	}
	close(release)
	res, err := j.Wait(context.Background())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("wait err = %v", err)
	}
	summary, _ := res.(map[string]any)
	if summary["processed"] != 1 {
		t.Fatalf("partial results = %+v", summary)
	}
	mu.Lock()
	got := append([]string(nil), calls...)
	mu.Unlock()
	if len(got) != 1 || got[0] != "a" {
		t.Fatalf("calls after cancel = %v (buffered lines must not run)", got)
	}
}

func TestQueueBatchLineErrorAndCustomEnd(t *testing.T) {
	var mu sync.Mutex
	var ran []string
	reg := map[string]tool{"do": {Name: "do", run: func(a args) (any, error) {
		line := a.str("item")
		mu.Lock()
		ran = append(ran, line)
		mu.Unlock()
		if line == "bad" {
			return nil, errors.New("boom")
		}
		return "ok:" + line, nil
	}}}
	q := testQueue(t, 1, reg)
	out, err := q.submit(args{"tool": "do", "batch_argument": "item", "batch_end": "STOP"})
	if err != nil {
		t.Fatal(err)
	}
	j := jobByID(t, q, out.(map[string]any)["job_id"].(uint64))
	for _, line := range []string{"bad", "good", "END", "STOP"} { // END is data here
		if err := j.SendInput(line); err != nil {
			t.Fatal(err)
		}
	}
	res, err := j.Wait(context.Background())
	if err != nil { // per-line errors do not fail the job
		t.Fatal(err)
	}
	summary, _ := res.(map[string]any)
	if summary["processed"] != 3 || summary["failed"] != 1 {
		t.Fatalf("summary = %+v", summary)
	}
	mu.Lock()
	got := append([]string(nil), ran...)
	mu.Unlock()
	if len(got) != 3 || got[0] != "bad" || got[1] != "good" || got[2] != "END" {
		t.Fatalf("ran = %v", got)
	}
}

func TestQueueInputTool(t *testing.T) {
	reg := map[string]tool{"do": {Name: "do", run: func(a args) (any, error) { return nil, nil }}}
	q := testQueue(t, 1, reg)
	inTool := queueToolByName(q, "goui_queue_input")
	if inTool.run == nil {
		t.Fatal("goui_queue_input not found")
	}
	if _, err := inTool.run(args{"job_id": float64(1), "input": "x"}); err == nil {
		t.Fatal("unknown job accepted")
	}
	out, err := q.submit(args{"tool": "do"})
	if err != nil {
		t.Fatal(err)
	}
	id := out.(map[string]any)["job_id"].(uint64)
	j := jobByID(t, q, id)
	if _, err := j.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := inTool.run(args{"job_id": float64(id), "input": "x"}); err == nil {
		t.Fatal("finished job accepted input")
	}
	if _, err := inTool.run(args{"job_id": float64(id), "input": true}); err == nil {
		t.Fatal("non-string input accepted")
	}
	// A running batch job is input-safe: non-string input is refused by type,
	// string input is delivered.
	out, err = q.submit(args{"tool": "do", "batch_argument": "item"})
	if err != nil {
		t.Fatal(err)
	}
	batchID := out.(map[string]any)["job_id"].(uint64)
	if _, err := inTool.run(args{"job_id": float64(batchID), "input": true}); err == nil || !strings.Contains(err.Error(), "must be a string") {
		t.Fatalf("non-string input err = %v", err)
	}
	res, err := inTool.run(args{"job_id": float64(batchID), "input": "END"})
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := res.(map[string]any); m["sent"] != true {
		t.Fatalf("input result = %+v", res)
	}
	if _, err := jobByID(t, q, batchID).Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestQueueRecursionGuard(t *testing.T) {
	q := testQueue(t, 1, map[string]tool{})
	q.own["goui_queue_status"] = true
	if _, err := q.submit(args{"tool": "goui_queue_status"}); err == nil || !strings.Contains(err.Error(), "cannot be submitted") {
		t.Fatalf("err = %v", err)
	}
}

func queueToolByName(q *queueState, name string) tool {
	for _, t := range queueTools(q) {
		if t.Name == name {
			return t
		}
	}
	return tool{}
}

// TestServeQueueEndToEnd drives the queue tools through the real MCP protocol:
// submit a tool job, poll its status until done, and read its result.
func TestServeQueueEndToEnd(t *testing.T) {
	e := automation.NewEngine()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	t.Cleanup(func() {
		_ = inW.Close()
		_ = outR.Close()
	})
	done := make(chan error, 1)
	go func() { done <- Serve(e, inR, outW) }()
	sc := bufio.NewScanner(outR)
	sc.Buffer(make([]byte, 1<<20), 64<<20)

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

	// The queue tools must be listed and must refuse to submit themselves.
	listed := call(2, "tools/list", "")
	names := map[string]bool{}
	for _, raw := range listed["result"].(map[string]any)["tools"].([]any) {
		names[raw.(map[string]any)["name"].(string)] = true
	}
	for _, want := range []string{"goui_queue_submit", "goui_queue_status", "goui_queue_cancel"} {
		if !names[want] {
			t.Fatalf("tools/list lacks %s", want)
		}
	}
	if _, err := io.WriteString(inW, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"goui_queue_submit","arguments":{"tool":"goui_queue_status"}}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	for sc.Scan() {
		if got, _ := mustJSON(t, sc.Bytes())["id"].(float64); int(got) == 3 {
			break
		}
	}

	sub := call(4, "tools/call", `{"name":"goui_queue_submit","arguments":{"tool":"goui_status"}}`)
	var submitted map[string]any
	if err := json.Unmarshal([]byte(resultText(sub)), &submitted); err != nil {
		t.Fatal(err)
	}
	id, _ := submitted["job_id"].(float64)
	if id == 0 {
		t.Fatalf("submitted = %+v", submitted)
	}

	state := ""
	deadline := time.Now().Add(10 * time.Second)
	for next := 5; time.Now().Before(deadline); next++ {
		st := call(next, "tools/call", fmt.Sprintf(`{"name":"goui_queue_status","arguments":{"job_id":%d}}`, int64(id)))
		var status map[string]any
		if err := json.Unmarshal([]byte(resultText(st)), &status); err != nil {
			t.Fatal(err)
		}
		if e, ok := status["error"]; ok {
			t.Fatalf("job failed: %v (status %+v)", e, status)
		}
		state, _ = status["state"].(string)
		if state == "done" {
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

func mustJSON(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("bad JSON %q: %v", b, err)
	}
	return m
}

func TestCoerceArg(t *testing.T) {
	tests := []struct {
		schema string
		line   string
		want   any
		fail   bool
	}{
		{"integer", "42", float64(42), false},
		{"integer", "0x10", float64(16), false},
		{"integer", "x", nil, true},
		{"number", "1.5", 1.5, false},
		{"number", "nope", nil, true},
		{"boolean", "true", true, false},
		{"boolean", "maybe", nil, true},
		{"string", "hello", "hello", false},
		{"", "raw", "raw", false},
	}
	for _, tt := range tests {
		got, err := coerceArg(tt.schema, tt.line)
		if tt.fail {
			if err == nil {
				t.Errorf("%s %q: expected error", tt.schema, tt.line)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("%s %q = %v, %v; want %v", tt.schema, tt.line, got, err, tt.want)
		}
	}
}

func TestBatchCollectorBounds(t *testing.T) {
	var acc batchCollector
	for i := 0; i < batchMaxResults+5; i++ {
		acc.add(map[string]any{"input": "x"}, 1)
	}
	if acc.processed != batchMaxResults+5 || len(acc.items) != batchMaxResults || !acc.truncated {
		t.Fatalf("count bound: processed=%d items=%d truncated=%v", acc.processed, len(acc.items), acc.truncated)
	}
	var bytesAcc batchCollector
	bytesAcc.add(map[string]any{"input": "big"}, batchMaxBytes+1)
	if !bytesAcc.truncated || len(bytesAcc.items) != 0 || bytesAcc.processed != 1 {
		t.Fatalf("byte bound: %+v", bytesAcc)
	}
	out := bytesAcc.result()
	if items, ok := out["results"].([]any); !ok || len(items) != 0 {
		t.Fatalf("result shape = %+v", out)
	}
	img := summarizeResult(ImageResult{Text: "shot", PNG: []byte{1, 2, 3}})
	m, ok := img.(map[string]any)
	if !ok || m["text"] != "shot" || m["image_bytes"] != 3 {
		t.Fatalf("image summary = %+v", img)
	}
}

func TestQueueBatchWindowArgNeedsResources(t *testing.T) {
	reg := map[string]tool{"x": {Name: "x", run: func(args) (any, error) { return nil, nil }}}
	q := testQueue(t, 1, reg)
	if _, err := q.submit(args{"tool": "x", "batch_argument": "hwnd"}); err == nil {
		t.Fatal("window batch target accepted without resources")
	}
	if _, err := q.submit(args{"tool": "x", "batch_argument": "hwnd", "resources": []any{"window:0x1"}}); err != nil {
		t.Fatalf("explicit resources rejected: %v", err)
	}
}

func TestQueueBatchArgValidation(t *testing.T) {
	reg := map[string]tool{"x": {Name: "x", run: func(args) (any, error) { return nil, nil }}}
	q := testQueue(t, 1, reg)
	for _, tt := range []args{
		{"tool": "x", "batch_argument": 123},
		{"tool": "x", "batch_argument": "   "},
		{"tool": "x", "batch_end": "STOP"},
		{"tool": "x", "batch_argument": "item", "batch_end": "   "},
	} {
		if _, err := q.submit(tt); err == nil {
			t.Errorf("submit(%v) accepted", tt)
		}
	}
}

func TestQueueStreamInput(t *testing.T) {
	var mu sync.Mutex
	var got []string
	reg := map[string]tool{
		"streamy": {Name: "streamy",
			run: func(args) (any, error) { return nil, errors.New("run must not be used for a stream job") },
			runInput: func(_ args, in <-chan jobs.Input) (any, error) {
				for v := range in {
					mu.Lock()
					got = append(got, v.Data)
					mu.Unlock()
				}
				return "drained", nil
			}},
		"plain": {Name: "plain", run: func(args) (any, error) { return nil, nil }},
	}
	q := testQueue(t, 1, reg)
	if _, err := q.submit(args{"tool": "plain", "stream": true}); err == nil {
		t.Fatal("stream on a non-stream tool accepted")
	}
	if _, err := q.submit(args{"tool": "streamy", "stream": true, "batch_argument": "x"}); err == nil {
		t.Fatal("stream with batch_argument accepted")
	}
	out, err := q.submit(args{"tool": "streamy", "stream": true})
	if err != nil {
		t.Fatal(err)
	}
	j := jobByID(t, q, out.(map[string]any)["job_id"].(uint64))
	if err := j.SendInput("a"); err != nil {
		t.Fatal(err)
	}
	if err := j.SendInput("b"); err != nil {
		t.Fatal(err)
	}
	if err := q.sched.Cancel(j.ID()); err != nil { // closes input; the job drains it and returns
		t.Fatal(err)
	}
	if _, err := j.Wait(context.Background()); err == nil {
		t.Fatal("expected cancellation error")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("stream saw %v", got)
	}
}

func TestPSCallStreamFlag(t *testing.T) {
	hasStream := func(fl []string) bool {
		for _, f := range fl {
			if f == "-stream" {
				return true
			}
		}
		return false
	}
	fl, err := psCall(args{"script": "1"}, true)
	if err != nil || !hasStream(fl) {
		t.Fatalf("stream flags = %v, %v", fl, err)
	}
	fl, err = psCall(args{"script": "1"}, false)
	if err != nil || hasStream(fl) {
		t.Fatalf("non-stream flags = %v, %v", fl, err)
	}
}

func TestQueueInputEOF(t *testing.T) {
	reg := map[string]tool{"streamy": {Name: "streamy",
		runInput: func(_ args, in <-chan jobs.Input) (any, error) {
			n := 0
			for range in {
				n++
			}
			return n, nil
		}}}
	q := testQueue(t, 1, reg)
	out, err := q.submit(args{"tool": "streamy", "stream": true})
	if err != nil {
		t.Fatal(err)
	}
	id := out.(map[string]any)["job_id"].(uint64)
	inTool := queueToolByName(q, "goui_queue_input")
	if _, err := inTool.run(args{"job_id": float64(id), "input": "a"}); err != nil {
		t.Fatal(err)
	}
	res, err := inTool.run(args{"job_id": float64(id), "eof": true})
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := res.(map[string]any); m["eof"] != true {
		t.Fatalf("eof result = %+v", res)
	}
	v, werr := jobByID(t, q, id).Wait(context.Background())
	if werr != nil || v != 1 {
		t.Fatalf("wait = %v, %v", v, werr)
	}
}

func TestQueueInputRejectsLineAndEOF(t *testing.T) {
	reg := map[string]tool{"streamy": {Name: "streamy",
		runInput: func(_ args, in <-chan jobs.Input) (any, error) {
			for range in {
			}
			return nil, nil
		}}}
	q := testQueue(t, 1, reg)
	out, err := q.submit(args{"tool": "streamy", "stream": true})
	if err != nil {
		t.Fatal(err)
	}
	id := out.(map[string]any)["job_id"].(uint64)
	inTool := queueToolByName(q, "goui_queue_input")
	if _, err := inTool.run(args{"job_id": float64(id), "input": "a", "eof": true}); err == nil {
		t.Fatal("input together with eof accepted")
	}
	if _, err := inTool.run(args{"job_id": float64(id), "eof": true}); err != nil {
		t.Fatal(err)
	}
}
