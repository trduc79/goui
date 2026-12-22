package rdpbridge

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

func TestKnockRoundTrip(t *testing.T) {
	id, err := NewConnID()
	if err != nil {
		t.Fatal(err)
	}
	k, ok := parseKnock(EncodeKnock(id))
	if !ok || !bytes.Equal(k.ConnID, id) {
		t.Fatalf("knock did not round-trip: ok=%v", ok)
	}
	if _, ok := parseKnock("MFRGGZDF"); ok {
		t.Fatal("a base32 frame line must not parse as a knock")
	}
	if _, ok := parseKnock("K not-base32!"); ok {
		t.Fatal("a malformed knock must not parse")
	}
}

func TestLowercaseLinesDecode(t *testing.T) {
	// Background input can only send unshifted keys: everything arrives in
	// lower case and must mean the same thing.
	id, _ := NewConnID()
	upper := EncodeKnock(id)
	k, ok := parseKnock(strings.ToLower(upper))
	if !ok || !bytes.Equal(k.ConnID, id) {
		t.Fatalf("lowercase knock did not parse: ok=%v", ok)
	}
	payload := []byte("hello")
	b, err := decodeB32(strings.ToLower(b32.EncodeToString(payload)))
	if err != nil || !bytes.Equal(b, payload) {
		t.Fatalf("lowercase frame line = %q, %v", b, err)
	}
}

func TestSessionKeyDiffersPerConnection(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	a := SessionKey(key, []byte("connection-a-----"))
	b := SessionKey(key, []byte("connection-b-----"))
	if len(a) != 32 || bytes.Equal(a, b) || bytes.Equal(a, key) {
		t.Fatal("each connection must get its own 32-byte key")
	}
}

type fakeLines struct{ ch chan string }

func (f fakeLines) ReadLine(ctx context.Context) (string, error) {
	select {
	case l := <-f.ch:
		return l, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func TestHelperReaderReturnsKnock(t *testing.T) {
	id, _ := NewConnID()
	lines := fakeLines{ch: make(chan string, 2)}
	lines.ch <- EncodeKnock(id)
	tr := NewHelperTransport(nil, lines, OpticalOptions{})
	_, err := tr.ReadFrame(context.Background())
	k, ok := asKnock(err)
	if !ok || !bytes.Equal(k.ConnID, id) {
		t.Fatalf("helper reader did not report the knock: %v", err)
	}
	if errors.Is(err, context.Canceled) {
		t.Fatal("knock must not look like cancellation")
	}
}
