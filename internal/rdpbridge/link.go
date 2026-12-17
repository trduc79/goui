package rdpbridge

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

// Link turns an unreliable Transport into a reliable, ordered, deduplicated
// message pipe. It is stop-and-wait: one unacknowledged frame per direction at a
// time, retransmitted until the peer's cumulative ack catches up. That costs a
// round trip per message but keeps both ends in lockstep, which is the right
// trade for a low-rate control channel.
//
// When a Sealer is set, each payload is encrypted with the frame's seq as nonce
// input and the seq authenticated as associated data; the frame CRC still
// guards the ciphertext, so damaged frames are dropped before any decrypt.
type Link struct {
	t      Transport
	opt    LinkOptions
	sealer Sealer

	ctx    context.Context
	cancel context.CancelFunc

	writeMu sync.Mutex // serializes WriteFrame (data retransmits + acks)
	sendMu  sync.Mutex // one outstanding Send at a time (stop-and-wait)
	sendSeq uint32     // last acked outbound seq; guarded by sendMu

	recvSeq uint32 // last in-order delivered seq; touched only by readLoop

	lastAck   uint32 // highest ack seen; atomic
	ackNotify chan struct{}
	inbox     chan []byte

	errMu sync.Mutex
	err   error
}

// LinkOptions tunes retransmission.
type LinkOptions struct {
	Retransmit time.Duration // how long to wait for an ack before resending
	MaxRetries int           // 0 means retry until ctx cancel or link close
	Sealer     Sealer        // nil means payloads travel in cleartext
}

func (o LinkOptions) withDefaults() LinkOptions {
	if o.Retransmit <= 0 {
		o.Retransmit = 50 * time.Millisecond
	}
	return o
}

// ErrSendTimeout is returned by Send when MaxRetries is exhausted.
var ErrSendTimeout = errors.New("rdpbridge: send timed out")

// NewLink starts a link over t and launches its reader goroutine. Close stops it.
func NewLink(t Transport, opt LinkOptions) *Link {
	ctx, cancel := context.WithCancel(context.Background())
	l := &Link{
		t:         t,
		opt:       opt.withDefaults(),
		sealer:    opt.Sealer,
		ctx:       ctx,
		cancel:    cancel,
		ackNotify: make(chan struct{}, 1),
		inbox:     make(chan []byte, 256),
	}
	go l.readLoop()
	return l
}

// Close shuts the link down; in-flight and future Send/Receive calls return an
// error. It never closes the underlying transport.
func (l *Link) Close() error {
	l.cancel()
	return nil
}

// Err reports the first fatal transport error, if any.
func (l *Link) Err() error {
	l.errMu.Lock()
	defer l.errMu.Unlock()
	return l.err
}

// Send delivers one message reliably and in order. It blocks until the peer
// acknowledges it, ctx is done, or the link closes.
func (l *Link) Send(ctx context.Context, payload []byte) error {
	l.sendMu.Lock()
	defer l.sendMu.Unlock()
	if err := l.ctx.Err(); err != nil {
		return l.closedErr()
	}
	seq := l.sendSeq + 1
	body := payload
	if l.sealer != nil {
		body = l.sealer.Seal(seq, payload)
	}
	if len(body) > MaxPayload {
		return errors.New("rdpbridge: payload exceeds MaxPayload")
	}
	fr := Frame{Ver: frameVersion, Flags: flagData, Seq: seq, Payload: body}
	attempts := 0
	for {
		if err := l.writeFrame(fr); err != nil {
			return err
		}
		acked, err := l.waitAck(ctx, seq)
		if err != nil {
			return err
		}
		if acked {
			l.sendSeq = seq
			return nil
		}
		attempts++
		if l.opt.MaxRetries > 0 && attempts >= l.opt.MaxRetries {
			return ErrSendTimeout
		}
	}
}

// Receive returns the next delivered message payload (decrypted when a Sealer
// is set), or an error if ctx is done or the link closes while empty.
func (l *Link) Receive(ctx context.Context) ([]byte, error) {
	select {
	case b := <-l.inbox:
		return b, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-l.ctx.Done():
		select {
		case b := <-l.inbox: // drain anything already delivered
			return b, nil
		default:
			return nil, l.closedErr()
		}
	}
}

func (l *Link) waitAck(ctx context.Context, seq uint32) (bool, error) {
	timer := time.NewTimer(l.opt.Retransmit)
	defer timer.Stop()
	for {
		if atomic.LoadUint32(&l.lastAck) >= seq {
			return true, nil
		}
		select {
		case <-l.ackNotify:
			// re-check lastAck
		case <-timer.C:
			return false, nil
		case <-ctx.Done():
			return false, ctx.Err()
		case <-l.ctx.Done():
			return false, l.closedErr()
		}
	}
}

func (l *Link) readLoop() {
	for {
		b, err := l.t.ReadFrame(l.ctx)
		if err != nil {
			l.setErr(err)
			return
		}
		f, derr := decodeFrame(b)
		if derr != nil {
			continue // damaged or foreign: drop, sender will retransmit
		}
		if f.Ack != 0 {
			l.observeAck(f.Ack)
		}
		if !f.isData() {
			continue
		}
		if f.Seq == l.recvSeq+1 {
			payload := f.Payload
			if l.sealer != nil {
				pt, oerr := l.sealer.Open(f.Seq, f.Payload)
				if oerr != nil {
					// Authentication failed: do not deliver and do not ack,
					// so a merely-dropped frame still gets retransmitted while
					// a tampered one makes no progress.
					continue
				}
				payload = pt
			}
			l.recvSeq = f.Seq
			select {
			case l.inbox <- payload:
			case <-l.ctx.Done():
				return
			}
		}
		// Cumulative ack of the last in-order frame (also re-acks duplicates).
		_ = l.writeFrame(Frame{Ver: frameVersion, Ack: l.recvSeq})
	}
}

func (l *Link) writeFrame(f Frame) error {
	l.writeMu.Lock()
	defer l.writeMu.Unlock()
	return l.t.WriteFrame(l.ctx, encodeFrame(f))
}

func (l *Link) observeAck(a uint32) {
	for {
		old := atomic.LoadUint32(&l.lastAck)
		if a <= old {
			return
		}
		if atomic.CompareAndSwapUint32(&l.lastAck, old, a) {
			select {
			case l.ackNotify <- struct{}{}:
			default:
			}
			return
		}
	}
}

func (l *Link) setErr(err error) {
	l.errMu.Lock()
	if l.err == nil && err != nil && !errors.Is(err, context.Canceled) {
		l.err = err
	}
	l.errMu.Unlock()
	l.cancel()
}

func (l *Link) closedErr() error {
	if e := l.Err(); e != nil {
		return e
	}
	return ErrClosed
}
