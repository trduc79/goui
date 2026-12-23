//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"goui/internal/rdpbridge"
	"goui/internal/w32"
)

// Probe 7b, the helper's side (plan-stealth-input.md 13.3): does a posted
// click on a red code give the billboard focus while the session is behind?
// The probe-focus op makes the code red on purpose and keeps it so for a
// while; the host then posts its click and watches the colour.

// maxFocusHold bounds how long probe-focus may keep the billboard unfocused.
const maxFocusHold = 15 * time.Second

// focusHoldUntil is when the hold ends (Unix nanoseconds; 0: no hold). While
// it lasts, keepBillboardFocusedIdle does not take focus back.
var focusHoldUntil atomic.Int64

// focusHeld reports whether a probe-focus hold is in force.
func focusHeld() bool { return time.Now().UnixNano() < focusHoldUntil.Load() }

// parseFocusHold reads probe-focus's argument: whole seconds, 1 to 15.
func parseFocusHold(arg string) (time.Duration, error) {
	n, err := strconv.Atoi(strings.TrimSpace(arg))
	if err != nil || n < 1 {
		return 0, fmt.Errorf("probe-focus wants whole seconds, 1 to %d, not %q", int(maxFocusHold/time.Second), arg)
	}
	return min(time.Duration(n)*time.Second, maxFocusHold), nil
}

// probeFocusOp holds the focus retake back for the time asked, then gives
// focus to a small goui window in the middle of the screen (away from the
// billboard's corner, so it never covers the code). The window closes itself
// when the hold ends, and the billboard takes focus back as usual.
func probeFocusOp(ctx context.Context, arg string) ([]byte, error) {
	hold, err := parseFocusHold(arg)
	if err != nil {
		return nil, err
	}
	until := time.Now().Add(hold).UnixNano()
	focusHoldUntil.Store(until)
	release := func() { focusHoldUntil.CompareAndSwap(until, 0) }
	const w, h = 360, 120
	sw, sh := int(w32.SystemMetric(w32.SM_CXSCREEN)), int(w32.SystemMetric(w32.SM_CYSCREEN))
	win, err := rdpbridge.NewBillboard("goui focus probe - closes itself", (sw-w)/2, (sh-h)/2, w, h)
	if err != nil {
		release()
		return nil, fmt.Errorf("probe-focus: %w", err)
	}
	if err := w32.EnsureForeground(win.HWND(), 2*time.Second); err != nil {
		win.Close()
		release()
		return nil, errors.New("probe-focus: the probe window could not take focus: " + err.Error())
	}
	go func() {
		time.Sleep(hold)
		win.Close()
		release()
	}()
	rdpbridge.Logf("helper: probe-focus: the code stays red for %v (probe 7b)", hold)
	return []byte(fmt.Sprintf("focus held back for %v", hold)), nil
}
