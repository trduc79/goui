package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"goui/internal/jobs"
	"goui/internal/jobstore"
)

// queueState owns the MCP server's job scheduler and the jobs submitted to it.
// It lets an agent run long tool calls in the background, keep the foreground
// lane exclusive, and declare which windows/apps each job touches so
// incompatible jobs never run at the same time.
type queueState struct {
	sched *jobs.Scheduler

	mu   sync.Mutex
	byID map[uint64]*jobs.Job

	reg map[string]tool

	// store, when set, keeps the active snapshot and the history on disk for
	// the portal. active is owned by the scheduler's event goroutine.
	store  *jobstore.Store
	active map[uint64]jobstore.Record
}

func newQueueState(reg map[string]tool, maxParallel int) *queueState {
	return newQueueStateWithStore(reg, maxParallel, nil)
}

func newQueueStateWithStore(reg map[string]tool, maxParallel int, store *jobstore.Store) *queueState {
	q := &queueState{
		byID:  map[uint64]*jobs.Job{},
		reg:   reg,
		store: store,
	}
	opts := jobs.Options{MaxParallel: maxParallel}
	if store != nil {
		q.active = map[uint64]jobstore.Record{}
		opts.OnEvent = q.record
	}
	q.sched = jobs.New(opts)
	return q
}

// record persists one scheduler event: the active snapshot always mirrors the
// queued and running ones, and finished jobs go to the history. It runs on the
// scheduler's single event goroutine.
//
// Active is saved BEFORE the history entry is appended: a reader that sees a
// finished job in the history must never still see it as active.
func (q *queueState) record(i jobs.JobInfo) {
	r := recordFromInfo(i)
	r.Instance = q.store.Instance()
	if i.State.Terminal() {
		delete(q.active, i.ID)
	} else {
		q.active[i.ID] = r
	}
	rs := make([]jobstore.Record, 0, len(q.active))
	for _, a := range q.active {
		rs = append(rs, a)
	}
	sort.Slice(rs, func(a, b int) bool { return rs[a].ID < rs[b].ID })
	if err := q.store.SaveActive(rs); err != nil {
		fmt.Fprintf(os.Stderr, "goui: active jobs: %v\n", err)
	}
	if i.State.Terminal() {
		if err := q.store.Append(r); err != nil {
			fmt.Fprintf(os.Stderr, "goui: job history: %v\n", err)
		}
	}
}

func recordFromInfo(i jobs.JobInfo) jobstore.Record {
	return jobstore.Record{
		ID:        i.ID,
		Name:      i.Name,
		Mode:      i.Mode,
		Access:    i.Access,
		Resources: i.Resources,
		Shared:    i.Shared,
		Priority:  i.Priority,
		InputSafe: i.InputSafe,
		State:     i.State,
		Enqueued:  parseRecordTime(i.Enqueued),
		Started:   parseRecordTime(i.Started),
		Finished:  parseRecordTime(i.Finished),
		Error:     i.Error,
	}
}

func parseRecordTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

// submitArgs builds a scheduler spec from the submit tool arguments.
func (q *queueState) submitArgs(a args) (jobs.Spec, error) {
	name := a.str("tool")
	if name == "" {
		return jobs.Spec{}, errors.New("tool is required")
	}
	if strings.HasPrefix(name, "goui_queue_") {
		return jobs.Spec{}, errors.New("queue tools cannot be submitted as jobs")
	}
	t, ok := q.reg[name]
	if !ok {
		return jobs.Spec{}, fmt.Errorf("unknown tool %q", name)
	}
	jobArgs := args{}
	switch raw := a["arguments"].(type) {
	case nil:
	case map[string]any:
		for k, v := range raw {
			jobArgs[k] = v
		}
	default:
		return jobs.Spec{}, errors.New("arguments must be an object")
	}
	// The lane and the locks come from the tool unless the caller names them
	// (placeTool, plan 13.9).
	place := placeTool(name, jobArgs, remoteInputMode())
	mode := place.mode
	switch strings.ToLower(strings.TrimSpace(a.str("mode"))) {
	case "foreground":
		mode = jobs.Foreground
	case "background":
		mode = jobs.Background
	}
	access := jobs.Exclusive
	if strings.EqualFold(a.str("access"), "shared") {
		access = jobs.Shared
	}
	var resources []jobs.Resource
	if raw, ok := a["resources"].([]any); ok {
		for _, v := range raw {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				resources = append(resources, jobs.Resource(strings.TrimSpace(s)))
			}
		}
	}
	var shared []jobs.Resource
	if len(resources) == 0 {
		resources, shared = place.resources, place.shared
	}
	desc := a.str("name")
	if desc == "" {
		desc = name
	}
	return jobs.Spec{
		Name:      desc,
		Mode:      mode,
		Access:    access,
		Resources: resources,
		Shared:    shared,
		Priority:  int(a.num("priority", 0)),
		InputSafe: t.runInput != nil,
		Run: func(_ context.Context, in <-chan jobs.Input) (any, error) {
			if t.runInput != nil {
				return t.runInput(jobArgs, in)
			}
			// Tool calls do not take a context: a cancelled running job stops
			// being marked running only once the current call returns.
			return t.run(jobArgs)
		},
	}, nil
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
	q.mu.Unlock()
	return map[string]any{
		"job_id":     j.ID(),
		"name":       spec.Name,
		"mode":       spec.Mode.String(),
		"access":     spec.Access.String(),
		"resources":  spec.Resources,
		"shared":     spec.Shared,
		"input_safe": spec.InputSafe,
		"state":      j.State(),
	}, nil
}

