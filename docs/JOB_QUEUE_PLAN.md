# Job Queue & Dispatcher Plan

Status: implemented (milestones 1-5 below are done). Code: `internal/jobs`
(scheduler), `internal/jobstore` (durable active/history view for the portal),
`internal/mcp/queue.go` (MCP tools), `internal/mcp/lanes.go` (default lane and
locks per tool). MCP tools shipped as `goui_queue_submit`, `goui_queue_status`,
`goui_queue_input`, `goui_queue_cancel` (the `goui_job_*` names in the
"MCP surface" section are superseded). Not implemented: the `goui queue` CLI
only shows the foreground queue and pin state, it does not submit jobs. Batch
jobs (`batch_argument`) were replaced by input-taking tools (`runInput`, today
`goui_remote_ps` with `stream`), which are submitted input-safe. Persistence
across restarts is still a non-goal, but `internal/jobstore` writes a
read-only view of queued, running and finished jobs for the portal.

Original scope: a general scheduler for goui that can run many jobs
against local apps or a remote machine, with a foreground (exclusive) lane, a
parallel background lane, safe extra input for long-running jobs, and
per-resource locking so jobs that can run together do, and jobs that cannot
run them in order.

## Goals

- Accept multiple jobs while one is running; never drop a submission.
- One **foreground lane**: a job that needs the user's screen/input runs
  alone. Before it starts, all running jobs finish (drain), nothing new starts,
  it runs, and only then does the next lane resume.
- One **background lane**: jobs that do not need the foreground run in
  parallel, bounded by a configurable parallelism, and only when their
  resources do not conflict.
- **Long jobs accept more input while they run** when the job declares itself
  input-safe (answers to prompts, extra commands, file targets).
- Deterministic ordering, cancellation, status, and results.
- Works for local app automation (Slack/Teams/OneNote/Storage Explorer/Windows
  App/Edge) and for remote jobs submitted over `rdpbridge`.

Non-goals (this milestone): persistence across restarts, multi-user fairness,
distributed scheduling across machines.

## Current state

- `automation.ForegroundQueue`: single FIFO worker for foreground actions;
  each job activates its window, runs, restores the user's window and
  foreground. No background lane, no parallelism, no resources, no input.
- MCP `tools/call`: each call already runs in its own goroutine, so concurrent
  calls are possible today - but nothing stops two calls from mutating the same
  window at the same time.
- `rdpbridge.HostSession.Call`: correlates commands by id and can have several
  in flight, but `HelperServe` executes them one at a time, so one remote
  session is a serial resource.
- `appwin`: shared main-window discovery/restore for app adapters.

## Job model

```go
type Spec struct {
    Name      string      // human description, e.g. "slack: search invoices"
    Mode      Mode        // Background | Foreground
    Access    Access      // Shared (read) | Exclusive (mutate)
    Resources []Resource  // what the job touches
    Priority  int         // higher first within a lane
    InputSafe bool        // may accept extra input while running
    Run       func(ctx context.Context, in <-chan Input) (any, error)
}
```

- **Mode** decides the lane. Foreground jobs are exclusive by definition.
- **Access** decides compatibility inside the background lane: readers share a
  resource, writers need it alone.
- **Resources** are named locks, not hwnds only: `app:slack`,
  `window:0x1234`, `session:rdp-1`, `tab:edgeai/3`, `file:C:\x`.
- A job's `Run` receives a context (cancellation) and an input channel. It may
  read input at any point, e.g. between remote commands.

## Scheduler rules

1. **Foreground first.** Whenever the foreground lane is non-empty it is the
   only thing that can start.
2. **Drain.** A foreground job starts only when the running set is empty. It
   then holds the machine alone until it finishes.
3. **Block starts, not submissions.** While a foreground job is pending or
   running, new submissions are accepted into their lanes but nothing new
   starts.
4. **Background parallelism.** Background jobs start while
   `running < MaxParallel` and their resource set is compatible with every
   running job.
5. **Compatibility.** For each resource: a new Shared job needs no running
   Exclusive holder; a new Exclusive job needs no running holder at all (and
   none shared). Jobs with disjoint resources never conflict.
