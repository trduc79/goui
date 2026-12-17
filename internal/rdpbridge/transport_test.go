package rdpbridge

import (
	"context"
	"testing"
	"time"
)

func TestLoopbackCleanInOrder(t *testing.T) {
	a, b, closeFn := NewLoopback(FaultConfig{})
	defer closeFn()
	ctx := context.Background()

	for i := 0; i < 20; i++ {
		if err := a.WriteFrame(ctx, []byte{byte(i)}); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	for i := 0; i < 20; i++ {
		got, err := b.ReadFrame(ctx)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if got[0] != byte(i) {
			t.Fatalf("out of order: got %d want %d", got[0], i)
		}
	}
}

func TestLoopbackTotalLoss(t *testing.T) {
	a, b, closeFn := NewLoopback(FaultConfig{Loss: 1})
	defer closeFn()

	if err := a.WriteFrame(context.Background(), []byte("x")); err != nil {
		t.Fatalf("write: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := b.ReadFrame(ctx); err != context.DeadlineExceeded {
		t.Fatalf("expected nothing delivered, got %v", err)
	}
}

func TestLoopbackCloseUnblocksRead(t *testing.T) {
	a, _, closeFn := NewLoopback(FaultConfig{})
	go func() {
		time.Sleep(10 * time.Millisecond)
		closeFn()
	}()
	if _, err := a.ReadFrame(context.Background()); err != ErrClosed {
		t.Fatalf("expected ErrClosed, got %v", err)
	}
}
