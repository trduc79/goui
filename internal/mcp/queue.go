package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"goui/internal/automation"
	"goui/internal/jobs"
)

// maxJobHistory bounds how many finished jobs stay addressable by id.
const maxJobHistory = 200

// queueState owns the MCP server's job scheduler and the jobs submitted to it.
// It lets an agent run long tool calls in the background, keep the foreground
// lane exclusive, and declare which windows/apps each job touches so
// incompatible jobs never run at the same time.
type queueState struct {
	sched *jobs.Scheduler

	mu              sync.Mutex
	byID            map[uint64]*jobs.Job
	cancelRequested map[uint64]bool

	reg map[string]tool // the server's tool registry (filled before calls)
	own map[string]bool // tools that must not be submitted as jobs
}

func newQueueState(reg map[string]tool, maxParallel int) *queueState {
	if maxParallel < 1 {
		maxParallel = 1
	}
	return &queueState{
		sched:           jobs.New(jobs.Options{MaxParallel: maxParallel}),
		byID:            map[uint64]*jobs.Job{},
		cancelRequested: map[uint64]bool{},
		reg:             reg,
		own:             map[string]bool{},
	}
}

// queueParallel is the default background parallelism (env override).
func queueParallel() int {
	if v := strings.TrimSpace(os.Getenv("GOUIS_QUEUE_PARALLEL")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return 4
}

// parseHandle parses a window handle written as decimal or 0x-hex.
func parseHandle(s string) (uintptr, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	base := 10
	if strings.HasPrefix(strings.ToLower(s), "0x") {
		base = 16
		s = s[2:]
	}
	n, err := strconv.ParseUint(s, base, 64)
	if err != nil {
		return 0, false
	}
	return uintptr(n), true
}

// canonicalResource normalizes numeric window resources so the same window
// always maps to the same lock: "window:4660" and "window:0x1234" both become
// "window:0x1234".
func canonicalResource(s string) jobs.Resource {
	s = strings.TrimSpace(s)
	const prefix = "window:"
	if len(s) > len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		if h, ok := parseHandle(s[len(prefix):]); ok {
			return jobs.Resource(fmt.Sprintf("window:0x%x", h))
		}
	}
	return jobs.Resource(s)
}

// defaultResources derives resource locks from a tool call's arguments: every
// explicit window/control target, or the whole app when none is given.
func defaultResources(a args) ([]jobs.Resource, error) {
	var out []jobs.Resource
	add := func(h uintptr) {
		if h == 0 {
			return
		}
		r := jobs.Resource(fmt.Sprintf("window:0x%x", h))
		for _, x := range out {
			if x == r {
				return
			}
		}
		out = append(out, r)
	}
	for _, key := range []string{"hwnd", "control_hwnd"} {
		if !a.has(key) {
			continue
		}
		h, _, err := hwndArg(a, key)
		if err != nil {
			return nil, err
		}
		add(h)
	}
	if s := a.str("window"); s != "" {
		q := automation.ParseWindowTarget(s)
		if q.HWND != 0 {
			add(q.HWND)
		}
	}
	if len(out) == 0 {
		out = append(out, "app:goui")
	}
	return out, nil
}