6. **Ordering.** Each lane is FIFO ordered by (Priority desc, submission seq).
   The background scan skips the head only when its resources conflict, so a
   blocked job cannot starve compatible jobs behind it; it is retried on every
   completion.
7. **Cancellation.** Queued jobs are removed immediately. Running jobs get
   their context cancelled and are marked cancelled when they return.
8. **Determinism.** All scheduling decisions happen under one mutex in
   `trySchedule`, called on submit/completion/cancel; tests drive it with
   explicit start/finish channels.

## Input for long jobs

- Every job owns a bounded input channel (`Input` structs with a sequence
  number).
- `SendInput` is accepted only while the job is Running and `InputSafe`; it
  returns an error otherwise (wrong state or full mailbox) so callers never
  block the scheduler.
- Input is closed when the job finishes. A job that ignores its channel simply
  never reads it.
- Foreground jobs accept input while running when they declared `InputSafe`
  too (mode does not bypass the input-safe check); background jobs accept it
  whenever they declared `InputSafe`.
- Input accepted into the mailbox may still be unread when the job finishes;
  it is discarded then. Success means buffered, not processed.

## Resources by app

| App | Resource | Access today | Notes |
| --- | --- | --- | --- |
| Slack | `app:slack` or `window:<hwnd>` | UIA snapshot + patterns | 2+ top-level Chrome_WidgetWin windows exist; detached/popout windows get their own hwnd resource |
| Teams | `window:<hwnd>` | UIA snapshot + patterns | main + personal + popout chats are separate TeamsWebView windows |
| OneNote | `window:<hwnd>` | UIA snapshot + protocol launch | single main frame |
| Storage Explorer | `window:<hwnd>` | UIA + posted input | one window; tree/blob panels share it |
| Windows App | `window:<hwnd>` + `session:<id>` | UIA + posted input | session window is a second resource (msrdc) |
| Edge AI tabs | `window:<hwnd>` / `tab:<name>` | UIA sees only the ACTIVE tab's content | multi-tab parallel needs separate windows/instances |
| Remote helper | `session:<sid>` | one command at a time in HelperServe | add a helper-side dispatcher before parallel remote execs |

Read jobs (`status`, `blobs`, `nodes`, `properties`) are Shared; navigation and
input (`select`, `connect`, `break-lease`, `type`) are Exclusive on the window.

## Slack / Teams detached windows

- Both apps can open a conversation in its own top-level window (Slack
  pop-outs, Teams "Pop out chat"). Each window is a separate hwnd and therefore
  a separate resource: two jobs can read two conversations in parallel.
- Adapters already take `hwnd`; what is missing is discovery: list all
  matching top-level windows (not just the best one) with their titles, and
  let the caller choose. `appwin` gains `List(Match) []Window`.
- Mutating a detached window is Exclusive for that window only; the main
  window is untouched, so the user keeps working.
- Caveat: a detached window can share the process with the main window, so
  UIA clients must not assume process-level isolation; the lock is per hwnd.

## Edge AI multi-tab

- In one Edge window only the active tab's content is exposed to UIA; inactive
  tabs are just tab items. So "parallel tabs" in one window is not real
  parallelism - it is serialized tab switching.
- Options, in order of preference:
  1. One Edge window per task (`--new-window`), each with its own hwnd
     resource; truly parallel and visible to the user.
  2. A background Edge instance/profile; same idea, hidden.
  3. Serialize on one window (`window:edge`) and switch tabs between steps -
     simplest, no parallelism.
- The dispatcher does not care which; it just sees different resources.

## Remote machine jobs (rdpbridge)

- A helper session (`HostSession`) is a serial resource: `HelperServe`
  processes execs one at a time. One session = one `session:<sid>` lock.
- Parallel remote jobs need either several helper sessions (several RDP
  windows/helpers) or a helper-side dispatcher; start with the lock.
- Jobs that must act on the remote foreground (typing into a dialog, answering
  a prompt) are Foreground-mode jobs on the `session` resource: drain, run
  alone, release.
