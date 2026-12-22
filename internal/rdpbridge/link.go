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

	recvSeq uint32            // last in-order delivered seq; touched only by readLoop
	ahead   map[uint32][]byte // frames received past a gap, kept until it fills; readLoop only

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
	// BatchWait is how long SendBatch waits for the receiver's answer after the
	// last frame of a burst before it sends the unanswered frames again. It must
	// cover the receiver reading the last frame and returning its ack.
	BatchWait time.Duration
}

func (o LinkOptions) withDefaults() LinkOptions {
	if o.Retransmit <= 0 {
		o.Retransmit = 50 * time.Millisecond
	}
	if o.BatchWait <= 0 {
		o.BatchWait = 1500 * time.Millisecond
	}
	return o
}

// ErrSendTimeout is returned by Send when MaxRetries is exhausted.
var ErrSendTimeout = errors.New("rdpbridge: send timed out")

// retryableError marks a write failure that is not fatal: the carrier refused or
// lost this frame for now (for example the host would not type because the
// billboard lost focus), so the frame can simply be sent again.
type retryableError struct{ err error }

func (e retryableError) Error() string   { return e.err.Error() }
func (e retryableError) Unwrap() error   { return e.err }
func (e retryableError) Retryable() bool { return true }

// MarkRetryable wraps err so that Link.Send treats it like a lost frame and
// sends again, instead of failing the whole link.
func MarkRetryable(err error) error {
	if err == nil {
		return nil
	}
	return retryableError{err}
}

// IsRetryable reports whether err was marked with MarkRetryable.
func IsRetryable(err error) bool {
	var r interface{ Retryable() bool }
	return errors.As(err, &r) && r.Retryable()
}

// retryBackoff is how long Send waits before sending again after a retryable
// write failure.
const retryBackoff = 300 * time.Millisecond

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
	fr := Frame{Ver: frameVersion, Flags: flagData | flagPoll, Seq: seq, Payload: body}
	attempts := 0
	for {
		if err := l.writeFrame(fr); err != nil {
			if !IsRetryable(err) {
				return err
			}
			// The carrier refused the frame for now. Like a lost frame, it is sent
			// again; a half-typed line was discarded by the receiver (bad checksum).
			attempts++
			if l.opt.MaxRetries > 0 && attempts >= l.opt.MaxRetries {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-l.ctx.Done():
				return l.closedErr()
			case <-time.After(retryBackoff):
			}
			continue
		}
		acked, err := l.waitAck(ctx, seq)
		if err != nil {
			return err
		}
		if acked {
			l.sendSeq = seq
			return nil
		}
		Stats.Inc("link.tx.resend", 1)
		attempts++
		if l.opt.MaxRetries > 0 && attempts >= l.opt.MaxRetries {
			return ErrSendTimeout
		}
	}
}

// SendBatch delivers several messages in order as one burst, like UDP with a
// repair step: every frame is written at once with no wait between them, only
// the last asks for an answer, and the receiver replies with how far it got. The
// sender then writes again only the frames after that point. On the optical link
// this replaces one typed acknowledgement per frame with one per burst.
func (l *Link) SendBatch(ctx context.Context, payloads [][]byte) error {
	if len(payloads) == 0 {
		return nil
	}
	l.sendMu.Lock()
	defer l.sendMu.Unlock()
	if err := l.ctx.Err(); err != nil {
		return l.closedErr()
	}
	base := l.sendSeq
	n := len(payloads)
	frames := make([]Frame, n)
	for i, p := range payloads {
		seq := base + 1 + uint32(i)
		body := p
		if l.sealer != nil {
			body = l.sealer.Seal(seq, p)
		}
		if len(body) > MaxPayload {
			return errors.New("rdpbridge: payload exceeds MaxPayload")
		}
		frames[i] = Frame{Ver: frameVersion, Flags: flagData, Seq: seq, Payload: body}
	}
	last := base + uint32(n)
	from := 0
	attempts := 0
	for {
		for i := from; i < n; i++ {
			fr := frames[i]
			if i == n-1 {
				fr.Flags |= flagPoll
			}
			for {
				err := l.writeFrame(fr)
				if err == nil {
					break
				}
				if !IsRetryable(err) {
					return err
				}
				attempts++
				if l.opt.MaxRetries > 0 && attempts >= l.opt.MaxRetries {
					return err
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-l.ctx.Done():
					return l.closedErr()
				case <-time.After(retryBackoff):
				}
			}
		}
		before := atomic.LoadUint32(&l.lastAck)
		if before < base {
			before = base
		}
		ack, err := l.waitProgress(ctx, before, last)
		if err != nil {
			return err
		}
		if ack >= last {
			l.sendSeq = last
			return nil
		}
		// Partial or no answer: write again from the first frame not acknowledged.
		Stats.Inc("link.tx.resend", int64(n-from))
		if ack > base {
			from = int(ack - base)
		}
		attempts++
		if l.opt.MaxRetries > 0 && attempts >= l.opt.MaxRetries {
			return ErrSendTimeout
		}
	}
}

