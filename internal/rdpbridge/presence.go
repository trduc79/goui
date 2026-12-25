package rdpbridge

import (
	"context"
	"sync"
	"time"
)

// Whether a person is using the remote session. The session's last-input time
// (GetLastInputInfo, no hooks) counts the person's keys and mouse, but also the
// host's typing and clicks and goui's own injected input. So every input goui
// knows the source of is recorded, and only input with no such record near it
// is taken for a person's.
//
// What this cannot tell apart: a person typing into, or clicking, the billboard
// or tab looks like the host; input within the slack of a record is hidden by
// it; and input injected by another program (a plugin's own) looks like a
// person.

const (
	// heardSlack is how far the session's input time may lie from the moment a
	// window of the helper received the host's key or click.
	heardSlack = 500 * time.Millisecond
	// injectedSlack is the same for input goui itself injects, which the
	// session records at once.
	injectedSlack = 50 * time.Millisecond
	// presenceSettle is how long a new input time waits to be attributed: a
	// click's mouse move arrives before the click does.
	presenceSettle = 600 * time.Millisecond
	// presencePoll is how often the input time is read.
	presencePoll = 50 * time.Millisecond
)

type ownInput struct {
	at    time.Time
	slack time.Duration
}

// Presence watches for a person in the session. A nil Presence, or one with no
// quiet time, never sees one.
type Presence struct {
	quiet time.Duration // a person is taken to be there this long after input
	idle  func() time.Duration
	now   func() time.Time

	mu      sync.Mutex
	own     []ownInput
	seen    time.Time // the latest input time read
	pending []time.Time
	person  time.Time // the person's latest input
}

// NewPresence returns a watch over the session's idle time; quiet 0 turns it
// off. Call Run to sample.
func NewPresence(quiet time.Duration, idle func() time.Duration) *Presence {
	return &Presence{quiet: quiet, idle: idle, now: time.Now}
}

// Run samples until ctx is done.
func (p *Presence) Run(ctx context.Context) {
	if p == nil || p.quiet <= 0 {
		return
	}
	t := time.NewTicker(presencePoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			p.sample()
		}
	}
}

// Heard records a key or click the host sent, as a window of the helper
// received it.
func (p *Presence) Heard() { p.record(heardSlack) }

// Injected records input goui has just injected itself.
func (p *Presence) Injected() { p.record(injectedSlack) }

func (p *Presence) record(slack time.Duration) {
	if p == nil || p.quiet <= 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.own = append(p.own, ownInput{now, slack})
	for len(p.own) > 0 && now.Sub(p.own[0].at) > 3*time.Second {
		p.own = p.own[1:]
	}
}

// sample reads the input time and attributes what has settled.
func (p *Presence) sample() {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	// The idle time has the system tick's granularity: allow for its jitter.
	if at := now.Add(-p.idle()); at.Sub(p.seen) > 30*time.Millisecond {
		p.seen = at
		p.pending = append(p.pending, at)
	}
	rest := p.pending[:0]
	for _, at := range p.pending {
		if now.Sub(at) < presenceSettle {
			rest = append(rest, at)
			continue
		}
		if !p.ownsLocked(at) && at.After(p.person) {
			p.person = at
		}
	}
	p.pending = rest
}

func (p *Presence) ownsLocked(at time.Time) bool {
	for _, o := range p.own {
		if d := at.Sub(o.at); d <= o.slack && d >= -o.slack {
			return true
		}
	}
	return false
}

// InUse reports that a person has used the session within the quiet time.
func (p *Presence) InUse() bool {
	if p == nil || p.quiet <= 0 {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.person.IsZero() && p.now().Sub(p.person) < p.quiet
}

// UsedSince reports that a person has used the session after t.
func (p *Presence) UsedSince(t time.Time) bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.person.After(t)
}