- Long remote jobs are the main use case for extra input: submit a job, keep
  the session open, feed `Input` lines (e.g. more files to process) while it
  runs, read results from the job record.
- The host must never answer a verification prompt itself; input-safe jobs may
  *surface* a prompt as output and wait for the user's input.

## API sketch (`internal/jobs`)

```go
type Scheduler struct{ /* mu, lanes, running, opts */ }
func New(opts Options) *Scheduler                 // Options{MaxParallel int}
func (s *Scheduler) Submit(spec Spec) (*Job, error)
func (s *Scheduler) Cancel(id uint64) error
func (s *Scheduler) Status() Status               // counts + running + queued
func (s *Scheduler) Shutdown(ctx context.Context) error // cancel all, wait

func (j *Job) ID() uint64
func (j *Job) State() State                       // queued|running|done|failed|canceled
func (j *Job) Wait(ctx context.Context) (any, error)
func (j *Job) SendInput(s string) error
func (j *Job) Result() (any, error)
```

## MCP surface (done; names superseded)

Superseded: the tools shipped as `goui_queue_submit`, `goui_queue_status`,
`goui_queue_input`, `goui_queue_cancel`. Extra `goui_queue_submit` parameters:
`name`, `access`, `priority`; `tool`/`arguments` name the call to run.

- `goui_job_submit` (now `goui_queue_submit`) {tool, arguments, name?, mode?, access?, resources?, priority?} -> job_id
- `goui_job_status` (now `goui_queue_status`) {job_id?} -> state, queue positions, result
- `goui_job_input` (now `goui_queue_input`) {job_id, input} -> accepted/refused
- `goui_job_cancel` (now `goui_queue_cancel`) {job_id}
- Existing tools keep working; they can internally go through the scheduler
  with implicit resources (`window:<resolved hwnd>`).

## Testing

- Unit (deterministic, no sleeping): fake jobs that block on channels.
  - foreground drains running background jobs and blocks new starts
  - foreground runs alone, then the background lane resumes
  - background parallelism bound
  - shared readers run together; a writer waits and blocks new readers
  - disjoint resources run in parallel
  - priority ordering within a lane
  - queued and running cancellation
  - input accepted while running/input-safe, refused otherwise, closed at end
  - status counts and positions
- Integration (guarded): two read jobs on two Slack/Teams windows in parallel;
  one foreground job against the Windows App session.
- Live tests stay opt-in (`GOUI*_LIVE=1`) as with the other adapters.

## Milestones

1. `internal/jobs` scheduler + tests (done).
2. `appwin.List` for detached windows (done); adapters accept explicit hwnd
   everywhere.
3. MCP job tools backed by one scheduler in the server process (done:
   submit/status/cancel/input as `goui_queue_*`; the batch-job mechanism (`batch_argument`) was later replaced by tools with `runInput`, e.g. `goui_remote_ps` stream; default lanes and locks come from `internal/mcp/lanes.go`: background limit 2, foreground for input/activation/brief commands; job history in `internal/jobstore`).
4. Slack/Teams popout discovery (done: `teams windows` / `slack windows` list
   every top-level window so jobs can target each hwnd separately); Edge
   multi-window helper (done for discovery: `goui edge windows` /
   `goui_edge_windows` list every Edge browser window via `appwin.List` so
   parallel tasks can target separate hwnds; per-window targeting inside the
   external edgeai plugin is not ours to change).
5. rdpbridge: helper-side dispatcher (done: `Executor.SetMaxParallel` +
   ordered worker queue); host-side per-session scheduling is the MCP queue
   with `session:<sid>` resources and the foreground lane (done); input
   streaming (done end-to-end: `OpInput`, `Executor.RegisterStream`,
   `HostSession.CallWithInputStream`/`SendInput`, hub input routing,
   `goui remote` stdin forwarding, MCP `stream` jobs, and `ExecPSStream` registered
   as a stream op backed by `shellx.PSStream`, whose stdin a script reads with
   `[Console]::In.ReadLine()`).
