package rdpbridge

import (
	"bytes"
	"testing"
)

func testKey() []byte { return bytes.Repeat([]byte{0x24}, 32) } // AES-256

func TestAESGCMRoundTrip(t *testing.T) {
	send, err := NewAESGCM(testKey(), 0, 1, 16)
	if err != nil {
		t.Fatal(err)
	}
	recv, err := NewAESGCM(testKey(), 1, 0, 16) // peer: mirrored directions
	if err != nil {
		t.Fatal(err)
	}
	pt := []byte("exec read_file C:\\logs\\deploy.log")
	ct := send.Seal(7, pt)
	if bytes.Contains(ct, pt) {
		t.Fatal("ciphertext leaks plaintext")
	}
	got, err := recv.Open(7, ct)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if !bytes.Equal(got, pt) {
		t.Fatalf("roundtrip mismatch")
	}
}

func TestAESGCMRejectsTamperAndWrongSeq(t *testing.T) {
	send, _ := NewAESGCM(testKey(), 0, 1, 16)
	recv, _ := NewAESGCM(testKey(), 1, 0, 16)
	ct := send.Seal(5, []byte("sensitive"))

	bad := append([]byte(nil), ct...)
	bad[0] ^= 0x80
	if _, err := recv.Open(5, bad); err == nil {
		t.Fatal("tampered ciphertext accepted")
	}
	// seq is authenticated as associated data, so opening under the wrong seq
	// (a replay to a different frame) must fail.
	if _, err := recv.Open(6, ct); err == nil {
		t.Fatal("replay under wrong seq accepted")
	}
}

func TestAESGCMRetransmitIsDeterministic(t *testing.T) {
	send, _ := NewAESGCM(testKey(), 0, 1, 16)
	pt := []byte("same frame, resent")
	// A Link retransmit re-seals the same (seq, plaintext); the bytes must be
	// identical so nonce reuse is harmless.
	if !bytes.Equal(send.Seal(9, pt), send.Seal(9, pt)) {
		t.Fatal("reseal not deterministic")
	}
}

func TestAESGCMTagSize(t *testing.T) {
	s16, _ := NewAESGCM(testKey(), 0, 1, 16)
	s12, _ := NewAESGCM(testKey(), 0, 1, 12)
	if s16.Overhead() != 16 || s12.Overhead() != 12 {
		t.Fatalf("overhead: %d / %d", s16.Overhead(), s12.Overhead())
	}
	if _, err := NewAESGCM(testKey(), 0, 0, 16); err == nil {
		t.Fatal("same send/recv dir should be rejected")
	}
}
