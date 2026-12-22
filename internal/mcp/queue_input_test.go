package mcp

import (
	"context"
	"errors"
	"strings"
	"testing"

	"goui/internal/jobs"
)

// A tool with runInput receives the job's input channel: the job is input-safe
// and goui_queue_input's path feeds it while it runs.
func TestQueueInputToTool(t *testing.T) {
	reg := map[string]tool{
		"feed": {Name: "feed", runInput: func(a args, in <-chan jobs.Input) (any, error) {
			var lines []string
			for i := range in {
				lines = append(lines, i.Data)
				if len(lines) == 2 {
					break
				}
			}
			return strings.Join(lines, ","), nil
		}},
		"plain": {Name: "plain", run: func(args) (any, error) { return "ok", nil }},
	}
	q := testQueue(t, 2, reg)

	out, err := q.submit(args{"tool": "feed"})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	id := m["job_id"].(uint64)
	if m["input_safe"] != true {
		t.Fatalf("a tool with runInput must be input-safe: %+v", m)
	}
	j := q.byID[id]
	if _, err := q.input(args{"job_id": float64(id), "input": "one"}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.input(args{"job_id": float64(id), "input": "two"}); err != nil {
		t.Fatal(err)
	}
	res, err := j.Wait(context.Background())
	if err != nil || res != "one,two" {
		t.Fatalf("wait = %v, %v", res, err)
	}

	// A tool without runInput refuses input.
	out, err = q.submit(args{"tool": "plain"})
	if err != nil {
		t.Fatal(err)
	}
	pid := out.(map[string]any)["job_id"].(uint64)
	if _, err := q.input(args{"job_id": float64(pid), "input": "x"}); err == nil {
		t.Fatal("a plain tool must refuse input")
	}
	if _, err := q.input(args{"job_id": float64(id)}); err == nil {
		t.Fatal("input without a payload must be refused")
	}
}

// A tool that only has runInput can still be called directly: it gets a closed
// input channel rather than a nil-function panic.
func TestInputOnlyToolDirectCall(t *testing.T) {
	tl := tool{Name: "feed", runInput: func(a args, in <-chan jobs.Input) (any, error) {
		for range in {
			return nil, errors.New("unexpected input")
		}
		return "end of input", nil
	}}
	res, err := tl.call(args{})
	if err != nil || res != "end of input" {
		t.Fatalf("call = %v, %v", res, err)
	}
}
