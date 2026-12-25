package rdpbridge

import (
	"context"
	"errors"
	"fmt"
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
// A sequence number that has been put on the wire belongs to that frame for
// good: the peer may already hold it, and it is the AEAD nonce. A send that is
// abandoned (context done, retries exhausted, failed write) after writing is
// therefore finished before anything new is sent, or, where delivering it later
// would be wrong (SendBatchOrClose), the link is closed.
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
	sendSeq uint32     // last outbound seq given to a written frame; guarded by sendMu
	pending []Frame    // written by an abandoned send and not acked yet; guarded by sendMu

	recvSeq uint32            // last in-order delivered seq; touched only by readLoop
	ahead   map[uint32][]byte // frames received past a gap, kept until it fills; readLoop only

	lastAck   uint32 // highest ack seen; atomic
	sentSeq   uint32 // highest seq handed to the transport; atomic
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

// ErrSendAbandoned marks a SendBatchOrClose that gave up after it had written a
// frame: the peer may or may not have received the message. The link is closed.
var ErrSendAbandoned = errors.New("rdpbridge: send abandoned, the peer may have received it")

// errLinkAbandoned is what later calls on such a link get. It is distinct from
// ErrSendAbandoned: those calls wrote nothing.
var errLinkAbandoned = errors.New("rdpbridge: link closed after an abandoned send")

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
// acknowledges it, ctx is done, or the link closes. An abandoned message may
// still be delivered later, ahead of the next one.
func (l *Link) Send(ctx context.Context, payload []byte) error {
	return l.send(ctx, [][]byte{payload}, l.opt.Retransmit, false)
}

// SendBatch delivers several messages in order as one burst, like UDP with a
// repair step: every frame is written at once with no wait between them, only
// the last asks for an answer, and the receiver replies with how far it got. The
// sender then writes again only the frames after that point. On the optical link
// this replaces one typed acknowledgement per frame with one per burst. An
// abandoned burst may still be delivered later, ahead of the next one.
func (l *Link) SendBatch(ctx context.Context, payloads [][]byte) error {
	return l.send(ctx, payloads, l.opt.BatchWait, false)
}

// SendBatchOrClose is SendBatch for messages that must not arrive after the
// caller has given up on them, such as a command: if it gives up after writing a
// frame, it closes the link, so nothing more is sent, and returns an error
// matching ErrSendAbandoned. Any other error means no frame of these payloads
// was written.
func (l *Link) SendBatchOrClose(ctx context.Context, payloads [][]byte) error {
	return l.send(ctx, payloads, l.opt.BatchWait, true)
}

func (l *Link) send(ctx context.Context, payloads [][]byte, wait time.Duration, orClose bool) error {
	if len(payloads) == 0 {
		return nil
	}
	l.sendMu.Lock()
	defer l.sendMu.Unlock()
	if err := l.ctx.Err(); err != nil {
		return l.closedErr()
	}
	// First what an abandoned send left unacknowledged, under its own numbers.
	if len(l.pending) > 0 {
		if _, err := l.push(ctx, l.pending, wait); err != nil {
			l.pending = l.unacked(l.pending)
			return err
		}
		l.pending = nil
	}
	if err := ctx.Err(); err != nil {
		return err // do not seal what will not be written
	}
	frames := make([]Frame, len(payloads))
	for i, p := range payloads {
		seq := l.sendSeq + 1 + uint32(i)
		body := p
		if l.sealer != nil {
			body = l.sealer.Seal(seq, p)
		}
		if len(body) > MaxPayload {
			return errors.New("rdpbridge: payload exceeds MaxPayload")
		}
		frames[i] = Frame{Ver: frameVersion, Flags: flagData, Seq: seq, Payload: body}
	}
	frames[len(frames)-1].Flags |= flagPoll
	wrote, err := l.push(ctx, frames, wait)
	if !wrote {
		return err // nothing left this end: the numbers are still free
	}
	l.sendSeq += uint32(len(frames))
	if err == nil {
		return nil
	}
	if !orClose {
		l.pending = l.unacked(frames)
		return err
	}
	l.setErr(errLinkAbandoned)
	return fmt.Errorf("%w: %w", ErrSendAbandoned, err)
}

// unacked returns the frames the peer has not acknowledged.
func (l *Link) unacked(frames []Frame) []Frame {
	ack := atomic.LoadUint32(&l.lastAck)
	for len(frames) > 0 && frames[0].Seq <= ack {
		frames = frames[1:]
	}
	return frames
}

// push writes frames, which carry consecutive numbers, until the peer has
// acknowledged all of them. wrote reports whether any write was attempted,
// including one that failed: part of it may have reached the peer.
func (l *Link) push(ctx context.Context, frames []Frame, wait time.Duration) (wrote bool, err error) {
	n := len(frames)
	base := frames[0].Seq - 1
	last := frames[n-1].Seq
	from := n - len(l.unacked(frames))
	attempts := 0
	for from < n {
		for i := from; i < n; i++ {
			for {
				tried, err := l.writeData(ctx, frames[i])
				wrote = wrote || tried
				if err == nil {
					break
				}
				if l.ctx.Err() != nil {
					return wrote, l.closedErr()
				}
				if ctx.Err() != nil {
					return wrote, ctx.Err()
				}
				if !IsRetryable(err) {
					return wrote, err
				}
				// The carrier refused the frame for now. Like a lost frame, it is
				// sent again; a half-typed line is discarded by the receiver.
				attempts++
				if l.opt.MaxRetries > 0 && attempts >= l.opt.MaxRetries {
					return wrote, err
				}
				select {
				case <-ctx.Done():
					return wrote, ctx.Err()
				case <-l.ctx.Done():
					return wrote, l.closedErr()
				case <-time.After(retryBackoff):
				}
			}
		}
		before := atomic.LoadUint32(&l.lastAck)
		if before < base {
			before = base
		}
		ack, err := l.waitProgress(ctx, before, last, wait)
		if err != nil {
			return wrote, err
		}
		if ack >= last {
			return wrote, nil
		}
		// Partial or no answer: write again from the first frame not acknowledged.
		Stats.Inc("link.tx.resend", int64(n-from))
		if ack > base {
			from = int(ack - base)
		}
		attempts++
		if l.opt.MaxRetries > 0 && attempts >= l.opt.MaxRetries {
			return wrote, ErrSendTimeout
		}
	}
	return wrote, nil
}

// waitProgress waits until the peer's cumulative ack passes before, reaches
// last, or wait runs out. It returns the highest ack seen.
func (l *Link) waitProgress(ctx context.Context, before, last uint32, wait time.Duration) (uint32, error) {
	timer := time.NewTimer(wait)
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
			_ = l.writeAck(l.recvSeq)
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

// writeData writes one data frame under the caller's context as well as the
// link's. tried is false when the transport was never called.
func (l *Link) writeData(ctx context.Context, f Frame) (tried bool, err error) {
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(l.ctx, cancel)()
	l.writeMu.Lock()
	defer l.writeMu.Unlock()
	if err := l.ctx.Err(); err != nil {
		return false, l.closedErr()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	// Noted before the write: the ack may arrive as soon as the frame is out.
	if f.Seq > atomic.LoadUint32(&l.sentSeq) { // writeMu makes this the only writer
		atomic.StoreUint32(&l.sentSeq, f.Seq)
	}
	Stats.Inc("link.tx.data", 1)
	return true, l.t.WriteFrame(wctx, encodeFrame(f))
}

// writeAck writes an acknowledgement for the read loop.
func (l *Link) writeAck(ack uint32) error {
	Stats.Inc("link.tx.ack", 1)
	l.writeMu.Lock()
	defer l.writeMu.Unlock()
	return l.t.WriteFrame(l.ctx, encodeFrame(Frame{Ver: frameVersion, Ack: ack}))
}

func (l *Link) observeAck(a uint32) {
	// Acks carry no connection identity, and a new connection can still read one
	// the previous connection left on screen. One for a frame never sent is such
	// a leftover: taking it would leave the next frames untyped.
	if a > atomic.LoadUint32(&l.sentSeq) {
		Stats.Inc("link.rx.staleack", 1)
		return
	}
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
