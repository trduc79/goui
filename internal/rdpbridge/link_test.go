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
	la = NewLink(a, LinkOptions{Retransmit: 5 * time.Millisecond, Sealer: sa})
	lb = NewLink(b, LinkOptions{Retransmit: 5 * time.Millisecond, Sealer: sb})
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
