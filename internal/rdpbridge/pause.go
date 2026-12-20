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

// waitWhilePaused blocks while goui is paused. It returns ctx's error if ctx
// ends first, so a paused command still honours its timeout.
func waitWhilePaused(ctx context.Context) error {
	for Paused() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}
