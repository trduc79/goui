package rdpbridge

import (
	"bytes"
	"context"
	"math/rand"
	"testing"
	"time"

	"goui/internal/visualcode"
)

func TestMessagePipeLoopback(t *testing.T) {
	la, lb, stop := newPair(t, lossyFaults(7), nil, nil)
	defer stop()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Tiny chunks force heavy fragmentation over a hostile channel.
	sender := NewMessagePipe(la, 8)
	receiver := NewMessagePipe(lb, 8)

	rng := rand.New(rand.NewSource(1))
	msgs := [][]byte{
		{},                  // empty
		[]byte("short"),     // single chunk
		randBytes(rng, 500), // many chunks
		randBytes(rng, 8),   // exactly one chunk
		randBytes(rng, 9),   // one chunk + 1 byte
	}

	errc := make(chan error, 1)
	go func() {
		for _, msg := range msgs {
			if err := sender.SendMessage(ctx, msg); err != nil {
				errc <- err
				return
			}
		}
		errc <- nil
	}()

	for i, want := range msgs {
		got, err := receiver.ReceiveMessage(ctx)
		if err != nil {
			t.Fatalf("receive %d: %v", i, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("message %d: got %d bytes want %d", i, len(got), len(want))
		}
	}
	if err := <-errc; err != nil {
		t.Fatalf("send: %v", err)
	}
}

// TestMessagePipeOptical proves a result far larger than one GVC code (the
// ~100-byte limit the optical transport otherwise refuses) survives end to end,
// encrypted, over the polled screen + typed keyboard.
func TestMessagePipeOptical(t *testing.T) {
	screen := &fakeScreen{}
	kb := &fakeKeyboard{ch: make(chan string, 1024)}
	opt := OpticalOptions{Poll: time.Millisecond, Dwell: 6 * time.Millisecond}

	hostT := NewHostTransport(kb, screen, opt)
	helperT := NewHelperTransport(screen, kb, opt)

	hostKey, _ := NewAESGCM(testKey(), 0, 1, 12)
	helperKey, _ := NewAESGCM(testKey(), 1, 0, 12)
	hostLink := NewLink(hostT, LinkOptions{Retransmit: 15 * time.Millisecond, BatchWait: 150 * time.Millisecond, Sealer: hostKey})
	helperLink := NewLink(helperT, LinkOptions{Retransmit: 15 * time.Millisecond, BatchWait: 150 * time.Millisecond, Sealer: helperKey})
	defer hostLink.Close()
	defer helperLink.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	maxChunk := OpticalMaxChunk(visualcode.Default(), helperKey)
	if maxChunk < 20 {
		t.Fatalf("optical chunk too small: %d", maxChunk)
	}
	helperPipe := NewMessagePipe(helperLink, maxChunk)
	hostPipe := NewMessagePipe(hostLink, maxChunk)

	// A 300-byte result that does NOT compress (random bytes), so it stays well
	// over a single GVC frame after Pack.
	res := Result{ID: 9, OK: true, Data: randBytes(rand.New(rand.NewSource(3)), 300)}
	payload := Pack(res.Encode())
	if len(payload) <= visualcode.Default().CapacityBytes() {
		t.Fatalf("test payload %d not larger than one frame", len(payload))
	}

	errc := make(chan error, 1)
	go func() { errc <- helperPipe.SendMessage(ctx, payload) }()

	raw, err := hostPipe.ReceiveMessage(ctx)
	if err != nil {
		t.Fatalf("receive: %v", err)
	}
	if err := <-errc; err != nil {
		t.Fatalf("send: %v", err)
	}
	msg, err := Unpack(raw)
	if err != nil {
		t.Fatalf("unpack: %v", err)
	}
	got, err := DecodeResult(msg)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.ID != res.ID || got.OK != res.OK || !bytes.Equal(got.Data, res.Data) {
		t.Fatalf("result mismatch: %d bytes vs %d", len(got.Data), len(res.Data))
	}
}

func randBytes(rng *rand.Rand, n int) []byte {
	b := make([]byte, n)
	rng.Read(b)
	return b
}