// waitProgress waits until the peer's cumulative ack passes before, reaches
// last, or BatchWait runs out. It returns the highest ack seen.
func (l *Link) waitProgress(ctx context.Context, before, last uint32) (uint32, error) {
	timer := time.NewTimer(l.opt.BatchWait)
	defer timer.Stop()
	for {
		if a := atomic.LoadUint32(&l.lastAck); a >= last || a > before {
			return a, nil
		}
		select {
		case <-l.ackNotify:
		case <-timer.C:
			return atomic.LoadUint32(&l.lastAck), nil
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-l.ctx.Done():
			return 0, l.closedErr()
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
			Stats.Inc("link.rx.bad", 1)
			continue // damaged or foreign: drop, sender will retransmit
		}
		if f.Ack != 0 {
			l.observeAck(f.Ack)
		}
		if !f.isData() {
			continue
		}
		switch {
		case f.Seq <= l.recvSeq:
			Stats.Inc("link.rx.dup", 1)
		case f.Seq > l.recvSeq+1:
			Stats.Inc("link.rx.ahead", 1)
		default:
			Stats.Inc("link.rx.data", 1)
		}
		if f.Seq > l.recvSeq && f.Seq <= l.recvSeq+maxAhead {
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
			if f.Seq == l.recvSeq+1 {
				if !l.deliver(f.Seq, payload) {
					return
				}
				// A frame that arrived early may now be next in line.
				for {
					p, ok := l.ahead[l.recvSeq+1]
					if !ok {
						break
					}
					delete(l.ahead, l.recvSeq+1)
					if !l.deliver(l.recvSeq+1, p) {
						return
					}
				}
			} else {
				// Past a gap: keep it, so the sender's repair need not carry it again.
				if l.ahead == nil {
					l.ahead = map[uint32][]byte{}
				}
				l.ahead[f.Seq] = payload
			}
		}
		// Answer only when asked: the last frame of a burst carries the poll flag.
		// The reply is the cumulative ack of the last in-order frame, which also
		// tells the sender where to resume after a gap or a duplicate.
		if f.Flags&flagPoll != 0 {
			_ = l.writeFrame(Frame{Ver: frameVersion, Ack: l.recvSeq})
		}
	}
}

// maxAhead is how many frames past a gap the receiver keeps.
const maxAhead = 4096

// deliver hands one in-order payload to Receive and advances recvSeq. It
// reports false when the link closed.
func (l *Link) deliver(seq uint32, payload []byte) bool {
	l.recvSeq = seq
	select {
	case l.inbox <- payload:
		return true
	case <-l.ctx.Done():
		return false
	}
}

func (l *Link) writeFrame(f Frame) error {
	if f.isData() {
		Stats.Inc("link.tx.data", 1)
	} else {
		Stats.Inc("link.tx.ack", 1)
	}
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
