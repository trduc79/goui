package jobs

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// Options configures a Scheduler.
type Options struct {
	// MaxParallel bounds the background lane (foreground jobs always run
	// alone). Values below 1 mean 1.
	MaxParallel int
	// OnEvent, when set, receives every job lifecycle change (queued,
	// running, done, failed, canceled) in order, from one goroutine. It may
	// block without delaying scheduling, and must not call back into the
	// scheduler.
	OnEvent func(JobInfo)
}

// Scheduler runs jobs on two lanes: an exclusive foreground lane and a
// parallel background lane.
type Scheduler struct {
	mu   sync.Mutex
	opts Options

	nextID uint64
	seq    uint64
	fg     []*Job
	bg     []*Job

	running map[uint64]*Job
	totals  Totals
	closed  bool
	allDone chan struct{}

	// events queue job lifecycle changes for OnEvent; the wake channel is a
	// hint and evClosed ends the consumer once the queue is empty.
	evQueue  []JobInfo
	evWake   chan struct{}
	evClosed bool
	evDone   chan struct{}

	wg sync.WaitGroup
}

// New starts a scheduler.
func New(opts Options) *Scheduler {
	if opts.MaxParallel < 1 {
		opts.MaxParallel = 1
	}
	s := &Scheduler{opts: opts, running: map[uint64]*Job{}}
	if opts.OnEvent != nil {
		s.evWake = make(chan struct{}, 1)
		s.evDone = make(chan struct{})
		go s.eventLoop(opts.OnEvent)
	}
	return s
}

// eventLoop delivers queued lifecycle events in order. The queue lives under
// s.mu and is unbounded, so a slow listener delays delivery but never loses an
// event (a dropped terminal event would leave a job in the active snapshot
// forever).
func (s *Scheduler) eventLoop(fn func(JobInfo)) {
	defer close(s.evDone)
	for {
		s.mu.Lock()
		if len(s.evQueue) == 0 {
			if s.evClosed {
				s.mu.Unlock()
				return
			}
			s.mu.Unlock()
			<-s.evWake // a wake is pending or will be sent on the next event
			continue
		}
		e := s.evQueue[0]
		s.evQueue[0] = JobInfo{}
		s.evQueue = s.evQueue[1:]
		s.mu.Unlock()
		fn(e)
	}
}

// notifyLocked queues j's current state for OnEvent without blocking
// scheduling. s.mu must be held, and j.mu must not be.
func (s *Scheduler) notifyLocked(j *Job) {
	if s.evWake == nil || s.evClosed {
		return
	}
	s.evQueue = append(s.evQueue, j.info())
	select {
	case s.evWake <- struct{}{}:
	default: // a wake is already pending
	}
}

// ErrClosed is returned when submitting to a shut-down scheduler.
var ErrClosed = errors.New("jobs: scheduler is shut down")

