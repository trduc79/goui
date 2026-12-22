// Package jobs schedules automation jobs across two lanes.
//
// The foreground lane is exclusive: a foreground job waits for every running
// job to finish, blocks new starts while it is pending or running, and runs
// alone. The background lane runs jobs in parallel, bounded by MaxParallel and
// by per-resource compatibility (shared readers may overlap; an exclusive
// holder runs alone on its resources).
//
// Long-running jobs may declare themselves input-safe and receive extra input
// while they run (answers to prompts, additional work items, ...).
package jobs

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Mode selects the lane.
type Mode int

const (
	// Background jobs run in the parallel lane.
	Background Mode = iota
	// Foreground jobs run alone: all running jobs drain first and nothing
	// else starts until the job finishes.
	Foreground
)

func (m Mode) String() string {
	if m == Foreground {
		return "foreground"
	}
	return "background"
}

// Access declares how a job uses its resources inside the background lane.
type Access int

const (
	// Shared jobs may run together with other shared jobs on the same
	// resource (reads).
	Shared Access = iota
	// Exclusive jobs need their resources alone (mutations).
	Exclusive
)

func (a Access) String() string {
	if a == Exclusive {
		return "exclusive"
	}
	return "shared"
}

// Resource names a lockable thing: "app:slack", "window:0x1234",
// "session:rdp-1", "tab:edgeai/3", ...
type Resource string

// Input is one extra input item delivered to a running job.
type Input struct {
	Seq  uint64 `json:"seq"`
	Data string `json:"data"`
}

// Spec describes a job to run.
type Spec struct {
	Name      string     // human description
	Mode      Mode       // lane
	Access    Access     // resource access inside the background lane
	Resources []Resource // locks the job touches, with Access
	// Shared are locks the job always holds shared, whatever Access says: a
	// remote command shares its session with other remote commands but holds
	// its remote target exclusively. A resource in both lists is exclusive.
	Shared    []Resource
	Priority  int  // higher runs first within a lane (FIFO on ties)
	InputSafe bool // may receive extra input while running
	// InputBuffer is the input mailbox capacity (default 16).
	InputBuffer int
	// Context, when set, is the job's parent context: cancelling it cancels
	// the job. Defaults to context.Background().
	Context context.Context
	// Run executes the job. It receives a cancellable context and the input
	// channel, which is closed when the job finishes or is cancelled.
	Run func(ctx context.Context, in <-chan Input) (any, error)
}

// State is a job lifecycle state.
type State string

const (
	Queued   State = "queued"
	Running  State = "running"
	Done     State = "done"
	Failed   State = "failed"
	Canceled State = "canceled"
)

func (s State) Terminal() bool {
	return s == Done || s == Failed || s == Canceled
}

func (s State) String() string { return string(s) }

const defaultInputBuffer = 16

// Job is one submitted job.
type Job struct {
	id   uint64
	spec Spec

	mu       sync.Mutex
	state    State
	result   any
	err      error
	canceled bool
	enqueued time.Time
	started  time.Time
	finished time.Time

	in    chan Input
	inSeq uint64

	inClosed bool
	ctx      context.Context
	cancel   context.CancelFunc
	done     chan struct{}
}

// ID returns the job id.
func (j *Job) ID() uint64 { return j.id }

// Name returns the job description.
func (j *Job) Name() string { return j.spec.Name }

// State returns the current lifecycle state.
func (j *Job) State() State {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.state
}

// Result returns the stored result and error (zero values until terminal).
func (j *Job) Result() (any, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.result, j.err
}

// Info returns a serializable view of the job.
func (j *Job) Info() JobInfo { return j.info() }

