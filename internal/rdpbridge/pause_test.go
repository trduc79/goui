package rdpbridge

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// lockedFor makes workstationLocked read locked for the rest of the test.
func lockedFor(t *testing.T, locked *atomic.Bool) {
	t.Helper()
	old := workstationLocked
	workstationLocked = locked.Load
	t.Cleanup(func() { workstationLocked = old })
}

func TestWaitWhilePausedReturnsAtOnce(t *testing.T) {
	var locked atomic.Bool
	lockedFor(t, &locked)
	start := time.Now()
	if err := waitWhilePaused(context.Background()); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 50*time.Millisecond {
		t.Fatalf("took %v with nothing paused or locked", d)
	}
}

// A locked workstation holds input until it is unlocked (R5), like the
// Scroll Lock pause.
func TestWaitWhilePausedHoldsWhileLocked(t *testing.T) {
	var locked atomic.Bool
	locked.Store(true)
	lockedFor(t, &locked)
	done := make(chan error, 1)
	go func() { done <- waitWhilePaused(context.Background()) }()
	select {
	case err := <-done:
		t.Fatalf("returned while locked: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	locked.Store(false)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("still waiting a second after the unlock")
	}
}

// A command's timeout still ends the wait.
func TestWaitWhilePausedHonoursTheContextWhileLocked(t *testing.T) {
	var locked atomic.Bool
	locked.Store(true)
	lockedFor(t, &locked)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if err := waitWhilePaused(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v, want the deadline", err)
	}
}

// The Scroll Lock pause still holds on its own.
func TestWaitWhilePausedHoldsWhilePaused(t *testing.T) {
	var locked atomic.Bool
	lockedFor(t, &locked)
	SetPaused(true)
	t.Cleanup(func() { SetPaused(false) })
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if err := waitWhilePaused(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v, want the deadline while paused", err)
	}
}
