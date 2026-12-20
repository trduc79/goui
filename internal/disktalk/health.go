package disktalk

import (
	"errors"
	"sync"
	"time"
)

// Drive states (plan 7.2).
const (
	StateOff     = "off"
	StateUnknown = "unknown"
	StateOK      = "ok"
	StateSlow    = "slow"
	StateStalled = "stalled"
	StateDown    = "down"
)

// Health is what the helper knows about the drive. It is updated by every drive
// operation, so the sending itself is the probe.
type Health struct {
	mu           sync.Mutex
	state        string
	rate         float64 // bytes/s, EWMA
	create       time.Duration
	closeLat     time.Duration
	writePerMB   time.Duration
	stuck        int
	lastErr      string
	changed      time.Time
	slowRate     float64
	forcedDown   bool
	probeFails   int
	stalledSteps []time.Duration
	downSteps    []time.Duration
	lastSuccess  time.Time
}

// HealthInfo is a snapshot.
type HealthInfo struct {
	State      string
	Rate       float64
	Create     time.Duration
	Close      time.Duration
	WritePerMB time.Duration
	Stuck      int
	LastErr    string
}

func newHealth(slowRate float64) *Health {
	return &Health{state: StateUnknown, rate: 25 << 10, create: 5 * time.Second, slowRate: slowRate}
}

func (h *Health) set(s string) {
	if h.state != s {
		h.state, h.changed = s, time.Now()
	}
}

// Info returns a snapshot.
func (h *Health) Info() HealthInfo {
	h.mu.Lock()
	defer h.mu.Unlock()
	return HealthInfo{h.state, h.rate, h.create, h.closeLat, h.writePerMB, h.stuck, h.lastErr}
}

// Rate is the write throughput estimate in bytes per second.
func (h *Health) Rate() float64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rate
}

// Fixed is the estimated fixed cost of one file (create plus close).
func (h *Health) Fixed() time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.create + h.closeLat
}

// State is the current state.
func (h *Health) State() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state
}

func ewma(old, v float64) float64 { return 0.7*old + 0.3*v }

// wrote records a completed file: its size and the three latencies.
func (h *Health) wrote(bytes int, create, write, closeD time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.create = time.Duration(ewma(float64(h.create), float64(create)))
	h.closeLat = time.Duration(ewma(float64(h.closeLat), float64(closeD)))
	if write > 0 && bytes > 0 {
		r := float64(bytes) / write.Seconds()
		h.rate = ewma(h.rate, r)
		h.writePerMB = time.Duration(float64(write) * float64(1<<20) / float64(bytes))
	}
	h.lastErr, h.probeFails, h.lastSuccess = "", 0, time.Now()
	if !h.forcedDown {
		if h.rate < h.slowRate || h.create > 15*time.Second || h.closeLat > 15*time.Second {
			h.set(StateSlow)
		} else {
			h.set(StateOK)
		}
	}
}

// ok records a successful small operation (stat, mkdir, read).
func (h *Health) ok() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lastSuccess, h.probeFails, h.lastErr = time.Now(), 0, ""
	if !h.forcedDown && (h.state == StateUnknown || h.state == StateStalled || h.state == StateDown) {
		h.set(StateOK)
	}
}

// failed records a failed operation.
func (h *Health) failed(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lastErr = ErrCode(err)
	h.probeFails++
	switch {
	case h.forcedDown:
	case errors.Is(err, ErrStalled):
		h.set(StateStalled)
	case IsDown(err):
		h.set(StateDown)
	}
}

func (h *Health) stuckWorker(max int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stuck++
	if h.stuck >= max {
		h.forcedDown = true
		h.set(StateDown)
		h.lastErr = "drive stuck; restart the helper after the RDP connection is healthy"
	}
}

// ProbeDelay is how long to wait before the next probe in this state.
func (h *Health) ProbeDelay() time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := h.probeFails
	switch h.state {
	case StateStalled:
		return backoff(n, orSteps(h.stalledSteps, 30*time.Second, time.Minute, 2*time.Minute))
	case StateDown:
		if h.forcedDown {
			return 0 // never again
		}
		return backoff(n, orSteps(h.downSteps, time.Minute, 2*time.Minute, 5*time.Minute))
	}
	return 0
}

func orSteps(set []time.Duration, def ...time.Duration) []time.Duration {
	if len(set) > 0 {
		return set
	}
	return def
}

func backoff(n int, steps []time.Duration) time.Duration {
	if n < 1 {
		n = 1
	}
	if n > len(steps) {
		n = len(steps)
	}
	return steps[n-1]
}
