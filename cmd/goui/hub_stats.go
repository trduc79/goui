package main

import (
	"fmt"
	"sync"
	"time"
)

// hubStats is the hub's observable state, shared between the worker goroutine
// that changes it and the status command (or the portal) that reports it.
// Everything the worker owns is copied in here under the mutex, so a status
// read never races the queue.
type hubStats struct {
	mu       sync.Mutex
	start    time.Time
	reuse    time.Duration
	session  bool
	lastDone time.Time
	calls    int
	connects int
	running  bool
	queued   int
}

func newHubStats(reuse time.Duration) *hubStats {
	return &hubStats{start: time.Now(), reuse: reuse}
}

func (s *hubStats) setSession(open bool) {
	s.mu.Lock()
	s.session = open
	s.mu.Unlock()
}

func (s *hubStats) connected() {
	s.mu.Lock()
	s.connects++
	s.mu.Unlock()
}

func (s *hubStats) commandDone() {
	s.mu.Lock()
	s.calls++
	s.lastDone = time.Now()
	s.mu.Unlock()
}

func (s *hubStats) setRunning(b bool) {
	s.mu.Lock()
	s.running = b
	s.mu.Unlock()
}

func (s *hubStats) setQueued(n int) {
	s.mu.Lock()
	s.queued = n
	s.mu.Unlock()
}

// String is the one-line status the hub answers with.
func (s *hubStats) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := "no session open"
	if s.session {
		last := "no command yet"
		if !s.lastDone.IsZero() {
			last = fmt.Sprintf("last command %v ago", time.Since(s.lastDone).Round(time.Second))
		}
		state = fmt.Sprintf("session open, %s (closes after %v idle)", last, s.reuse)
	}
	busy := "idle"
	if s.running {
		busy = "running a command"
	}
	return fmt.Sprintf("hub up %v; %s; %d queued; %s; %s, %s",
		time.Since(s.start).Round(time.Second), state, s.queued, busy,
		count(s.calls, "command"), count(s.connects, "connection"))
}

func count(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}
