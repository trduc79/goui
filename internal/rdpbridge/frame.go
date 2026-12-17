package rdpbridge

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
)

// Frame is the link-layer PDU. It is deliberately tiny: a fixed 14-byte header,
// an optional payload (already compact and, when a Sealer is set, encrypted),
// and a 4-byte CRC32 so the lossy screen/keyboard carriers can detect damage
// before anything tries to decrypt or parse it.
//
// Wire layout (big-endian):
//
//	0  magic   'G' 'B'
//	2  ver     uint8
//	3  flags   uint8   (bit0 = carries a data payload; else a pure ack)
//	4  seq     uint32  (sender's frame number; also the AEAD nonce input)
//	8  ack     uint32  (cumulative ack of the peer's last in-order frame)
//	12 len     uint16  (payload length)
//	14 payload [len]
//	.. crc32   uint32  (IEEE, over bytes 0 .. 14+len)
type Frame struct {
	Ver     uint8
	Flags   frameFlag
	Seq     uint32
	Ack     uint32
	Payload []byte
}

type frameFlag uint8

const (
	flagData frameFlag = 1 << 0 // frame carries a delivered message payload

	frameVersion = 1
	magic0       = 'G'
	magic1       = 'B'
	headerLen    = 14
	trailerLen   = 4

	// MaxPayload is the largest payload a single frame can carry. Larger
	// messages are chunked by a higher layer (milestone 3+).
	MaxPayload = 1<<16 - 1
)

// Frame encode/decode errors. All decode errors mean "drop this frame"; the
// link layer recovers by retransmission.
var (
	ErrShortFrame = errors.New("rdpbridge: frame shorter than header+crc")
	ErrBadMagic   = errors.New("rdpbridge: bad frame magic")
	ErrBadVersion = errors.New("rdpbridge: unsupported frame version")
	ErrBadLength  = errors.New("rdpbridge: frame length mismatch")
	ErrBadCRC     = errors.New("rdpbridge: frame crc mismatch")
)

func (f Frame) isData() bool { return f.Flags&flagData != 0 }

// encodeFrame serializes a frame including its trailing CRC32.
func encodeFrame(f Frame) []byte {
	n := headerLen + len(f.Payload) + trailerLen
	b := make([]byte, n)
	b[0] = magic0
	b[1] = magic1
	b[2] = f.Ver
	b[3] = byte(f.Flags)
	binary.BigEndian.PutUint32(b[4:], f.Seq)
	binary.BigEndian.PutUint32(b[8:], f.Ack)
	binary.BigEndian.PutUint16(b[12:], uint16(len(f.Payload)))
	copy(b[headerLen:], f.Payload)
	crc := crc32.ChecksumIEEE(b[:headerLen+len(f.Payload)])
	binary.BigEndian.PutUint32(b[headerLen+len(f.Payload):], crc)
	return b
}

// decodeFrame parses and verifies a frame. A non-nil error means the bytes are
// damaged or foreign and must be discarded.
func decodeFrame(b []byte) (Frame, error) {
	if len(b) < headerLen+trailerLen {
		return Frame{}, ErrShortFrame
	}
	if b[0] != magic0 || b[1] != magic1 {
		return Frame{}, ErrBadMagic
	}
	ver := b[2]
	if ver != frameVersion {
		return Frame{}, ErrBadVersion
	}
	plen := int(binary.BigEndian.Uint16(b[12:]))
	if len(b) != headerLen+plen+trailerLen {
		return Frame{}, ErrBadLength
	}
	want := binary.BigEndian.Uint32(b[headerLen+plen:])
	if got := crc32.ChecksumIEEE(b[:headerLen+plen]); got != want {
		return Frame{}, ErrBadCRC
	}
	f := Frame{
		Ver:   ver,
		Flags: frameFlag(b[3]),
		Seq:   binary.BigEndian.Uint32(b[4:]),
		Ack:   binary.BigEndian.Uint32(b[8:]),
	}
	if plen > 0 {
		f.Payload = append([]byte(nil), b[headerLen:headerLen+plen]...)
	}
	return f, nil
}