// submitArgs builds a scheduler spec from the submit tool arguments.
func (q *queueState) submitArgs(a args) (jobs.Spec, error) {
	name := a.str("tool")
	if name == "" {
		return jobs.Spec{}, errors.New("tool is required")
	}
	if q.own[name] {
		return jobs.Spec{}, errors.New("queue tools cannot be submitted as jobs")
	}
	t, ok := q.reg[name]
	if !ok {
		return jobs.Spec{}, fmt.Errorf("unknown tool %q", name)
	}
	jobArgs := args{}
	switch raw := a["arguments"].(type) {
	case nil:
	case args:
		for k, v := range raw {
			jobArgs[k] = v
		}
	case map[string]any:
		for k, v := range raw {
			jobArgs[k] = v
		}
	default:
		return jobs.Spec{}, errors.New("arguments must be an object")
	}
	var mode jobs.Mode
	switch strings.ToLower(strings.TrimSpace(a.str("mode"))) {
	case "", "background":
		mode = jobs.Background
	case "foreground":
		mode = jobs.Foreground
	default:
		return jobs.Spec{}, fmt.Errorf("mode must be background or foreground, got %q", a.str("mode"))
	}
	var access jobs.Access
	switch strings.ToLower(strings.TrimSpace(a.str("access"))) {
	case "", "exclusive":
		access = jobs.Exclusive
	case "shared":
		access = jobs.Shared
	default:
		return jobs.Spec{}, fmt.Errorf("access must be exclusive or shared, got %q", a.str("access"))
	}
	var resources []jobs.Resource
	switch raw := a["resources"].(type) {
	case nil:
	case []any:
		for _, v := range raw {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				resources = append(resources, canonicalResource(s))
			}
		}
	case []string:
		for _, s := range raw {
			if strings.TrimSpace(s) != "" {
				resources = append(resources, canonicalResource(s))
			}
		}
	default:
		return jobs.Spec{}, errors.New("resources must be an array of strings")
	}
	explicitResources := len(resources) > 0
	if len(resources) == 0 {
		def, err := defaultResources(jobArgs)
		if err != nil {
			return jobs.Spec{}, err
		}
		resources = def
	}
	desc := a.str("name")
	if desc == "" {
		desc = name
	}
	batchArg := ""
	if raw, ok := a["batch_argument"]; ok && raw != nil {
		str, ok := raw.(string)
		if !ok || strings.TrimSpace(str) == "" {
			return jobs.Spec{}, errors.New("batch_argument must be a non-empty string")
		}
		batchArg = strings.TrimSpace(str)
	}
	endMarker := "END"
	if raw, ok := a["batch_end"]; ok && raw != nil {
		str, ok := raw.(string)
		if !ok || strings.TrimSpace(str) == "" {
			return jobs.Spec{}, errors.New("batch_end must be a non-empty string")
		}
		if batchArg == "" {
			return jobs.Spec{}, errors.New("batch_end requires batch_argument")
		}
		endMarker = strings.TrimSpace(str)
	}
	spec := jobs.Spec{
		Name:      desc,
		Mode:      mode,
		Access:    access,
		Resources: resources,
		Priority:  int(a.num("priority", 0)),
	}
	stream := a.boolean("stream")
	switch {
	case batchArg != "" && stream:
		return jobs.Spec{}, errors.New("stream and batch_argument are mutually exclusive")
	case batchArg != "":
		schemaType, ok := argType(t, batchArg)
		if !ok && len(t.InputSchema) > 0 {
			return jobs.Spec{}, fmt.Errorf("tool %q has no argument %q", name, batchArg)
		}
		switch batchArg {
		case "hwnd", "control_hwnd", "window":
			// Each line can target a different window, so the base
			// arguments cannot determine the locks.
			if !explicitResources {
				return jobs.Spec{}, fmt.Errorf("resources are required when batch_argument targets windows (%q)", batchArg)
			}
		}
		spec.InputSafe = true
		spec.Run = func(ctx context.Context, in <-chan jobs.Input) (any, error) {
			acc := batchCollector{}
			for {
				if err := ctx.Err(); err != nil {
					return acc.result(), err
				}
				select {
				case <-ctx.Done():
					return acc.result(), ctx.Err()
				case v, ok := <-in:
					if !ok {
						return acc.result(), nil
					}
					// The select above can pick a buffered line even when the
					// context was cancelled in between: never start it then.
					if err := ctx.Err(); err != nil {
						return acc.result(), err
					}
					if v.Data == endMarker {
						return acc.result(), nil
					}
					item := map[string]any{"input": v.Data}
					argValue, cerr := coerceArg(schemaType, v.Data)
					if cerr != nil {
						item["error"] = "invalid input: " + cerr.Error()
						acc.failed++
						acc.add(item, len(v.Data))
						continue
					}
					callArgs := args{}
					for k, val := range jobArgs {
						callArgs[k] = val
					}
					callArgs[batchArg] = argValue
					res, err := t.run(callArgs)
					item["result"] = summarizeResult(res)
					if err != nil {
						item["error"] = err.Error()
						acc.failed++
					}
					acc.add(item, resultSize(v.Data, res))
				}
			}
		}
	case stream:
		if t.runInput == nil {
			return jobs.Spec{}, fmt.Errorf("tool %q does not support streaming input", name)
		}
		spec.InputSafe = true
		spec.Run = func(_ context.Context, in <-chan jobs.Input) (any, error) {
			return t.runInput(jobArgs, in)
		}
	default:
		spec.Run = func(context.Context, <-chan jobs.Input) (any, error) {
			// Tool calls do not take a context: a cancelled running job stops
			// being marked running only once the current call returns.
			return t.run(jobArgs)
		}
	}
	return spec, nil
}

