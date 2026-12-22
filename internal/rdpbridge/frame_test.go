package rdpbridge

import (
	"bytes"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	cases := []Frame{
		{Ver: frameVersion, Flags: flagData, Seq: 1, Payload: []byte("hello")},
		{Ver: frameVersion, Flags: flagData, Seq: 65535, Ack: 7, Payload: bytes.Repeat([]byte{0xAB}, 4096)},
		{Ver: frameVersion, Flags: flagData, Seq: 2, Payload: nil},                                      // empty data payload
		{Ver: frameVersion, Seq: 0, Ack: 42},                                                            // pure ack
		{Ver: frameVersion},                                                                             // ack of nothing
		{Ver: frameVersion, Flags: flagData | flagPoll, Seq: 1 << 27, Ack: 1 << 20, Payload: []byte{1}}, // big numbers, piggybacked ack
	}
	for i, in := range cases {
		got, err := decodeFrame(encodeFrame(in))
		if err != nil {
			t.Fatalf("case %d decode: %v", i, err)
		}
		if got.Ver != in.Ver || got.Flags != in.Flags || got.Seq != in.Seq || got.Ack != in.Ack {
			t.Fatalf("case %d header mismatch: %+v vs %+v", i, got, in)
		}
		if !bytes.Equal(got.Payload, in.Payload) {
			t.Fatalf("case %d payload mismatch", i)
		}
		if got.isData() != in.isData() {
			t.Fatalf("case %d isData mismatch", i)
		}
	}
}

func TestFrameDecodeErrors(t *testing.T) {
	good := encodeFrame(Frame{Ver: frameVersion, Flags: flagData, Seq: 3, Payload: []byte("payload")})

	if _, err := decodeFrame(good[:checkLen]); err != ErrShortFrame {
		t.Fatalf("short: got %v", err)
	}

	badMagic := append([]byte(nil), good...)
	badMagic[0] = 'G'
	if _, err := decodeFrame(badMagic); err != ErrBadMagic {
		t.Fatalf("magic: got %v", err)
	}

	// A single bit flip anywhere in the payload must be caught by the CRC.
	corrupt := append([]byte(nil), good...)
	corrupt[3] ^= 0x10
	if _, err := decodeFrame(corrupt); err != ErrBadCRC {
		t.Fatalf("crc: got %v", err)
	}

	// A cut-off frame fails its check.
	shortLen := append([]byte(nil), good...)
	shortLen = shortLen[:len(shortLen)-1]
	if _, err := decodeFrame(shortLen); err != ErrBadCRC {
		t.Fatalf("truncated: got %v", err)
	}

	// An ack frame must not carry anything after its fields.
	ack := encodeFrame(Frame{Ack: 5})
	if len(ack) != 1+1+checkLen {
		t.Fatalf("ack frame is %d bytes, want %d", len(ack), 1+1+checkLen)
	}
}
