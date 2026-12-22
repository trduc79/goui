//go:build windows

package main

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// No test in this package reaches a real remote session unless a live test
// was asked for with GOUI_OPTICAL_LIVE=1. Without this, a command run with
// options a test takes for wrong, but which have since become right, connects
// to the open session and types into it (it happened once, with -rows 7b).
func init() {
	if os.Getenv("GOUI_OPTICAL_LIVE") != "" {
		return
	}
	findSession = func(uintptr) (uintptr, error) {
		return 0, errors.New("tests do not reach a remote session; set GOUI_OPTICAL_LIVE=1 for the live tests")
	}
}

// TestNoTestReachesASession: the command that once reached the session now
// stops at findSession, before its warning and countdown.
func TestNoTestReachesASession(t *testing.T) {
	if os.Getenv("GOUI_OPTICAL_LIVE") != "" {
		t.Skip("GOUI_OPTICAL_LIVE is set: the live tests use the real session")
	}
	if _, err := findSession(0); err == nil {
		t.Fatal("findSession found a session in a test")
	}
	err := cmdRemoteProbeInput([]string{"-rows", "7b", "-countdown", "0s"})
	if err == nil || !strings.Contains(err.Error(), "tests do not reach a remote session") {
		t.Fatalf("probe-input -rows 7b: %v", err)
	}
}
