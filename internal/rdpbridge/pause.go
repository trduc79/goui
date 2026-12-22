package rdpbridge

import (
	"context"
	"sync/atomic"
	"time"
)

// paused holds all host->remote input and new remote calls until it is cleared.
// The host's hotkey (Scroll Lock) toggles it, so the operator can take the
// keyboard back at any time.
var paused atomic.Bool

// Paused reports whether goui is paused.
func Paused() bool { return paused.Load() }

// SetPaused pauses or resumes goui's remote input and calls.
func SetPaused(v bool) { paused.Store(v) }

// workstationLocked reports whether the local workstation is locked (R5). A
// locked workstation shows no window, so captures come back blank and input
// goes nowhere: goui holds its input and new calls until it is unlocked, as for
// the Scroll Lock pause, instead of failing with ErrBillboardNotVisible.
// Windows sets it to w32.WorkstationLocked; tests replace it.
var workstationLocked = func() bool { return false }

// waitWhilePaused blocks while goui is paused or the local workstation is
// locked. It returns ctx's error if ctx ends first, so a paused command still
// honours its timeout.
func waitWhilePaused(ctx context.Context) error {
	var lockedSince time.Time
	for {
		locked := workstationLocked()
		if !locked && !Paused() {
			break
		}
		if locked && lockedSince.IsZero() {
			lockedSince = time.Now()
			Logf("host: the local workstation is locked; waiting until it is unlocked")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	if !lockedSince.IsZero() {
		Stats.Since("pause.locked", lockedSince)
		Logf("host: the local workstation is unlocked after %v; going on", time.Since(lockedSince).Round(time.Second))
	}
	return nil
}