// Submit enqueues a job and returns it. It does not wait for the job to run;
// use Job.Wait for that.
func (s *Scheduler) Submit(spec Spec) (*Job, error) {
	if spec.Run == nil {
		return nil, errors.New("jobs: spec.Run is required")
	}
	buf := spec.InputBuffer
	if buf <= 0 {
		buf = defaultInputBuffer
	}
	j := &Job{
		spec:     spec,
		state:    Queued,
		enqueued: time.Now(),
		in:       make(chan Input, buf),
		done:     make(chan struct{}),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	if s.running == nil {
		s.running = map[uint64]*Job{}
	}
	s.nextID++
	j.id = s.nextID
	s.totals.Submitted++
	if spec.Mode == Foreground {
		s.fg = insertSorted(s.fg, j)
	} else {
		s.bg = insertSorted(s.bg, j)
	}
	s.notifyLocked(j) // queued
	s.tryScheduleLocked()
	return j, nil
}

// Cancel stops a queued or running job. Queued jobs are removed at once;
// running jobs have their context cancelled and are marked cancelled when they
// return. It is an error to cancel a job that already finished.
func (s *Scheduler) Cancel(id uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, j := range s.fg {
		if j.id == id {
			s.fg = append(s.fg[:i], s.fg[i+1:]...)
			s.cancelQueuedLocked(j)
			s.tryScheduleLocked() // a cancelled foreground job unblocks the lane
			return nil
		}
	}
	for i, j := range s.bg {
		if j.id == id {
			s.bg = append(s.bg[:i], s.bg[i+1:]...)
			s.cancelQueuedLocked(j)
			s.tryScheduleLocked()
			return nil
		}
	}
	if j, ok := s.running[id]; ok {
		j.mu.Lock()
		if j.state.Terminal() {
			state := j.state
			j.mu.Unlock()
			return fmt.Errorf("jobs: job %d already %s", id, state)
		}
		j.canceled = true
		j.closeInputLocked()
		cancel := j.cancel
		j.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return nil
	}
	return fmt.Errorf("jobs: job %d not found", id)
}

func (s *Scheduler) cancelQueuedLocked(j *Job) {
	j.mu.Lock()
	j.state = Canceled
	j.err = context.Canceled
	j.finished = time.Now()
	j.closeInputLocked()
	close(j.done)
	j.mu.Unlock()
	s.totals.Canceled++
	s.notifyLocked(j)
}

// Status reports the running and queued jobs and lifetime totals.
func (s *Scheduler) Status() Status {
	s.mu.Lock()
	st := Status{
		MaxParallel:      s.maxParallel(),
		Running:          []JobInfo{},
		ForegroundQueued: []JobInfo{},
		BackgroundQueued: []JobInfo{},
		Totals:           s.totals,
	}
	running := make([]*Job, 0, len(s.running))
	for _, j := range s.running {
		running = append(running, j)
	}
	sort.Slice(running, func(i, j int) bool { return running[i].id < running[j].id })
	fg := append([]*Job(nil), s.fg...)
	bg := append([]*Job(nil), s.bg...)
	s.mu.Unlock()

	for _, j := range running {
		st.Running = append(st.Running, j.info())
	}
	for _, j := range fg {
		st.ForegroundQueued = append(st.ForegroundQueued, j.info())
	}
	for _, j := range bg {
		st.BackgroundQueued = append(st.BackgroundQueued, j.info())
	}
	return st
}

// Shutdown cancels every queued and running job and waits for them to stop or
// for ctx to be done.
func (s *Scheduler) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	s.closed = true
	queued := append(append([]*Job(nil), s.fg...), s.bg...)
	s.fg, s.bg = nil, nil
	running := make([]*Job, 0, len(s.running))
	for _, j := range s.running {
		running = append(running, j)
	}
	for _, j := range queued {
		s.cancelQueuedLocked(j)
	}
	wait := s.waitDoneLocked()
	s.mu.Unlock()
	for _, j := range running {
		j.mu.Lock()
		j.canceled = true
		j.closeInputLocked()
		cancel := j.cancel
		j.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
	select {
	case <-wait:
		s.closeEvents(ctx)
		return ctx.Err()
	case <-ctx.Done():
		// Jobs may still report: close the queue once they all finish so the
		// event goroutine does not leak.
		go func() {
			<-wait
			s.closeEvents(context.Background())
		}()
		return ctx.Err()
	}
}

// closeEvents marks the event queue closed and waits for OnEvent to drain it,
// or for ctx to be done.
func (s *Scheduler) closeEvents(ctx context.Context) {
	s.mu.Lock()
	if s.evWake == nil || s.evClosed {
		s.mu.Unlock()
		return
	}
	s.evClosed = true
	select {
	case s.evWake <- struct{}{}: // wake a consumer waiting on an empty queue
	default:
	}
	done := s.evDone
	s.mu.Unlock()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// waitDoneLocked returns a channel closed when every started job has
// finished, creating the waiter goroutine once. s.mu must be held.
func (s *Scheduler) waitDoneLocked() <-chan struct{} {
	if s.allDone == nil {
		s.allDone = make(chan struct{})
		ch := s.allDone
		go func() {
			s.wg.Wait()
			close(ch)
		}()
	}
	return s.allDone
}

// maxParallel returns the effective background parallelism.
func (s *Scheduler) maxParallel() int {
	if s.opts.MaxParallel < 1 {
		return 1
	}
	return s.opts.MaxParallel
}

// tryScheduleLocked starts as many jobs as the rules allow. The caller holds
// s.mu.
func (s *Scheduler) tryScheduleLocked() {
	if s.closed {
		return
	}
	for {
		if len(s.fg) > 0 {
			if len(s.running) > 0 {
				return // drain before the foreground job
			}
			j := s.fg[0]
			s.fg = s.fg[1:]
			s.startLocked(j)
			return // foreground runs alone
		}
		if s.foregroundRunningLocked() {
			return
		}
		if len(s.bg) == 0 || len(s.running) >= s.maxParallel() {
			return
		}
		idx := -1
		for i, j := range s.bg {
			if s.compatibleLocked(j) {
				idx = i
				break
			}
		}
		if idx < 0 {
			return
		}
		j := s.bg[idx]
		s.bg = append(s.bg[:idx], s.bg[idx+1:]...)
		s.startLocked(j)
	}
}

func (s *Scheduler) foregroundRunningLocked() bool {
	for _, j := range s.running {
		if j.spec.Mode == Foreground {
			return true
		}
	}
	return false
}

// compatibleLocked reports whether j may run alongside every running job.
func (s *Scheduler) compatibleLocked(j *Job) bool {
	access := effectiveAccess(j)
	for _, r := range j.spec.Resources {
		for _, rj := range s.running {
			if !sharesResource(rj.spec.Resources, r) {
				continue
			}
			if access == Exclusive || effectiveAccess(rj) == Exclusive {
				return false
			}
		}
	}
	return true
}

func sharesResource(resources []Resource, r Resource) bool {
	for _, x := range resources {
		if x == r {
			return true
		}
	}
	return false
}

func (s *Scheduler) startLocked(j *Job) {
	j.mu.Lock()
	j.state = Running
	j.started = time.Now()
	parent := j.spec.Context
	if parent == nil {
		parent = context.Background()
	}
	j.ctx, j.cancel = context.WithCancel(parent)
	ctx := j.ctx
	j.mu.Unlock()
	s.running[j.id] = j
	s.notifyLocked(j) // running
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		var (
			res any
			err error
		)
		func() {
			defer func() {
				if r := recover(); r != nil {
					err = fmt.Errorf("job %d panicked: %v", j.id, r)
				}
			}()
			res, err = j.spec.Run(ctx, j.in)
		}()
		s.finish(j, res, err)
	}()
}

func (s *Scheduler) finish(j *Job, res any, err error) {
	// Lock order Scheduler.mu -> Job.mu: it serializes the final state with
	// Cancel, so a job cannot be reported both cancelled and finished.
	s.mu.Lock()
	delete(s.running, j.id)
	j.mu.Lock()
	state := Done
	switch {
	case j.canceled:
		state = Canceled
		if err == nil {
			err = context.Canceled
		}
	case err != nil:
		state = Failed
	}
	j.state = state
	j.result = res
	j.err = err
	j.finished = time.Now()
	j.closeInputLocked()
	close(j.done)
	cancel := j.cancel
	j.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	switch state {
	case Done:
		s.totals.Done++
	case Failed:
		s.totals.Failed++
	case Canceled:
		s.totals.Canceled++
	}
	s.notifyLocked(j) // done, failed or canceled
	s.tryScheduleLocked()
	s.mu.Unlock()
}

// insertSorted queues j by priority (higher first), FIFO on ties.
func insertSorted(list []*Job, j *Job) []*Job {
	idx := len(list)
	for i, x := range list {
		if j.spec.Priority > x.spec.Priority {
			idx = i
			break
		}
	}
	list = append(list, nil)
	copy(list[idx+1:], list[idx:])
	list[idx] = j
	return list
}
