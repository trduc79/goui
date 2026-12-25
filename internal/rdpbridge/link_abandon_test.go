package rdpbridge

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// dropWriter loses every frame written through it while drop is set, and counts
// the writes.
type dropWriter struct {
	Transport
	drop   atomic.Bool
	writes atomic.Int32
}

func (w *dropWriter) WriteFrame(ctx context.Context, frame []byte) error {
	w.writes.Add(1)
	if w.drop.Load() {
		return nil
	}
	return w.Transport.WriteFrame(ctx, frame)
}

// nonceRecorder fails the test when one sequence number, so one nonce, seals two
// different plaintexts.
type nonceRecorder struct {
	Sealer
	t    *testing.T
	mu   sync.Mutex
	seen map[uint32]string
}

func (r *nonceRecorder) Seal(seq uint32, plaintext []byte) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	if old, ok := r.seen[seq]; ok && old != string(plaintext) {
		r.t.Errorf("seq %d sealed %q and then %q: nonce reused", seq, old, plaintext)
	}
	r.seen[seq] = string(plaintext)
	return r.Sealer.Seal(seq, plaintext)
}

func abandonPair(t *testing.T) (la, lb *Link, wa, wb *dropWriter) {
	t.Helper()
	a, b, closeFn := NewLoopback(FaultConfig{})
	key := make([]byte, 32)
	sa, err := NewAESGCM(key, 0, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	sb, err := NewAESGCM(key, 1, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	wa, wb = &dropWriter{Transport: a}, &dropWriter{Transport: b}
	opt := LinkOptions{Retransmit: 5 * time.Millisecond, BatchWait: 20 * time.Millisecond}
	oa, ob := opt, opt
	oa.Sealer = &nonceRecorder{Sealer: sa, t: t, seen: map[uint32]string{}}
	ob.Sealer = sb
	la, lb = NewLink(wa, oa), NewLink(wb, ob)
	t.Cleanup(func() { la.Close(); lb.Close(); closeFn() })
	return la, lb, wa, wb
}

func shortCtx(t *testing.T, d time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

func expect(t *testing.T, l *Link, want ...string) {
	t.Helper()
	for _, w := range want {
		got, err := l.Receive(shortCtx(t, 2*time.Second))
		if err != nil || string(got) != w {
			t.Fatalf("receive = %q, %v; want %q", got, err, w)
		}
	}
}

// The frame arrives but its ack is lost and the send is abandoned: the next,
// different payload must not be taken for a duplicate.
func TestLinkAbandonedSendAfterDelivery(t *testing.T) {
	la, lb, _, wb := abandonPair(t)
	wb.drop.Store(true)
	if err := la.Send(shortCtx(t, 50*time.Millisecond), []byte("first")); err == nil {
		t.Fatal("first send succeeded without an ack")
	}
	expect(t, lb, "first")
	wb.drop.Store(false)
	if err := la.Send(shortCtx(t, 2*time.Second), []byte("second")); err != nil {
		t.Fatal(err)
	}
	expect(t, lb, "second")
}

// The frame is lost and the send is abandoned: it is finished before anything
// new, under its own number.
func TestLinkAbandonedSendIsFinishedFirst(t *testing.T) {
	la, lb, wa, _ := abandonPair(t)
	wa.drop.Store(true)
	if err := la.Send(shortCtx(t, 50*time.Millisecond), []byte("first")); err == nil {
		t.Fatal("first send succeeded without an ack")
	}
	wa.drop.Store(false)
	if err := la.Send(shortCtx(t, 2*time.Second), []byte("second")); err != nil {
		t.Fatal(err)
	}
	expect(t, lb, "first", "second")
}

// A multi-frame message abandoned part-way arrives whole, before the next one.
func TestMessagePipeAbandonedMessageIsFinishedFirst(t *testing.T) {
	la, lb, wa, _ := abandonPair(t)
	pa, pb := NewMessagePipe(la, 4), NewMessagePipe(lb, 4)
	wa.drop.Store(true)
	if err := pa.SendMessage(shortCtx(t, 50*time.Millisecond), []byte("a long first message")); err == nil {
		t.Fatal("first send succeeded without an ack")
	}
	wa.drop.Store(false)
	if err := pa.SendMessage(shortCtx(t, 2*time.Second), []byte("then the second")); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"a long first message", "then the second"} {
		got, err := pb.ReceiveMessage(shortCtx(t, 2*time.Second))
		if err != nil || string(got) != want {
			t.Fatalf("receive = %q, %v; want %q", got, err, want)
		}
	}
}

// SendBatchOrClose closes the link rather than let the message arrive later,
// but only once something was written.
func TestLinkSendBatchOrClose(t *testing.T) {
	la, _, wa, _ := abandonPair(t)
	done, cancel := context.WithCancel(context.Background())
	cancel()
	err := la.SendBatchOrClose(done, [][]byte{[]byte("unwritten")})
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrSendAbandoned) || wa.writes.Load() != 0 {
		t.Fatalf("send with a done context = %v after %d writes", err, wa.writes.Load())
	}
	wa.drop.Store(true)
	err = la.SendBatchOrClose(shortCtx(t, 50*time.Millisecond), [][]byte{[]byte("command")})
	if !errors.Is(err, ErrSendAbandoned) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("abandoned send = %v", err)
	}
	wa.drop.Store(false)
	writes := wa.writes.Load()
	err = la.Send(shortCtx(t, time.Second), []byte("more"))
	if err == nil || errors.Is(err, ErrSendAbandoned) || wa.writes.Load() != writes {
		t.Fatalf("send on the closed link = %v after %d more writes", err, wa.writes.Load()-writes)
	}
}

// stuckWriter blocks every write until its context is done.
type stuckWriter struct{ Transport }

func (stuckWriter) WriteFrame(ctx context.Context, _ []byte) error {
	<-ctx.Done()
	return ctx.Err()
}

// A write that hangs ends with the caller's context.
func TestLinkWriteHonoursCallerContext(t *testing.T) {
	a, _, closeFn := NewLoopback(FaultConfig{})
	defer closeFn()
	l := NewLink(stuckWriter{a}, LinkOptions{})
	defer l.Close()
	done := make(chan error, 1)
	go func() { done <- l.Send(shortCtx(t, 50*time.Millisecond), []byte("x")) }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("send = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the write ignored the caller's context")
	}
}

// A command whose ack is lost may have reached the helper: the error says so,
// the session ends, and nothing (not even the goodbye) is written after it.
func TestSessionUnconfirmedCommandEndsSession(t *testing.T) {
	la, lb, wa, wb := abandonPair(t)
	host, helper := NewMessagePipe(la, 64), NewMessagePipe(lb, 64)
	ctx := shortCtx(t, 5*time.Second)
	shook := make(chan error, 1)
	go func() {
		_, err := HelperHandshake(ctx, helper, Hello{})
		shook <- err
	}()
	s, err := HostConnect(ctx, host, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-shook; err != nil {
		t.Fatal(err)
	}
	wb.drop.Store(true)
	s.SendTimeout = 50 * time.Millisecond
	_, err = s.Call(ctx, ExecType, "once")
	var ns *NotSentError
	if !errors.As(err, &ns) || !ns.MaybeDelivered() {
		t.Fatalf("call = %v, want a maybe-delivered NotSentError", err)
	}
	wb.drop.Store(false)
	writes := wa.writes.Load()
	s.Close()
	if s.Alive() || wa.writes.Load() != writes {
		t.Fatalf("alive %v, %d frames written after the unconfirmed command", s.Alive(), wa.writes.Load()-writes)
	}
}
