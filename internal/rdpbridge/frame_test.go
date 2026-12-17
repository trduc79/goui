package rdpbridge

import (
	"bytes"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	cases := []Frame{
		{Ver: frameVersion, Flags: flagData, Seq: 1, Payload: []byte("hello")},
		{Ver: frameVersion, Flags: flagData, Seq: 65535, Ack: 7, Payload: bytes.Repeat([]byte{0xAB}, 4096)},
		{Ver: frameVersion, Flags: flagData, Seq: 2, Payload: nil}, // empty data payload
		{Ver: frameVersion, Seq: 0, Ack: 42},                       // pure ack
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

	if _, err := decodeFrame(good[:headerLen+trailerLen-1]); err != ErrShortFrame {
		t.Fatalf("short: got %v", err)
	}

	badMagic := append([]byte(nil), good...)
	badMagic[0] = 'X'
	if _, err := decodeFrame(badMagic); err != ErrBadMagic {
		t.Fatalf("magic: got %v", err)
	}

	badVer := append([]byte(nil), good...)
	badVer[2] = 99
	if _, err := decodeFrame(badVer); err != ErrBadVersion {
		t.Fatalf("version: got %v", err)
	}

	// A single bit flip anywhere in the payload must be caught by the CRC.
	corrupt := append([]byte(nil), good...)
	corrupt[headerLen+2] ^= 0x10
	if _, err := decodeFrame(corrupt); err != ErrBadCRC {
		t.Fatalf("crc: got %v", err)
	}

	// Truncating the payload (length field now disagrees) is a length error.
	shortLen := append([]byte(nil), good...)
	shortLen = shortLen[:len(shortLen)-1]
	if _, err := decodeFrame(shortLen); err != ErrBadLength {
		t.Fatalf("length: got %v", err)
	}
}
