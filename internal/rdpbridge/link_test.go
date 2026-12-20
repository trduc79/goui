package rdpbridge

import (
	"bytes"
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

// lossyFaults is a deliberately hostile but convergent impairment profile used
// across the link tests. The fixed seed makes which frames are hit repeatable.
func lossyFaults(seed int64) FaultConfig {
	return FaultConfig{Loss: 0.25, Dup: 0.15, Corrupt: 0.10, Jitter: 2 * time.Millisecond, Seed: seed}
}

func newPair(t *testing.T, f FaultConfig, sa, sb Sealer) (la, lb *Link, stop func()) {
	t.Helper()
	a, b, closeFn := NewLoopback(f)
	la = NewLink(a, LinkOptions{Retransmit: 5 * time.Millisecond, BatchWait: 40 * time.Millisecond, Sealer: sa})
	lb = NewLink(b, LinkOptions{Retransmit: 5 * time.Millisecond, BatchWait: 40 * time.Millisecond, Sealer: sb})
	return la, lb, func() {
		la.Close()
		lb.Close()
		closeFn()
	}
}

// TestLinkReliableInOrderOverLossyChannel is the core milestone-1 guarantee:
// every message arrives exactly once and in order despite loss, duplication,
// corruption and reordering.
func TestLinkReliableInOrderOverLossyChannel(t *testing.T) {
	la, lb, stop := newPair(t, lossyFaults(1), nil, nil)
	defer stop()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	const n = 50
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < n; i++ {
			if err := la.Send(ctx, []byte(fmt.Sprintf("msg-%03d", i))); err != nil {
				t.Errorf("send %d: %v", i, err)
				return
			}
		}
	}()

	for i := 0; i < n; i++ {
		got, err := lb.Receive(ctx)
		if err != nil {
			t.Fatalf("receive %d: %v", i, err)
		}
		if want := fmt.Sprintf("msg-%03d", i); string(got) != want {
			t.Fatalf("out of order at %d: got %q want %q", i, got, want)
		}
	}
	wg.Wait()
}

// TestLinkBidirectional runs traffic both ways at once over the lossy channel.
func TestLinkBidirectional(t *testing.T) {
	la, lb, stop := newPair(t, lossyFaults(2), nil, nil)
	defer stop()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	const n = 30
	var wg sync.WaitGroup
	wg.Add(2)
	send := func(l *Link, tag string) {
		defer wg.Done()
		for i := 0; i < n; i++ {
			if err := l.Send(ctx, []byte(fmt.Sprintf("%s-%03d", tag, i))); err != nil {
				t.Errorf("%s send %d: %v", tag, i, err)
				return
			}
		}
	}
	go send(la, "a")
	go send(lb, "b")

	recv := func(l *Link, tag string) {
		for i := 0; i < n; i++ {
			got, err := l.Receive(ctx)
			if err != nil {
				t.Errorf("%s receive %d: %v", tag, i, err)
				return
			}
			if want := fmt.Sprintf("%s-%03d", tag, i); string(got) != want {
				t.Errorf("%s out of order: got %q want %q", tag, got, want)
				return
			}
		}
	}
	recv(lb, "a") // a's messages arrive at lb
	recv(la, "b") // b's messages arrive at la
	wg.Wait()
}

// TestLinkEncryptedCompactEndToEnd exercises the full stack the user asked for:
// a compact, encrypted message surviving a hostile carrier.
func TestLinkEncryptedCompactEndToEnd(t *testing.T) {
	host, err := NewAESGCM(testKey(), 0, 1, 12) // 12-byte tag: smaller wire
	if err != nil {
		t.Fatal(err)
	}
	helper, err := NewAESGCM(testKey(), 1, 0, 12)
	if err != nil {
		t.Fatal(err)
	}
	la, lb, stop := newPair(t, lossyFaults(3), host, helper)
	defer stop()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	sent := make([]Exec, 25)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range sent {
			sent[i] = Exec{ID: uint32(i + 1), Op: ExecReadFile, Arg: fmt.Sprintf(`C:\logs\run-%02d.log`, i)}
			if err := la.Send(ctx, Pack(sent[i].Encode())); err != nil {
				t.Errorf("send %d: %v", i, err)
				return
			}
		}
	}()

	for i := range sent {
		raw, err := lb.Receive(ctx)
		if err != nil {
			t.Fatalf("receive %d: %v", i, err)
		}
		msg, err := Unpack(raw)
		if err != nil {
			t.Fatalf("unpack %d: %v", i, err)
		}
		got, err := DecodeExec(msg)
		if err != nil {
			t.Fatalf("decode %d: %v", i, err)
		}
		if got != sent[i] {
			t.Fatalf("mismatch at %d: %+v vs %+v", i, got, sent[i])
		}
	}
	wg.Wait()
}

// TestLinkWrongKeyRejected confirms AEAD failures drop frames rather than
// deliver garbage: a helper with the wrong key receives nothing.
func TestLinkWrongKeyRejected(t *testing.T) {
	host, _ := NewAESGCM(bytes.Repeat([]byte{1}, 32), 0, 1, 16)
	helper, _ := NewAESGCM(bytes.Repeat([]byte{2}, 32), 1, 0, 16) // different key
	la, lb, stop := newPair(t, FaultConfig{}, host, helper)
	defer stop()

	sendCtx, cancelS := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancelS()
	// Send will keep retransmitting forever (never acked), so run it detached.
	go la.Send(sendCtx, []byte("secret"))

	recvCtx, cancelR := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancelR()
	if _, err := lb.Receive(recvCtx); err != context.DeadlineExceeded {
		t.Fatalf("expected no delivery under wrong key, got %v", err)
	}
}

