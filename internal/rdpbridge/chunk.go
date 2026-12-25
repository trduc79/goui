package rdpbridge

import (
	"context"
	"encoding/binary"
	"errors"
	"sync"

	"goui/internal/visualcode"
)

// MessagePipe layers chunking over a Link so a logical message larger than one
// carrier frame still gets through - the case that matters for the optical
// carrier, where a frame must fit one ~100-byte GVC code. A message is split
// into chunks, each prefixed with (total, index) varints; because the Link
// delivers reliably and in order, the far side reassembles by simple arrival
// with an index guard.
//
// SendMessage is safe to call from multiple goroutines (a per-message lock keeps
// one message's chunks contiguous). ReceiveMessage is single-consumer, mirroring
// Link.Receive.
type MessagePipe struct {
	link *Link
	max  int

	sendMu sync.Mutex

	// reassembly state, owned by the single ReceiveMessage caller
	rbuf []byte
	rexp int // next expected chunk index, or -1 between messages
	rtot int
}

// NewMessagePipe wraps link, splitting messages into chunks of at most maxChunk
// payload bytes. Use OpticalMaxChunk to size maxChunk for a GVC-bounded link.
func NewMessagePipe(link *Link, maxChunk int) *MessagePipe {
	if maxChunk < 1 {
		maxChunk = 1
	}
	return &MessagePipe{link: link, max: maxChunk, rexp: -1}
}

var (
	errBadChunk = errors.New("rdpbridge: malformed chunk header")
	errChunkSeq = errors.New("rdpbridge: chunk out of sequence")
)

// SendMessage splits msg into chunks and sends them in order. It blocks until
// the last chunk is acknowledged. An abandoned message may still be delivered
// later, ahead of the next one.
func (m *MessagePipe) SendMessage(ctx context.Context, msg []byte) error {
	return m.send(ctx, msg, m.link.SendBatch)
}

// SendMessageOrClose is SendMessage for a message that must not arrive after the
// caller has given up on it; see Link.SendBatchOrClose.
func (m *MessagePipe) SendMessageOrClose(ctx context.Context, msg []byte) error {
	return m.send(ctx, msg, m.link.SendBatchOrClose)
}

func (m *MessagePipe) send(ctx context.Context, msg []byte, batch func(context.Context, [][]byte) error) error {
	m.sendMu.Lock()
	defer m.sendMu.Unlock()

	total := (len(msg) + m.max - 1) / m.max
	if total == 0 {
		total = 1 // always send at least one (possibly empty) chunk
	}
	chunks := make([][]byte, 0, total)
	for idx := 0; idx < total; idx++ {
		start := idx * m.max
		end := start + m.max
		if end > len(msg) {
			end = len(msg)
		}
		var chunk []byte
		chunk = binary.AppendUvarint(chunk, uint64(total))
		chunk = binary.AppendUvarint(chunk, uint64(idx))
		chunk = append(chunk, msg[start:end]...)
		chunks = append(chunks, chunk)
	}
	return batch(ctx, chunks)
}

// ReceiveMessage returns the next fully reassembled message.
func (m *MessagePipe) ReceiveMessage(ctx context.Context) ([]byte, error) {
	for {
		b, err := m.link.Receive(ctx)
		if err != nil {
			return nil, err
		}
		total, n := binary.Uvarint(b)
		if n <= 0 {
			return nil, errBadChunk
		}
		b = b[n:]
		idx, n2 := binary.Uvarint(b)
		if n2 <= 0 {
			return nil, errBadChunk
		}
		data := b[n2:]

		if idx == 0 { // start of a new message
			m.rbuf = m.rbuf[:0]
			m.rtot = int(total)
			m.rexp = 0
		}
		if int(idx) != m.rexp || int(total) != m.rtot {
			// The Link guarantees order, so this only happens if a sender and
			// receiver disagree on framing; fail loudly rather than corrupt.
			return nil, errChunkSeq
		}
		m.rbuf = append(m.rbuf, data...)
		m.rexp++
		if m.rexp >= m.rtot {
			out := append([]byte(nil), m.rbuf...)
			m.rbuf = m.rbuf[:0]
			m.rexp = -1
			return out, nil
		}
	}
}

// OpticalMaxChunk is the largest chunk payload that still fits one GVC code on a
// screen-bounded link: the GVC capacity minus the Link frame overhead, the
// AEAD tag (when sealing), and a small reserve for the chunk header.
func OpticalMaxChunk(p visualcode.Params, sealer Sealer) int {
	overhead := 0
	if sealer != nil {
		overhead = sealer.Overhead()
	}
	const chunkHeaderReserve = 10
	m := p.CapacityBytes() - frameOverhead - overhead - chunkHeaderReserve
	if m < 1 {
		m = 1
	}
	return m
}
