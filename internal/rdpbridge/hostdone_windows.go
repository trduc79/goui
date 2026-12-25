//go:build windows

package rdpbridge

import "time"

// WaitHostDone blocks until the host has nothing left to type into this
// billboard: shortly after its goodbye, or after a quiet spell without one.
// Call it before a restarting helper exits.
func (bb *Billboard) WaitHostDone() {
	waitHostDone(time.Now,
		func() time.Time { return unixNanoTime(bb.lastInput.Load()) },
		func() time.Time { return unixNanoTime(lastBye.Load()) },
		time.Sleep)
}
