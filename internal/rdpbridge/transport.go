package rdpbridge

import (
	"context"
	"errors"
	"math/rand"
	"sync"
	"time"
)

// ErrClosed is returned by a transport or link once it has been closed.
var ErrClosed = errors.New("rdpbridge: closed")

// Transport is one carrier of framed bytes across the session boundary. Every
// carrier - the in-memory loopback here, and later a clipboard, a Teams relay,
// a reverse tunnel, or the optical GVC + typed console - implements this same
// interface, so the Link and everything above it are carrier-agnostic.
//
// WriteFrame and ReadFrame exchange whole frames (as produced by encodeFrame);
// a carrier must preserve frame boundaries but may lose, duplicate, delay,
// reorder or corrupt frames. The Link layer makes delivery reliable on top.
type Transport interface {
	Name() string
	// Probe reports, cheaply and without user-visible side effects, whether
	// this carrier is usable right now and its rough round-trip time.
	Probe(ctx context.Context) (ok bool, rtt time.Duration, err error)
	WriteFrame(ctx context.Context, frame []byte) error
	ReadFrame(ctx context.Context) ([]byte, error)
}

// FaultConfig configures the impairments LoopbackTransport injects. Rates are
// probabilities in [0,1] applied per frame. A fixed Seed makes which frames are
// hit deterministic (timing is not); zero seeds from the clock.
type FaultConfig struct {
	Loss    float64       // drop a frame entirely
	Dup     float64       // deliver a frame twice
	Corrupt float64       // flip one bit in a delivered copy (CRC should catch it)
	Latency time.Duration // base delay before delivery
	Jitter  time.Duration // extra uniform [0,Jitter) delay; non-zero reorders
	Seed    int64
}

func (c FaultConfig) clean() bool {
	return c.Loss == 0 && c.Dup == 0 && c.Corrupt == 0 && c.Jitter == 0
}

// NewLoopback returns two connected in-memory transports and a close function.
// Frames written to a arrive at b and vice versa, subject to f. It is the
// deterministic test harness for the whole stack: no screen, no RDP, no Teams.
func NewLoopback(f FaultConfig) (a, b Transport, closeFn func()) {
	p := &pipe{faults: newFaultState(f), closed: make(chan struct{})}
	ea := &endpoint{name: "loopback-a", in: make(chan []byte, 1024), p: p}
	eb := &endpoint{name: "loopback-b", in: make(chan []byte, 1024), p: p}
	ea.out, eb.out = eb, ea
	return ea, eb, p.close
}

type pipe struct {
	faults *faultState
	closed chan struct{}
	once   sync.Once
}

func (p *pipe) close() { p.once.Do(func() { close(p.closed) }) }

type endpoint struct {
	name string
	in   chan []byte
	out  *endpoint
	p    *pipe
}

func (e *endpoint) Name() string { return e.name }

func (e *endpoint) Probe(ctx context.Context) (bool, time.Duration, error) {
	select {
	case <-e.p.closed:
		return false, 0, ErrClosed
	default:
		return true, e.p.faults.cfg.Latency, nil
	}
}

func (e *endpoint) ReadFrame(ctx context.Context) ([]byte, error) {
	select {
	case b := <-e.in:
		return b, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-e.p.closed:
		return nil, ErrClosed
	}
}

func (e *endpoint) WriteFrame(ctx context.Context, frame []byte) error {
	select {
	case <-e.p.closed:
		return ErrClosed
	default:
	}
	f := e.p.faults
	// The frame is "on the wire" even if it is then dropped.
	if f.hit(f.cfg.Loss) {
		return nil
	}
	deliveries := 1
	if f.hit(f.cfg.Dup) {
		deliveries = 2
	}
	for i := 0; i < deliveries; i++ {
		data := append([]byte(nil), frame...)
		if f.hit(f.cfg.Corrupt) {
			f.corrupt(data)
		}
		e.schedule(data, f.delay())
	}
	return nil
}

func (e *endpoint) schedule(b []byte, d time.Duration) {
	deliver := func() {
		select {
		case e.out.in <- b:
		case <-e.p.closed:
		}
	}
	if d <= 0 {
		// Synchronous so a fault-free pipe never reorders.
		deliver()
		return
	}
	time.AfterFunc(d, deliver)
}

// faultState guards a deterministic RNG shared by both directions.
type faultState struct {
	cfg FaultConfig
	mu  sync.Mutex
	rng *rand.Rand
}

func newFaultState(c FaultConfig) *faultState {
	seed := c.Seed
	if seed == 0 {
		seed = time.Now().UnixNano()
	}
	return &faultState{cfg: c, rng: rand.New(rand.NewSource(seed))}
}

func (f *faultState) hit(p float64) bool {
	if p <= 0 {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rng.Float64() < p
}

func (f *faultState) delay() time.Duration {
	d := f.cfg.Latency
	if f.cfg.Jitter > 0 {
		f.mu.Lock()
		d += time.Duration(f.rng.Int63n(int64(f.cfg.Jitter)))
		f.mu.Unlock()
	}
	return d
}

func (f *faultState) corrupt(b []byte) {
	if len(b) == 0 {
		return
	}
	f.mu.Lock()
	i := f.rng.Intn(len(b))
	bit := byte(1) << uint(f.rng.Intn(8))
	f.mu.Unlock()
	b[i] ^= bit
}