// Bounds on retained batch results, so a long batch cannot hold unbounded
// memory in the job history.
const (
	batchMaxResults = 100
	batchMaxBytes   = 1 << 20
)

// batchCollector keeps a bounded prefix of per-line results plus counters.
type batchCollector struct {
	items     []any
	bytes     int
	processed int
	failed    int
	truncated bool
}

func (b *batchCollector) add(item map[string]any, size int) {
	b.processed++
	if b.truncated || len(b.items) >= batchMaxResults || b.bytes+size > batchMaxBytes {
		b.truncated = true
		return
	}
	b.items = append(b.items, item)
	b.bytes += size
}

func (b *batchCollector) result() map[string]any {
	items := b.items
	if items == nil {
		items = []any{}
	}
	return map[string]any{
		"processed": b.processed,
		"failed":    b.failed,
		"truncated": b.truncated,
		"results":   items,
	}
}

// summarizeResult keeps image results small enough for a job history entry.
func summarizeResult(v any) any {
	if img, ok := v.(ImageResult); ok {
		return map[string]any{"text": img.Text, "image_bytes": len(img.PNG)}
	}
	return v
}

func resultSize(input string, v any) int {
	size := len(input)
	switch r := v.(type) {
	case ImageResult:
		size += len(r.Text) + 16 // retained as text + byte count
	case string:
		size += len(r)
	case nil:
	default:
		size += 512 // rough default; the count cap bounds the rest
	}
	return size
}

// coerceArg converts an input line to the tool argument's declared type.
func coerceArg(schemaType, line string) (any, error) {
	switch schemaType {
	case "integer":
		n, err := parseInt(strings.TrimSpace(line), "input")
		if err != nil {
			return nil, err
		}
		return float64(n), nil
	case "number":
		f, err := strconv.ParseFloat(strings.TrimSpace(line), 64)
		if err != nil {
			return nil, fmt.Errorf("expected a number: %v", err)
		}
		return f, nil
	case "boolean":
		b, err := strconv.ParseBool(strings.TrimSpace(line))
		if err != nil {
			return nil, fmt.Errorf("expected a boolean: %v", err)
		}
		return b, nil
	default:
		return line, nil
	}
}

// argType returns the declared JSON schema type of a tool argument.
func argType(t tool, name string) (string, bool) {
	props, _ := t.InputSchema["properties"].(map[string]any)
	p, ok := props[name]
	if !ok {
		return "", false
	}
	pm, _ := p.(map[string]any)
	st, _ := pm["type"].(string)
	return st, true
}

