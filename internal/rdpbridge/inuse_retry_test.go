package rdpbridge

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestConnectIsRetriedWhileTheSessionIsInUse(t *testing.T) {
	calls, slept := 0, []time.Duration(nil)
	sleep := func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }
	got, err := retryWhileInUse(context.Background(), false, sleep, func() (int, error) {
		if calls++; calls < 3 {
			return 0, ErrSessionInUse
		}
		return 7, nil
	})
	if err != nil || got != 7 || calls != 3 || len(slept) != 2 || slept[1] <= slept[0] {
		t.Errorf("got %d, %v after %d calls, pauses %v", got, err, calls, slept)
	}
}

func TestConnectInUseIsNotRetried(t *testing.T) {
	ended := func(context.Context, time.Duration) error { return context.DeadlineExceeded }
	calls := 0
	busy := func() (int, error) { calls++; return 0, ErrSessionInUse }
	for name, skip := range map[string]bool{"caller will not wait": true, "time ran out": false} {
		calls = 0
		if _, err := retryWhileInUse(context.Background(), skip, ended, busy); !errors.Is(err, ErrSessionInUse) || calls != 1 {
			t.Errorf("%s: %v after %d calls", name, err, calls)
		}
	}
}
