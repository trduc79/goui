package automation

import (
	"context"
	"fmt"
	"sync"
	"time"

	"goui/internal/w32"
)

type fgJob struct {
	id       uint64
	hwnd     uintptr
	desc     string
	enqueued time.Time
	started  time.Time
	fn       func() error
	done     chan error
	restore  bool
}

// QueueItem describes a queued or running foreground action.
type QueueItem struct {
	ID          uint64  `json:"id"`
	Description string  `json:"description"`
	HWND        uintptr `json:"hwnd,omitempty"`
	Enqueued    string  `json:"enqueued"`
	Started     string  `json:"started,omitempty"`
}

// QueueStatus reports the foreground queue state.
type QueueStatus struct {
	Busy      bool        `json:"busy"`
	Active    *QueueItem  `json:"active,omitempty"`
	Queued    []QueueItem `json:"queued"`
	Total     uint64      `json:"total"`
	Completed uint64      `json:"completed"`
	Failed    uint64      `json:"failed"`
}

// ForegroundQueue serializes actions that need the foreground window. Jobs run
// FIFO on a single worker goroutine; each job waits for its target window to
// become foreground before running.
type ForegroundQueue struct {
	mu     sync.Mutex
	queue  []*fgJob
	active *fgJob
	nextID uint64
	total  uint64
	done   uint64
	failed uint64
	pins   *Pins
	wake   chan struct{}
}

func NewForegroundQueue(pins *Pins) *ForegroundQueue {
	q := &ForegroundQueue{pins: pins, wake: make(chan struct{}, 1)}
	go q.loop()
	return q
}

// Submit enqueues a foreground action and waits for it to finish or for ctx
// to be cancelled. hwnd is the window that must be foreground (0 means use
// whatever is current).
func (q *ForegroundQueue) Submit(ctx context.Context, hwnd uintptr, desc string, fn func() error) error {
	return q.submit(ctx, hwnd, desc, fn, true)
}

// SubmitForeground keeps foreground activation intentional and does not restore
// the target afterward. Use this only for the activate/foreground commands.
func (q *ForegroundQueue) SubmitForeground(ctx context.Context, hwnd uintptr, desc string, fn func() error) error {
	return q.submit(ctx, hwnd, desc, fn, false)
}

func (q *ForegroundQueue) submit(ctx context.Context, hwnd uintptr, desc string, fn func() error, restore bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return fmt.Errorf("nil foreground action")
	}
	j := &fgJob{
		hwnd:     hwnd,
		desc:     desc,
		enqueued: time.Now(),
		fn:       fn,
		done:     make(chan error, 1),
		restore:  restore,
	}
	q.mu.Lock()
	q.nextID++
	j.id = q.nextID
	q.total++
	q.queue = append(q.queue, j)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
	select {
	case err := <-j.done:
		return err
	case <-ctx.Done():
		q.mu.Lock()
		removed := false
		for i, x := range q.queue {
			if x == j {
				q.queue = append(q.queue[:i], q.queue[i+1:]...)
				removed = true
				break
			}
		}
		q.mu.Unlock()
		if removed {
			return fmt.Errorf("foreground action %q cancelled while queued: %w", desc, ctx.Err())
		}
		// Already running: give it a brief chance to finish so callers do not
		// observe a half-completed action.
		select {
		case err := <-j.done:
			return err
		case <-time.After(150 * time.Millisecond):
			return fmt.Errorf("foreground action %q did not finish in time: %w", desc, ctx.Err())
		}
	}
}

func (q *ForegroundQueue) loop() {
	for {
		<-q.wake
		for {
			q.mu.Lock()
			if len(q.queue) == 0 {
				q.mu.Unlock()
				break
			}
			j := q.queue[0]
			q.queue = q.queue[1:]
			q.active = j
			j.started = time.Now()
			q.mu.Unlock()

			err := q.run(j)

			q.mu.Lock()
			q.active = nil
			if err != nil {
				q.failed++
			} else {
				q.done++
			}
			q.mu.Unlock()
			j.done <- err

			// Small gap between foreground actions lets the UI settle.
			time.Sleep(25 * time.Millisecond)
		}
	}
}

func (q *ForegroundQueue) run(j *fgJob) error {
	if q.pins != nil {
		if pinned, ok := q.pins.Current(); ok && pinned.HWND != 0 {
			if !samePinApp(j.hwnd, pinned) {
				return fmt.Errorf("window %#x is pinned in the foreground (%q); unpin it before running a foreground action on another window",
					pinned.HWND, pinned.Title)
			}
		}
	}
	if j.hwnd != 0 {
		originalForeground := w32.RootWindow(w32.GetForegroundWindow())
		originalVisible := w32.IsWindowVisible(j.hwnd)
		originalMinimized := w32.IsIconic(j.hwnd)
		originalMaximized := w32.IsZoomed(j.hwnd)
		restore := func() {
			if j.restore {
				if originalMinimized {
					w32.ShowWindow(j.hwnd, w32.SW_SHOWMIN)
				} else if originalVisible {
					if originalMaximized {
						w32.ShowWindow(j.hwnd, w32.SW_MAXIMIZE)
					} else if w32.IsIconic(j.hwnd) {
						w32.ShowWindow(j.hwnd, w32.SW_RESTORE)
					}
				} else {
					w32.ShowWindow(j.hwnd, w32.SW_HIDE)
				}
				if originalForeground != 0 &&
					w32.RootWindow(w32.GetForegroundWindow()) == w32.RootWindow(j.hwnd) &&
					originalForeground != w32.RootWindow(j.hwnd) {
					_ = w32.EnsureForeground(originalForeground, time.Second)
				}
			}
		}
		defer restore()
		if err := w32.EnsureForeground(j.hwnd, 3*time.Second); err != nil {
			return err
		}
		time.Sleep(30 * time.Millisecond)
		// If focus was stolen between activation and the action, try once more.
		if !w32.IsForegroundWindow(j.hwnd) {
			if err := w32.EnsureForeground(j.hwnd, 2*time.Second); err != nil {
				return err
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	return j.fn()
}

func samePinApp(hwnd uintptr, pinned PinInfo) bool {
	if hwnd == 0 {
		return true
	}
	if w32.RootWindow(hwnd) == w32.RootWindow(pinned.HWND) {
		return true
	}
	if w32.IsWindow(pinned.HWND) && w32.WindowPID(hwnd) == w32.WindowPID(pinned.HWND) {
		return true
	}
	return false
}

// Status returns a snapshot of the foreground queue.
func (q *ForegroundQueue) Status() QueueStatus {
	q.mu.Lock()
	defer q.mu.Unlock()
	st := QueueStatus{Busy: q.active != nil, Total: q.total, Completed: q.done, Failed: q.failed}
	if q.active != nil {
		it := queueItem(q.active)
		st.Active = &it
	}
	st.Queued = make([]QueueItem, 0, len(q.queue))
	for _, j := range q.queue {
		st.Queued = append(st.Queued, queueItem(j))
	}
	return st
}

func queueItem(j *fgJob) QueueItem {
	it := QueueItem{
		ID:          j.id,
		Description: j.desc,
		HWND:        j.hwnd,
		Enqueued:    j.enqueued.Format(time.RFC3339Nano),
	}
	if !j.started.IsZero() {
		it.Started = j.started.Format(time.RFC3339Nano)
	}
	return it
}
