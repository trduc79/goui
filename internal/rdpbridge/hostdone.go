package rdpbridge

import (
	"sync/atomic"
	"time"
)

// A helper that restarts must not leave while the host is still typing to it:
// keys that arrive after its window is gone, the Enter included, go to whatever
// has the focus next. The host may still have the acknowledgement of the restart
// reply and its goodbye to type, so the exit waits for those.
const (
	// hostByeGrace is how long after a goodbye the helper still shows its board,
	// so the host reads the acknowledgement and does not type the goodbye again.
	hostByeGrace = 4 * time.Second
	// hostQuiet is how long without a key from the host, when no goodbye comes
	// (a session the host keeps open), before it is taken to be done.
	hostQuiet = 6 * time.Second
	// hostDoneLimit bounds the whole wait. A helper that restarted into this
	// one gives it 10 s to exit, so it stays under that with the restart delay.
	hostDoneLimit = 7 * time.Second
)

// lastBye is when HelperServe last heard a goodbye (unix nanoseconds).
var lastBye atomic.Int64

// hostDone reports whether a helper asked at asked to leave may do so at now,
// given its last typed character and the last goodbye (zero for none). A
// goodbye counts while nothing was typed after it.
func hostDone(now, asked, lastKey, bye time.Time) bool {
	switch {
	case now.Sub(asked) >= hostDoneLimit:
		return true
	case !bye.IsZero() && !lastKey.After(bye):
		return now.Sub(bye) >= hostByeGrace
	}
	return now.Sub(lastKey) >= hostQuiet
}

// waitHostDone blocks until hostDone, reading the clock and the two events
// through the functions given.
func waitHostDone(now func() time.Time, lastKey, bye func() time.Time, sleep func(time.Duration)) {
	asked := now()
	for !hostDone(now(), asked, lastKey(), bye()) {
		sleep(100 * time.Millisecond)
	}
}

func unixNanoTime(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}