func TestLinkCloseUnblocksReceive(t *testing.T) {
	la, _, stop := newPair(t, FaultConfig{}, nil, nil)
	defer stop()
	go func() {
		time.Sleep(10 * time.Millisecond)
		la.Close()
	}()
	if _, err := la.Receive(context.Background()); err != ErrClosed {
		t.Fatalf("expected ErrClosed, got %v", err)
	}
}

// flakyWriter refuses the first few frames with a retryable error, as a host
// does when it will not type because the billboard lost focus.
type flakyWriter struct {
	Transport
	mu    sync.Mutex
	fails int
}

func (w *flakyWriter) WriteFrame(ctx context.Context, frame []byte) error {
	w.mu.Lock()
	if w.fails > 0 {
		w.fails--
		w.mu.Unlock()
		return MarkRetryable(fmt.Errorf("typing refused"))
	}
	w.mu.Unlock()
	return w.Transport.WriteFrame(ctx, frame)
}

// A retryable write failure must not kill Send: the frame is sent again, like a
// lost frame, and the message still arrives once.
func TestLinkSendRetriesRetryableWriteFailure(t *testing.T) {
	a, b, closeFn := NewLoopback(FaultConfig{})
	defer closeFn()
	la := NewLink(&flakyWriter{Transport: a, fails: 2}, LinkOptions{Retransmit: 5 * time.Millisecond})
	lb := NewLink(b, LinkOptions{Retransmit: 5 * time.Millisecond})
	defer la.Close()
	defer lb.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sent := make(chan error, 1)
	go func() { sent <- la.Send(ctx, []byte("hello")) }()
	got, err := lb.Receive(ctx)
	if err != nil || string(got) != "hello" {
		t.Fatalf("receive = %q, %v", got, err)
	}
	if err := <-sent; err != nil {
		t.Fatalf("send: %v", err)
	}
}

// A write failure that is not marked retryable still fails the send at once.
func TestLinkSendFailsOnFatalWriteError(t *testing.T) {
	a, _, closeFn := NewLoopback(FaultConfig{})
	defer closeFn()
	la := NewLink(&fatalWriter{Transport: a}, LinkOptions{Retransmit: 5 * time.Millisecond})
	defer la.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := la.Send(ctx, []byte("x")); err == nil || IsRetryable(err) {
		t.Fatalf("send err = %v, want a fatal error", err)
	}
}

type fatalWriter struct{ Transport }

func (fatalWriter) WriteFrame(context.Context, []byte) error { return fmt.Errorf("window gone") }

// TestLinkSendBatchOverLossyChannel: a burst arrives complete and in order even
// when frames are lost, duplicated or damaged; the sender repairs from the
// receiver's reply.
func TestLinkSendBatchOverLossyChannel(t *testing.T) {
	a, b, closeFn := NewLoopback(lossyFaults(7))
	la := NewLink(a, LinkOptions{Retransmit: 5 * time.Millisecond, BatchWait: 40 * time.Millisecond})
	lb := NewLink(b, LinkOptions{Retransmit: 5 * time.Millisecond, BatchWait: 40 * time.Millisecond})
	defer func() { la.Close(); lb.Close(); closeFn() }()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	const n = 40
	msgs := make([][]byte, n)
	for i := range msgs {
		msgs[i] = []byte(fmt.Sprintf("chunk-%03d", i))
	}
	errc := make(chan error, 1)
	go func() { errc <- la.SendBatch(ctx, msgs) }()
	for i := 0; i < n; i++ {
		got, err := lb.Receive(ctx)
		if err != nil {
			t.Fatalf("receive %d: %v", i, err)
		}
		if want := fmt.Sprintf("chunk-%03d", i); string(got) != want {
			t.Fatalf("at %d: got %q want %q", i, got, want)
		}
	}
	if err := <-errc; err != nil {
		t.Fatalf("SendBatch: %v", err)
	}
}

// countingTransport counts the frames a link writes.
type countingTransport struct {
	Transport
	mu     sync.Mutex
	writes int
}

func (c *countingTransport) WriteFrame(ctx context.Context, f []byte) error {
	c.mu.Lock()
	c.writes++
	c.mu.Unlock()
	return c.Transport.WriteFrame(ctx, f)
}

func (c *countingTransport) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.writes
}

// TestLinkSendBatchAnswersOnce: on a clean channel the receiver sends exactly
// one reply for a whole burst, not one per frame.
func TestLinkSendBatchAnswersOnce(t *testing.T) {
	a, b, closeFn := NewLoopback(FaultConfig{})
	rb := &countingTransport{Transport: b}
	la := NewLink(a, LinkOptions{})
	lb := NewLink(rb, LinkOptions{})
	defer func() { la.Close(); lb.Close(); closeFn() }()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	msgs := make([][]byte, 12)
	for i := range msgs {
		msgs[i] = []byte{byte(i)}
	}
	if err := la.SendBatch(ctx, msgs); err != nil {
		t.Fatal(err)
	}
	for i := range msgs {
		got, err := lb.Receive(ctx)
		if err != nil || len(got) != 1 || got[0] != byte(i) {
			t.Fatalf("message %d: %v %v", i, got, err)
		}
	}
	if w := rb.count(); w != 1 {
		t.Fatalf("receiver wrote %d frames for one burst, want 1", w)
	}
}
