package main

import (
	"strings"
	"testing"
	"time"
)

func TestHubStatsString(t *testing.T) {
	s := newHubStats(15 * time.Second)
	if got := s.String(); !strings.Contains(got, "no session open") || !strings.Contains(got, "idle") {
		t.Fatalf("fresh = %q", got)
	}
	s.setSession(true)
	s.connected()
	s.commandDone()
	s.setQueued(2)
	s.setRunning(true)
	got := s.String()
	for _, want := range []string{"session open", "last command 0s ago", "2 queued", "running a command", "1 commands", "1 connections"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q does not contain %q", got, want)
		}
	}
	s.setSession(false)
	s.setRunning(false)
	if got := s.String(); !strings.Contains(got, "no session open") || !strings.Contains(got, "idle") {
		t.Fatalf("closed = %q", got)
	}
}

// An open session with no command yet must not report an absurd age.
func TestHubStatsNoCommandYet(t *testing.T) {
	s := newHubStats(time.Second)
	s.setSession(true)
	if got := s.String(); !strings.Contains(got, "no command yet") {
		t.Fatalf("got %q", got)
	}
}
