package jobs

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Options configures a Scheduler.
type Options struct {
	// MaxParallel bounds the background lane (foreground jobs always run
	// alone). Values below 1 mean 1.
	MaxParallel int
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

	wg sync.WaitGroup
}

// New starts a scheduler.
func New(opts Options) *Scheduler {
	if opts.MaxParallel < 1 {
		opts.MaxParallel = 1
	}
	return &Scheduler{opts: opts, running: map[uint64]*Job{}}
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
	s.nextID++
	s.seq++
	j.id, j.seq = s.nextID, s.seq
	s.totals.Submitted++
	if spec.Mode == Foreground {
		s.fg = insertSorted(s.fg, j)
	} else {
		s.bg = insertSorted(s.bg, j)
	}
	s.tryScheduleLocked()
	return j, nil
}

// Cancel stops a queued or running job. Queued jobs are removed at once;
// running jobs have their context cancelled.
func (s *Scheduler) Cancel(id uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, j := range s.fg {
		if j.id == id {
			s.fg = append(s.fg[:i], s.fg[i+1:]...)
			s.cancelQueuedLocked(j)
			return nil
		}
	}
	for i, j := range s.bg {
		if j.id == id {
			s.bg = append(s.bg[:i], s.bg[i+1:]...)
			s.cancelQueuedLocked(j)
			return nil
		}
	}
	if j, ok := s.running[id]; ok {
		j.mu.Lock()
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
}

// Status reports the running and queued jobs and lifetime totals.
func (s *Scheduler) Status() Status {
	s.mu.Lock()
	st := Status{
		MaxParallel: s.opts.MaxParallel,
		Running:     []JobInfo{},
		Totals:      s.totals,
	}
	running := make([]*Job, 0, len(s.running))
	for _, j := range s.running {
		running = append(running, j)
	}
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
	wait := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(wait)
	}()
	select {
	case <-wait:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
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
		if len(s.bg) == 0 || len(s.running) >= s.opts.MaxParallel {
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
	j.ctx, j.cancel = context.WithCancel(context.Background())
	ctx := j.ctx
	j.mu.Unlock()
	s.running[j.id] = j
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		res, err := j.spec.Run(ctx, j.in)
		s.finish(j, res, err)
	}()
}

func (s *Scheduler) finish(j *Job, res any, err error) {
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
	if j.cancel != nil {
		j.cancel()
	}
	j.mu.Unlock()

	s.mu.Lock()
	delete(s.running, j.id)
	switch state {
	case Done:
		s.totals.Done++
	case Failed:
		s.totals.Failed++
	case Canceled:
		s.totals.Canceled++
	}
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
