package rdpbridge

import (
	"testing"
	"time"
)

func TestHostDone(t *testing.T) {
	asked := time.Unix(1000, 0)
	at := func(s int) time.Time { return asked.Add(time.Duration(s) * time.Second) }
	for _, c := range []struct {
		name              string
		now, lastKey, bye time.Time
		want              bool
	}{
		{"still typing", at(3), at(2), time.Time{}, false},
		{"quiet without a goodbye", at(5), at(-1), time.Time{}, true},
		{"no key ever", at(0), time.Time{}, time.Time{}, true},
		{"just after the goodbye", at(4), at(2), at(2), false},
		{"past the goodbye's grace", at(6), at(2), at(2), true},
		{"a goodbye just before the request", at(3), at(-1), at(-1), true},
		{"keys after an earlier goodbye", at(4), at(2), at(-60), false},
		{"never quiet", at(7), at(7), time.Time{}, true},
	} {
		if got := hostDone(c.now, asked, c.lastKey, c.bye); got != c.want {
			t.Errorf("%s: hostDone = %v, want %v", c.name, got, c.want)
		}
	}
}

// The wait lasts while keys keep coming and ends a grace after the goodbye.
func TestWaitHostDone(t *testing.T) {
	start := time.Unix(1000, 0)
	clock := start
	byeAt := start.Add(2 * time.Second)
	waitHostDone(
		func() time.Time { return clock },
		func() time.Time { // keys until the goodbye
			if clock.Before(byeAt) {
				return clock
			}
			return byeAt
		},
		func() time.Time {
			if clock.Before(byeAt) {
				return time.Time{}
			}
			return byeAt
		},
		func(d time.Duration) { clock = clock.Add(d) })
	if got, want := clock.Sub(start), 2*time.Second+hostByeGrace; got != want {
		t.Fatalf("waited %v, want %v", got, want)
	}
}
