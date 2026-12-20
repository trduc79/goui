package disktalk

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"sync"
	"time"
)

// ErrStalled says a drive operation hit its deadline and was cancelled (or its
// worker was abandoned). The caller retries later, with a new attempt number.
var ErrStalled = errors.New("disktalk: the drive did not answer in time")

// ErrDriveDown says the drive was given up for this helper run (too many stuck workers).
var ErrDriveDown = errors.New("disktalk: drive stuck; restart the helper after the RDP connection is healthy")

// DriveConfig sets the deadlines of the drive worker.
type DriveConfig struct {
	OpTimeout time.Duration // create, stat, mkdir, close, small reads (default 90 s)
	Grace     time.Duration // after a cancel, how long to wait for the call to return (10 s)
	IOBlock   int           // bytes per WriteFile call (1 MB)
	MaxStuck  int           // abandoned workers before the drive is switched off (2)
	Streams   int           // chunk writes at once, one worker each (1; at most 8)
	SlowRate  float64       // bytes/s under which the state is slow (32 KB/s)
	// ProbeStalled and ProbeDown are the waits between probes in those states
	// (defaults 30 s, 60 s, 2 min and 60 s, 2 min, 5 min).
	ProbeStalled []time.Duration
	ProbeDown    []time.Duration
}

func (c *DriveConfig) fill() {
	if c.OpTimeout <= 0 {
		c.OpTimeout = 90 * time.Second
	}
	if c.Grace <= 0 {
		c.Grace = 10 * time.Second
	}
	if c.IOBlock <= 0 {
		c.IOBlock = 1 << 20
	}
	if c.MaxStuck <= 0 {
		c.MaxStuck = 2
	}
	if c.Streams <= 0 {
		c.Streams = 1
	}
	if c.Streams > 8 {
		c.Streams = 8
	}
	if c.SlowRate <= 0 {
		c.SlowRate = 32 << 10
	}
}

// Drive is the one gate to the shared folder (rule R5). A call to a network
// redirector can block in the kernel for minutes with no Go-level way out, so every
// operation runs on a worker goroutine that is locked to its OS thread. A watchdog
// per operation cancels the thread's synchronous I/O at the deadline; a worker that
// does not come back is abandoned and a new one is started.
type Drive struct {
	cfg    DriveConfig
	fs     FS
	Health *Health
	// cancel frees a thread blocked in a synchronous call (CancelSynchronousIo on
	// Windows). Tests replace it.
	cancel func(h threadHandle)

	// Gate, when set, is called before every block of a write and may wait (the
	// helper uses it to give way to a screen request, -disk-yield).
	Gate func()

	mu     sync.Mutex
	ctrl   *worker   // small operations: ack reads, probes, stat
	data   []*worker // chunk writes, one per stream
	closed bool
}

// slotCtrl is the control worker; slots 0.. are the data streams.
const slotCtrl = -1

// NewDrive wraps fs.
func NewDrive(fs FS, cfg DriveConfig) *Drive {
	cfg.fill()
	h := newHealth(cfg.SlowRate)
	h.stalledSteps, h.downSteps = cfg.ProbeStalled, cfg.ProbeDown
	return &Drive{cfg: cfg, fs: fs, Health: h, cancel: cancelSyncIO, data: make([]*worker, cfg.Streams)}
}

type task struct {
	fn  func() error
	res chan error
}

type worker struct {
	tasks     chan task
	handle    threadHandle
	ready     chan struct{}
	abandoned bool // set under Drive.mu
}

func (d *Drive) newWorker() *worker {
	w := &worker{tasks: make(chan task), ready: make(chan struct{})}
	go func() {
		runtime.LockOSThread() // never unlocked: the thread ends with the goroutine
		w.handle = currentThread()
		close(w.ready)
		for t := range w.tasks {
			t.res <- t.fn()
		}
	}()
	<-w.ready
	return w
}

// workerFor returns the control worker (slotCtrl) or a data stream's worker,
// starting one if needed.
func (d *Drive) workerFor(slot int) (*worker, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.Health.forcedDownNow() {
		return nil, ErrDriveDown
	}
	p := &d.ctrl
	if slot >= 0 {
		p = &d.data[slot%len(d.data)]
	}
	if *p == nil {
		*p = d.newWorker()
	}
	return *p, nil
}

// Close stops the workers that are idle. Workers blocked in the kernel are left.
func (d *Drive) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	for _, w := range append([]*worker{d.ctrl}, d.data...) {
		if w != nil && !w.abandoned {
			close(w.tasks)
		}
	}
	d.ctrl = nil
	for i := range d.data {
		d.data[i] = nil
	}
}

// run executes fn on a worker with a deadline.
func (d *Drive) run(slot int, timeout time.Duration, fn func() error) error {
	w, err := d.workerFor(slot)
	if err != nil {
		return err
	}
	t := task{fn: fn, res: make(chan error, 1)}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case w.tasks <- t:
	case <-timer.C:
		return d.abandon(w)
	}
	select {
	case err := <-t.res:
		return err
	case <-timer.C:
	}
	// Deadline: cancel the thread's synchronous I/O and wait a grace time.
	d.cancel(w.handle)
	g := time.NewTimer(d.cfg.Grace)
	defer g.Stop()
	select {
	case <-t.res:
		return ErrStalled
	case <-g.C:
		return d.abandon(w)
	}
}