// Wait blocks until the job is terminal or ctx is done. A finished job's
// result wins over an already-cancelled context.
func (j *Job) Wait(ctx context.Context) (any, error) {
	select {
	case <-j.done:
		return j.Result()
	default:
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-j.done:
		return j.Result()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// closeInputLocked closes the input mailbox exactly once. j.mu must be held.
func (j *Job) closeInputLocked() {
	if !j.inClosed {
		close(j.in)
		j.inClosed = true
	}
}

// SendInput delivers extra input to a running, input-safe job. It never
// blocks: it fails when the job is not running, does not accept input, or its
// mailbox is full. Success means the item was buffered, not that the job read
// it: input still queued when the job finishes is discarded.
func (j *Job) SendInput(data string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.state != Running || j.inClosed {
		return fmt.Errorf("job %d is %s, not running", j.id, j.state)
	}
	if !j.spec.InputSafe {
		return fmt.Errorf("job %d does not accept input", j.id)
	}
	j.inSeq++
	select {
	case j.in <- Input{Seq: j.inSeq, Data: data}:
		return nil
	default:
		return fmt.Errorf("job %d input mailbox is full", j.id)
	}
}

// CloseInput closes the job's input mailbox, signaling EOF to a running job
// that consumes it. Later SendInput calls fail.
func (j *Job) CloseInput() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.state != Running {
		return fmt.Errorf("job %d is %s, not running", j.id, j.state)
	}
	if !j.spec.InputSafe {
		return fmt.Errorf("job %d does not accept input", j.id)
	}
	if j.inClosed {
		return fmt.Errorf("job %d input is already closed", j.id)
	}
	j.closeInputLocked()
	return nil
}

// JobInfo is a serializable view of a job for status reports.
type JobInfo struct {
	ID        uint64   `json:"id"`
	Name      string   `json:"name"`
	Mode      string   `json:"mode"`
	Access    string   `json:"access"`
	Resources []string `json:"resources,omitempty"`
	Shared    []string `json:"shared,omitempty"` // held shared whatever Access says
	Priority  int      `json:"priority,omitempty"`
	InputSafe bool     `json:"input_safe,omitempty"`
	State     State    `json:"state"`
	Enqueued  string   `json:"enqueued,omitempty"`
	Started   string   `json:"started,omitempty"`
	Finished  string   `json:"finished,omitempty"`
	Error     string   `json:"error,omitempty"`
}

func (j *Job) info() JobInfo {
	j.mu.Lock()
	defer j.mu.Unlock()
	info := JobInfo{
		ID:        j.id,
		Name:      j.spec.Name,
		Mode:      j.spec.Mode.String(),
		Access:    effectiveAccess(j).String(),
		Priority:  j.spec.Priority,
		InputSafe: j.spec.InputSafe,
		State:     j.state,
	}
	for _, r := range j.spec.Shared {
		info.Shared = append(info.Shared, string(r))
	}
	for _, r := range j.spec.Resources {
		info.Resources = append(info.Resources, string(r))
	}
	if !j.enqueued.IsZero() {
		info.Enqueued = j.enqueued.Format(time.RFC3339Nano)
	}
	if !j.started.IsZero() {
		info.Started = j.started.Format(time.RFC3339Nano)
	}
	if !j.finished.IsZero() {
		info.Finished = j.finished.Format(time.RFC3339Nano)
	}
	if j.err != nil {
		info.Error = j.err.Error()
	}
	return info
}

func effectiveAccess(j *Job) Access {
	if j.spec.Mode == Foreground {
		return Exclusive
	}
	return j.spec.Access
}

// holds reports whether j holds r and how: through Resources with the job's
// access, or through Shared. A resource in both lists is held exclusively if
// the job's access is exclusive.
func holds(j *Job, r Resource) (bool, Access) {
	held, access := false, Shared
	for _, x := range j.spec.Shared {
		if x == r {
			held = true
			break
		}
	}
	for _, x := range j.spec.Resources {
		if x == r {
			held = true
			if a := effectiveAccess(j); a == Exclusive {
				access = Exclusive
			}
			break
		}
	}
	return held, access
}

// allResources is every resource j holds, in either list.
func allResources(j *Job) []Resource {
	if len(j.spec.Shared) == 0 {
		return j.spec.Resources
	}
	return append(append([]Resource(nil), j.spec.Resources...), j.spec.Shared...)
}

// Totals are lifetime counters.
type Totals struct {
	Submitted uint64 `json:"submitted"`
	Done      uint64 `json:"done"`
	Failed    uint64 `json:"failed"`
	Canceled  uint64 `json:"canceled"`
}

// Status is a point-in-time view of the scheduler.
type Status struct {
	MaxParallel      int       `json:"max_parallel"`
	Running          []JobInfo `json:"running"`
	ForegroundQueued []JobInfo `json:"foreground_queued"`
	BackgroundQueued []JobInfo `json:"background_queued"`
	Totals           Totals    `json:"totals"`
}