func (q *queueState) job(a args) (*jobs.Job, error) {
	if !a.has("job_id") {
		return nil, errors.New("job_id is required")
	}
	id := uint64(a.num("job_id", 0))
	q.mu.Lock()
	j := q.byID[id]
	q.mu.Unlock()
	if j == nil {
		return nil, fmt.Errorf("job %d not found", id)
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
	out := map[string]any{"job_id": j.ID(), "name": j.Name(), "state": j.State()}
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
	if err := q.sched.Cancel(j.ID()); err != nil {
		return nil, err
	}
	state := j.State()
	return map[string]any{
		"job_id":           j.ID(),
		"state":            state,
		"cancel_requested": !state.Terminal(),
	}, nil
}

func (q *queueState) input(a args) (any, error) {
	j, err := q.job(a)
	if err != nil {
		return nil, err
	}
	if !a.has("input") {
		return nil, errors.New("input is required")
	}
	if err := j.SendInput(a.str("input")); err != nil {
		return nil, err
	}
	return map[string]any{"job_id": j.ID(), "accepted": true}, nil
}

func (q *queueState) shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = q.sched.Shutdown(ctx)
}

// queueTools exposes the scheduler over MCP.
func queueTools(q *queueState) []tool {
	return []tool{
		{
			Name: "goui_queue_submit",
			Description: "Submit any goui tool call as a scheduled job and return its job_id immediately. " +
				"Without mode and resources, the lane and the locks come from the tool: foreground input, activation, the commands goui_input_modes calls brief, and remote commands that may bring the session forward (GOUI_REMOTE_INPUT foreground or auto) run in the foreground lane, alone; " +
				"the rest run in the background lane, up to 2 at once, never two on the same app (app:slack), window (window:<hwnd>) or remote target (remote:sql; remote commands share session:remote). " +
				"mode=foreground puts the job in the exclusive lane: it waits for all running jobs to finish, blocks new starts, and runs alone. " +
				"Use goui_queue_status to read the result later and goui_queue_cancel to stop it. Do not submit queue tools.",
			InputSchema: schema(map[string]any{
				"tool":      desc(pStr, "Tool name to run, e.g. goui_slack_search."),
				"arguments": desc(map[string]any{"type": "object", "additionalProperties": true}, "Arguments for the tool."),
				"name":      desc(pStr, "Optional job description (defaults to the tool name)."),
				"mode":      desc(pStr, "background or foreground (exclusive lane). Default: from the tool."),
				"access":    desc(pStr, "exclusive (default) or shared for read-only jobs."),
				"resources": desc(map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					`Resource locks, e.g. ["window:0x1234", "app:slack"]. Default: from the tool: window:<hwnd> from arguments, else its app, else app:goui.`),
				"priority": desc(pInt, "Higher runs first within a lane (FIFO on ties)."),
			}, "tool"),
			run: func(a args) (any, error) { return q.submit(a) },
		},
		{
			Name: "goui_queue_status",
			Description: "Without job_id: the scheduler state (running jobs, foreground and background queues, parallelism, totals). " +
				"With job_id: that job's state and, once finished, its result or error.",
			InputSchema: schema(map[string]any{"job_id": desc(pNum, "Optional job id returned by goui_queue_submit.")}),
			run:         func(a args) (any, error) { return q.status(a) },
		},
		{
			Name:        "goui_queue_cancel",
			Description: "Cancel a queued or running job. Queued jobs are removed immediately; a running job's context is cancelled, but a tool call that is already executing finishes first.",
			InputSchema: schema(map[string]any{"job_id": desc(pNum, "Job id returned by goui_queue_submit.")}, "job_id"),
			run:         func(a args) (any, error) { return q.cancel(a) },
		},
		{
			Name: "goui_queue_input",
			Description: "Send extra input to a running job whose tool accepts it (the submit reply's input_safe is true): an answer to a prompt, another work item. " +
				"Success means the input was buffered, not processed; input left when the job ends is discarded.",
			InputSchema: schema(map[string]any{
				"job_id": desc(pNum, "Job id returned by goui_queue_submit."),
				"input":  desc(pStr, "The input line."),
			}, "job_id", "input"),
			run: func(a args) (any, error) { return q.input(a) },
		},
	}
}
