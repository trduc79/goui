package rdpbridge

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
)

// Frame is the link-layer PDU. It is deliberately tiny, because on the optical
// link every byte the host sends is typed as 1.6 characters and every byte the
// helper sends takes room in a small code. A frame is a flag byte, the fields
// the flags announce, the payload (already compact and, when a Sealer is set,
// encrypted) and a 3-byte check so the lossy screen/keyboard carriers can detect
// damage before anything tries to decrypt or parse it.
//
// Wire layout:
//
//	0  tag     uint8   high nibble 0xB (marks this format), low nibble = flags:
//	                   bit0 data payload follows, bit1 poll (answer now),
//	                   bit2 an ack field follows
//	1  seq     uvarint (only when bit0: the sender's frame number; also the AEAD nonce input)
//	.. ack     uvarint (only when bit2: cumulative ack of the peer's last in-order frame)
//	.. payload [rest]  (only when bit0; its length is what is left before the check)
//	.. check   3 bytes (low 24 bits of the IEEE CRC32 over everything before, big-endian)
//
// A pure acknowledgement is therefore 5-6 bytes, and a data frame adds 5-7 bytes
// to its payload.
type Frame struct {
	Ver     uint8 // always frameVersion; kept so callers read the same
	Flags   frameFlag
	Seq     uint32
	Ack     uint32
	Payload []byte
}

type frameFlag uint8

const (
	flagData frameFlag = 1 << 0 // frame carries a delivered message payload
	// flagPoll asks the receiver to answer with a cumulative ack now. A sender
	// bursting several frames sets it on the last one only, so the receiver
	// stays quiet until the burst ends and then reports how far it got.
	flagPoll frameFlag = 1 << 1
	// flagAck marks a frame that carries an ack field. encodeFrame sets it
	// whenever Ack is not zero; decodeFrame strips it from Flags.
	flagAck frameFlag = 1 << 2

	frameVersion = 2
	frameTag     = 0xB0
	checkLen     = 3

	// frameOverhead is the most a frame adds to its payload: tag, a 4-byte seq
	// varint and the check. Used to size chunks to a code.
	frameOverhead = 1 + 4 + checkLen

	// MaxPayload is the largest payload a single frame can carry. Larger
	// messages are chunked by a higher layer.
	MaxPayload = 1<<16 - 1
)

// Frame encode/decode errors. All decode errors mean "drop this frame"; the
// link layer recovers by retransmission.
var (
	ErrShortFrame = errors.New("rdpbridge: frame shorter than tag+check")
	ErrBadMagic   = errors.New("rdpbridge: bad frame tag")
	ErrBadVersion = errors.New("rdpbridge: unsupported frame version")
	ErrBadLength  = errors.New("rdpbridge: frame length mismatch")
	ErrBadCRC     = errors.New("rdpbridge: frame check mismatch")
)

func (f Frame) isData() bool { return f.Flags&flagData != 0 }

func checkOf(b []byte) [checkLen]byte {
	c := crc32.ChecksumIEEE(b)
	return [checkLen]byte{byte(c >> 16), byte(c >> 8), byte(c)}
}

// encodeFrame serializes a frame including its trailing check.
func encodeFrame(f Frame) []byte {
	flags := f.Flags &^ flagAck
	if f.Ack != 0 {
		flags |= flagAck
	}
	b := make([]byte, 0, 1+2*binary.MaxVarintLen32+len(f.Payload)+checkLen)
	b = append(b, frameTag|byte(flags&0x0F))
	if f.isData() {
		b = binary.AppendUvarint(b, uint64(f.Seq))
	}
	if flags&flagAck != 0 {
		b = binary.AppendUvarint(b, uint64(f.Ack))
	}
	if f.isData() {
		b = append(b, f.Payload...)
	}
	c := checkOf(b)
	return append(b, c[:]...)
}

// decodeFrame parses and verifies a frame. A non-nil error means the bytes are
// damaged or foreign and must be discarded.
func decodeFrame(b []byte) (Frame, error) {
	if len(b) < 1+checkLen {
		return Frame{}, ErrShortFrame
	}
	if b[0]&0xF0 != frameTag {
		return Frame{}, ErrBadMagic
	}
	body, tail := b[:len(b)-checkLen], b[len(b)-checkLen:]
	if want := checkOf(body); want[0] != tail[0] || want[1] != tail[1] || want[2] != tail[2] {
		return Frame{}, ErrBadCRC
	}
	flags := frameFlag(b[0] & 0x0F)
	f := Frame{Ver: frameVersion, Flags: flags &^ flagAck}
	rest := body[1:]
	if flags&flagData != 0 {
		v, n := binary.Uvarint(rest)
		if n <= 0 || v > 1<<32-1 {
			return Frame{}, ErrBadLength
		}
		f.Seq = uint32(v)
		rest = rest[n:]
	}
	if flags&flagAck != 0 {
		v, n := binary.Uvarint(rest)
		if n <= 0 || v > 1<<32-1 {
			return Frame{}, ErrBadLength
		}
		f.Ack = uint32(v)
		rest = rest[n:]
	}
	if flags&flagData != 0 {
		if len(rest) > 0 {
			f.Payload = append([]byte(nil), rest...)
		}
	} else if len(rest) != 0 {
		return Frame{}, ErrBadLength
	}
	return f, nil
}