// pruneLocked drops the oldest finished jobs past maxJobHistory. q.mu is held.
func (q *queueState) pruneLocked() {
	if len(q.byID) <= maxJobHistory {
		return
	}
	ids := make([]uint64, 0, len(q.byID))
	for id := range q.byID {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		if len(q.byID) <= maxJobHistory {
			break
		}
		if q.byID[id].State().Terminal() {
			delete(q.byID, id)
			delete(q.cancelRequested, id)
		}
	}
}

func (q *queueState) submit(a args) (any, error) {
	spec, err := q.submitArgs(a)
	if err != nil {
		return nil, err
	}
	j, err := q.sched.Submit(spec)
	if err != nil {
		return nil, err
	}
	q.mu.Lock()
	q.byID[j.ID()] = j
	q.pruneLocked()
	q.mu.Unlock()
	access := spec.Access.String()
	if spec.Mode == jobs.Foreground {
		access = jobs.Exclusive.String() // the foreground lane is always exclusive
	}
	return map[string]any{
		"job_id":    j.ID(),
		"name":      spec.Name,
		"mode":      spec.Mode.String(),
		"access":    access,
		"resources": spec.Resources,
		"state":     j.State(),
	}, nil
}

func (q *queueState) job(a args) (*jobs.Job, error) {
	raw, ok := a["job_id"]
	if !ok || raw == nil {
		return nil, errors.New("job_id is required")
	}
	n, err := parseInt(raw, "job_id")
	if err != nil {
		return nil, err
	}
	if n < 0 {
		return nil, errors.New("job_id must not be negative")
	}
	q.mu.Lock()
	j := q.byID[uint64(n)]
	q.mu.Unlock()
	if j == nil {
		return nil, fmt.Errorf("job %d not found (it may have been pruned from history)", n)
	}
	return j, nil
}

func (q *queueState) status(a args) (any, error) {
	if !a.has("job_id") {
		return q.sched.Status(), nil
	}
	j, err := q.job(a)
	if err != nil {
		return nil, err
	}
	info := j.Info()
	out := map[string]any{
		"job_id":    info.ID,
		"name":      info.Name,
		"state":     info.State,
		"mode":      info.Mode,
		"access":    info.Access,
		"resources": info.Resources,
	}
	if info.Priority != 0 {
		out["priority"] = info.Priority
	}
	if info.Enqueued != "" {
		out["enqueued"] = info.Enqueued
	}
	if info.Started != "" {
		out["started"] = info.Started
	}
	if info.Finished != "" {
		out["finished"] = info.Finished
	}
	q.mu.Lock()
	requested := q.cancelRequested[j.ID()]
	q.mu.Unlock()
	if requested {
		out["cancel_requested"] = true
	}
	if j.State().Terminal() {
		res, jerr := j.Result()
		out["result"] = res
		if jerr != nil {
			out["error"] = jerr.Error()
		}
	}
	return out, nil
}

func (q *queueState) cancel(a args) (any, error) {
	j, err := q.job(a)
	if err != nil {
		return nil, err
	}
	if j.State().Terminal() {
		return map[string]any{"job_id": j.ID(), "state": j.State(), "cancel_requested": false,
			"message": "job already finished"}, nil
	}
	if err := q.sched.Cancel(j.ID()); err != nil {
		return nil, err
	}
	q.mu.Lock()
	q.cancelRequested[j.ID()] = true
	q.mu.Unlock()
	state := j.State()
	return map[string]any{
		"job_id":           j.ID(),
		"state":            state,
		"cancel_requested": !state.Terminal(),
	}, nil
}

func (q *queueState) shutdown() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return q.sched.Shutdown(ctx)
}

