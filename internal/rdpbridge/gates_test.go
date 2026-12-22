package rdpbridge

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestWaitLocalQuietPassesWhenAlreadyIdle(t *testing.T) {
	idle := func() time.Duration { return 5 * time.Second }
	if err := waitLocalQuiet(context.Background(), idle, 2*time.Second, time.Second, time.Millisecond); err != nil {
		t.Fatalf("idle for 5 s: %v", err)
	}
}

func TestWaitLocalQuietWaitsForTheQuiet(t *testing.T) {
	var calls atomic.Int32
	idle := func() time.Duration {
		if calls.Add(1) < 5 {
			return 0 // the user is still typing
		}
		return 3 * time.Second
	}
	if err := waitLocalQuiet(context.Background(), idle, 2*time.Second, time.Second, time.Millisecond); err != nil {
		t.Fatalf("quiet after a few polls: %v", err)
	}
	if calls.Load() < 5 {
		t.Fatalf("returned after %d polls, before the input stopped", calls.Load())
	}
}

func TestWaitLocalQuietRefusesWhileInputGoesOn(t *testing.T) {
	// 0 is also what IdleTime reports when it cannot read the time: busy.
	idle := func() time.Duration { return 0 }
	start := time.Now()
	err := waitLocalQuiet(context.Background(), idle, 2*time.Second, 60*time.Millisecond, 5*time.Millisecond)
	if !errors.Is(err, ErrLocalInputActive) {
		t.Fatalf("err = %v, want ErrLocalInputActive", err)
	}
	if d := time.Since(start); d < 60*time.Millisecond {
		t.Fatalf("refused after %v, before the timeout", d)
	}
}

func TestWaitLocalQuietStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	idle := func() time.Duration { return 0 }
	if err := waitLocalQuiet(ctx, idle, 2*time.Second, time.Minute, time.Millisecond); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestRefusedForNow(t *testing.T) {
	for _, err := range []error{
		ErrBillboardNotVisible, ErrBillboardNotFocused, ErrBillboardBusy,
		ErrModifierHeld, ErrLocalInputActive,
		fmt.Errorf("piece 2: %w", ErrModifierHeld),
	} {
		if !refusedForNow(err) {
			t.Errorf("%v should refuse the line only for now", err)
		}
	}
	for _, err := range []error{nil, context.Canceled, errors.New("PostMessage failed")} {
		if refusedForNow(err) {
			t.Errorf("%v should not be retried as a refusal", err)
		}
	}
}