// abandon gives up a worker that did not come back and starts a new one next time.
func (d *Drive) abandon(w *worker) error {
	d.mu.Lock()
	w.abandoned = true
	for i := range d.data {
		if d.data[i] == w {
			d.data[i] = nil
		}
	}
	if d.ctrl == w {
		d.ctrl = nil
	}
	d.mu.Unlock()
	d.Health.stuckWorker(d.cfg.MaxStuck)
	return ErrStalled
}

func (h *Health) forcedDownNow() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.forcedDown
}

func (d *Drive) fail(err error) error {
	d.Health.failed(err)
	return err
}

// Stat checks that a path is reachable (the root of the shared folder).
func (d *Drive) Stat(path string) error {
	err := d.run(slotCtrl, d.cfg.OpTimeout, func() error { return d.fs.Stat(path) })
	if err != nil {
		return d.fail(err)
	}
	d.Health.ok()
	return nil
}

// MkdirAll creates a folder.
func (d *Drive) MkdirAll(path string) error {
	err := d.run(slotCtrl, d.cfg.OpTimeout, func() error { return d.fs.MkdirAll(path) })
	if err != nil {
		return d.fail(err)
	}
	d.Health.ok()
	return nil
}

// ReadSmall reads a small file such as the ack.
func (d *Drive) ReadSmall(path string, max int) ([]byte, error) {
	var out []byte
	err := d.run(slotCtrl, d.cfg.OpTimeout, func() (e error) { out, e = d.fs.ReadSmall(path, max); return })
	if err != nil {
		return nil, d.fail(err)
	}
	d.Health.ok()
	return out, nil
}

// Latency is what one file write cost.
type Latency struct{ Create, Write, Close time.Duration }

// WriteFile creates a new file and writes data to it: create, write in blocks, close,
// each with its own deadline (a write may take 4 times what the current rate
// predicts, at least the operation timeout).
func (d *Drive) WriteFile(path string, data []byte) (Latency, error) {
	return d.WriteFileOn(0, path, data)
}

// WriteFileOn is WriteFile on one data stream (0 .. Streams-1), or on the control
// worker (slotCtrl, for the small probe file).
func (d *Drive) WriteFileOn(slot int, path string, data []byte) (Latency, error) {
	var lat Latency
	box := &fileBox{}
	t0 := time.Now()
	err := d.run(slot, d.cfg.OpTimeout, func() error {
		f, e := d.fs.Create(path)
		if e == nil {
			box.put(f)
		}
		return e
	})
	lat.Create = time.Since(t0)
	if err != nil {
		box.abandon() // a create that comes back later must not leak its handle
		return lat, d.fail(err)
	}
	f := box.get()
	t0 = time.Now()
	var gated time.Duration // time spent waiting at the gate is not drive time
	wt := time.Duration(4 * float64(len(data)) / d.Health.Rate() * float64(time.Second))
	if wt < d.cfg.OpTimeout {
		wt = d.cfg.OpTimeout
	}
	for off := 0; off < len(data); {
		end := off + d.cfg.IOBlock
		if end > len(data) {
			end = len(data)
		}
		block := data[off:end]
		if d.Gate != nil {
			g0 := time.Now()
			d.Gate()
			gated += time.Since(g0)
		}
		err = d.run(slot, wt, func() error {
			n, e := f.Write(block)
			if e == nil && n < len(block) {
				e = io.ErrShortWrite
			}
			return e
		})
		if err != nil {
			go f.Close() // best effort; it may block on a dead drive
			lat.Write = time.Since(t0)
			return lat, d.fail(err)
		}
		off = end
	}
	lat.Write = time.Since(t0) - gated
	t0 = time.Now()
	err = d.run(slot, d.cfg.OpTimeout, func() error { return f.Close() })
	lat.Close = time.Since(t0)
	if err != nil {
		return lat, d.fail(err)
	}
	d.Health.wrote(len(data), lat.Create, lat.Write, lat.Close)
	return lat, nil
}

// fileBox hands a created file from the worker to the caller, and closes it if the
// caller gave up on the create before it finished.
type fileBox struct {
	mu   sync.Mutex
	f    File
	dead bool
}

func (b *fileBox) put(f File) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.dead {
		go f.Close()
		return
	}
	b.f = f
}

func (b *fileBox) get() File {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.f
}

func (b *fileBox) abandon() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.dead = true
	if b.f != nil {
		go b.f.Close()
		b.f = nil
	}
}

// String is a one-line description for logs.
func (l Latency) String() string {
	return fmt.Sprintf("create %v, write %v, close %v", l.Create.Round(time.Millisecond), l.Write.Round(time.Millisecond), l.Close.Round(time.Millisecond))
}