// queueTools exposes the scheduler over MCP.
func queueTools(q *queueState) []tool {
	return []tool{
		{
			Name: "goui_queue_submit",
			Description: "Submit any goui tool call as a scheduled job and return its job_id immediately. " +
				"Background jobs (default) run in parallel up to the scheduler's limit, but never at the same time as an incompatible job: declare resources so jobs that touch the same window/app serialize while disjoint ones overlap. " +
				"mode=foreground puts the job in the exclusive lane: it waits for all running jobs to finish, blocks new starts, and runs alone. " +
				"With batch_argument the job is input-safe: every goui_queue_input line re-runs the tool with that argument, and a batch_end line finishes it. " +
				"Use goui_queue_status to read the result later and goui_queue_cancel to stop it. Do not submit queue tools.",
			InputSchema: schema(map[string]any{
				"tool":      desc(pStr, "Tool name to run, e.g. goui_slack_search."),
				"arguments": desc(map[string]any{"type": "object", "additionalProperties": true}, "Arguments for the tool."),
				"name":      desc(pStr, "Optional job description (defaults to the tool name)."),
				"mode":      desc(pStr, "background (default) or foreground (exclusive lane)."),
				"access":    desc(pStr, "exclusive (default) or shared for read-only jobs."),
				"resources": desc(map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					`Resource locks, e.g. ["window:0x1234", "session:rdp"]. Default: the window handles in the arguments (hwnd/control_hwnd/window), else app:goui. Required when batch_argument targets a window.`),
				"priority":       desc(pInt, "Higher runs first within a lane (FIFO on ties)."),
				"batch_argument": desc(pStr, "Run the tool once per input line (sent with goui_queue_input), passing the line as this argument; makes the job input-safe. Batching over hwnd/control_hwnd/window requires explicit resources."),
				"batch_end":      desc(pStr, `Input line that finishes the batch (default "END").`),
				"stream":         desc(pBool, "Run the tool once and forward goui_queue_input lines to its stdin (only tools that support streaming, e.g. goui_remote_ps)."),
			}, "tool"),
			run: func(a args) (any, error) { return q.submit(a) },
		},
		{
			Name:        "goui_queue_input",
			Description: "Send one more input line to a running input-safe job. Batch jobs (submitted with batch_argument) re-run their tool with the line. eof=true closes the job's input instead (give input or eof, not both). Fails when the job is not running, does not accept input, or its mailbox is full.",
			InputSchema: schema(map[string]any{
				"job_id": desc(pAnyID, "Job id returned by goui_queue_submit."),
				"input":  desc(pStr, "Input line."),
				"eof":    desc(pBool, "Close the job's input instead of sending a line."),
			}, "job_id"),
			run: func(a args) (any, error) {
				j, err := q.job(a)
				if err != nil {
					return nil, err
				}
				if a.boolean("eof") {
					if a.has("input") {
						return nil, errors.New("give input or eof, not both")
					}
					if err := j.CloseInput(); err != nil {
						return nil, err
					}
					return map[string]any{"job_id": j.ID(), "eof": true}, nil
				}
				line, ok := a["input"].(string)
				if !ok {
					return nil, errors.New("input must be a string (or set eof=true)")
				}
				if err := j.SendInput(line); err != nil {
					return nil, err
				}
				return map[string]any{"job_id": j.ID(), "sent": true, "state": j.State()}, nil
			},
		},
		{
			Name: "goui_queue_status",
			Description: "Without job_id: the scheduler state (running jobs, foreground and background queues, parallelism, totals). " +
				"With job_id: that job's state, resources and timestamps plus, once finished, its result or error.",
			InputSchema: schema(map[string]any{"job_id": desc(pAnyID, "Optional job id returned by goui_queue_submit.")}),
			run:         func(a args) (any, error) { return q.status(a) },
		},
		{
			Name:        "goui_queue_cancel",
			Description: "Cancel a queued or running job. Queued jobs are removed immediately; a running job's context is cancelled, but a tool call that is already executing finishes first. Cancelling a finished job is a no-op.",
			InputSchema: schema(map[string]any{"job_id": desc(pAnyID, "Job id returned by goui_queue_submit.")}, "job_id"),
			run:         func(a args) (any, error) { return q.cancel(a) },
		},
	}
}
