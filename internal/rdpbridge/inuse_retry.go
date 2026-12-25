package rdpbridge

import (
	"context"
	"errors"
	"time"
)

// retryWhileInUse runs connect again, after a growing pause, for as long as it
// stops because a person is using the remote session. Connecting again is safe:
// no command exists yet, and every attempt has its own connection ID. It gives
// up with ErrSessionInUse when ctx ends, or at once when skip is set.
func retryWhileInUse[T any](ctx context.Context, skip bool, sleep func(context.Context, time.Duration) error, connect func() (T, error)) (T, error) {
	pause := inUseBackoffMin
	for {
		v, err := connect()
		if !errors.Is(err, ErrSessionInUse) || skip || ctx.Err() != nil {
			return v, err
		}
		Logf("host: the remote session is in use; connecting again in %v", pause)
		if sleep(ctx, pause) != nil {
			return v, err
		}
		pause = min(2*pause, inUseBackoffMax)
	}
}

func sleepFor(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
