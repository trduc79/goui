package rdpbridge

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// staleAckTransport hands out what a previous connection left on screen: an
// acknowledgement for frame 5. It counts the frames written and answers none.
type staleAckTransport struct {
	Transport
	read   chan struct{} // closed once the stale frame has been read and handled
	served atomic.Bool
	writes atomic.Int32
}

func (s *staleAckTransport) ReadFrame(ctx context.Context) ([]byte, error) {
	if s.served.CompareAndSwap(false, true) {
		return encodeFrame(Frame{Ver: frameVersion, Ack: 5}), nil
	}
	close(s.read)
	<-ctx.Done()
	return nil, ctx.Err()
}

func (s *staleAckTransport) WriteFrame(context.Context, []byte) error {
	s.writes.Add(1)
	return nil
}

// An acknowledgement of a frame never sent must not count: taking it left the
// hello reply untyped, so the host thought it was connected and the helper did
// not.
func TestAckOfAFrameNeverSentIsIgnored(t *testing.T) {
	st := &staleAckTransport{read: make(chan struct{})}
	l := NewLink(st, LinkOptions{Retransmit: 5 * time.Millisecond, BatchWait: 10 * time.Millisecond})
	defer l.Close()
	<-st.read

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := l.Send(ctx, []byte("hello ack")); err == nil {
		t.Error("Send reported delivery on a stale acknowledgement")
	}
	if st.writes.Load() == 0 {
		t.Error("the frame was never written")
	}
}
