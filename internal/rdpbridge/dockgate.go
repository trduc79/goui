package rdpbridge

import (
	"context"
	"time"
)

// frameGate is what a docking helper does before it draws for the host.
type frameGate interface {
	// beforeFrame brings the billboard back, waiting if it may not yet.
	beforeFrame(ctx context.Context) (revealed bool, err error)
}

// revealHold is how long the first frame after the billboard comes back stays,
// so the remote desktop has sent the window before the next one replaces it.
const revealHold = 500 * time.Millisecond

// gatedTransport is a helper transport behind a frameGate.
type gatedTransport struct {
	Transport
	gate frameGate
}

func (g *gatedTransport) WriteFrame(ctx context.Context, frame []byte) error {
	revealed, err := g.gate.beforeFrame(ctx)
	if err != nil {
		return err
	}
	if err := g.Transport.WriteFrame(ctx, frame); err != nil || !revealed {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(revealHold):
		return nil
	}
}
