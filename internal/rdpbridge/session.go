package rdpbridge

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"sync/atomic"
)

// This is the command plane (milestone 4): a handshake that binds a session id,
// an allowlist-gated executor that the in-session helper runs commands through,
// idempotent dispatch keyed by command id, and a host-side RemoteEngine that
// proxies calls. It sits on a MessagePipe so results can exceed one frame.
//
// Security posture (regulated environment): the helper runs ONLY operations
// explicitly registered on its Executor - anything else is refused, not
// attempted - and every command is correlated by id so a retransmit or replay
// runs the action at most once.

// Session errors.
var (
	ErrOpNotAllowed  = errors.New("rdpbridge: operation not allowed")
	ErrRejected      = errors.New("rdpbridge: handshake rejected by host")
	ErrTokenMismatch = errors.New("rdpbridge: hello_ack token mismatch")
	ErrSessionClosed = errors.New("rdpbridge: session closed")
	errNotHello      = errors.New("rdpbridge: expected hello")
	errNotHelloAck   = errors.New("rdpbridge: expected hello_ack")
)

// ExecFunc runs one allowed operation. arg is the command's single string
// argument; the returned bytes become the Result payload.
type ExecFunc func(ctx context.Context, arg string) ([]byte, error)

// Executor is the helper's allowlist: only registered opcodes may run.
type Executor struct {
	mu  sync.RWMutex
	ops map[uint8]ExecFunc
}

// NewExecutor returns an empty allowlist. Register the operations the helper is
// permitted to perform; everything else is refused with ErrOpNotAllowed.
func NewExecutor() *Executor { return &Executor{ops: map[uint8]ExecFunc{}} }

// Register adds (or replaces) the handler for op.
func (e *Executor) Register(op uint8, fn ExecFunc) {
	e.mu.Lock()
	e.ops[op] = fn
	e.mu.Unlock()
}

func (e *Executor) run(ctx context.Context, op uint8, arg string) ([]byte, error) {
	e.mu.RLock()
	fn := e.ops[op]
	e.mu.RUnlock()
	if fn == nil {
		return nil, ErrOpNotAllowed
	}
	return fn(ctx, arg)
}

// --- helper side ---

// helperState dispatches execs idempotently and caches recent results.
type helperState struct {
	exec *Executor

	mu    sync.Mutex
	cache map[uint32][]byte // exec id -> packed Result message
	order []uint32          // insertion order, for bounded eviction
	cap   int
}

func newHelperState(exec *Executor) *helperState {
	return &helperState{exec: exec, cache: map[uint32][]byte{}, cap: 64}
}

// handle runs an exec (or returns the cached result for a repeated id) and
// returns the packed Result message to send back.
func (h *helperState) handle(ctx context.Context, e Exec) []byte {
	h.mu.Lock()
	if cached, ok := h.cache[e.ID]; ok {
		h.mu.Unlock()
		return cached
	}
	h.mu.Unlock()

	data, err := h.exec.run(ctx, e.Op, e.Arg)
	res := Result{ID: e.ID, OK: err == nil}
	if err != nil {
		res.Data = []byte(err.Error())
	} else {
		res.Data = data
	}
	packed := Pack(res.Encode())

	h.mu.Lock()
	h.cache[e.ID] = packed
	h.order = append(h.order, e.ID)
	for len(h.order) > h.cap {
		delete(h.cache, h.order[0])
		h.order = h.order[1:]
	}
	h.mu.Unlock()
	return packed
}

// HelperHandshake sends the opening Hello (assigning a random Token if info has
// none) and waits for the host's matching HelloAck. It returns the session id.
func HelperHandshake(ctx context.Context, pipe *MessagePipe, info Hello) (sid string, err error) {
	if info.Token == "" {
		info.Token = randomToken()
	}
	if err := pipe.SendMessage(ctx, Pack(info.Encode())); err != nil {
		return "", err
	}
	raw, err := pipe.ReceiveMessage(ctx)
	if err != nil {
		return "", err
	}
	msg, err := Unpack(raw)
	if err != nil {
		return "", err
	}
	if op, _ := OpcodeOf(msg); op != OpHelloAck {
		return "", errNotHelloAck
	}
	ack, err := DecodeHelloAck(msg)
	if err != nil {
		return "", err
	}
	if ack.Token != info.Token {
		return "", ErrTokenMismatch
	}
	return info.Token, nil
}

// HelperServe runs the command loop until ctx is done or the pipe fails,
// dispatching each exec through the Executor and replying with a Result.
func HelperServe(ctx context.Context, pipe *MessagePipe, exec *Executor) error {
	h := newHelperState(exec)
	for {
		raw, err := pipe.ReceiveMessage(ctx)
		if err != nil {
			return err
		}
		msg, err := Unpack(raw)
		if err != nil {
			continue
		}
		op, _ := OpcodeOf(msg)
		if op != OpExec {
			continue // ignore anything that is not a command
		}
		e, err := DecodeExec(msg)
		if err != nil {
			continue
		}
		if err := pipe.SendMessage(ctx, h.handle(ctx, e)); err != nil {
			return err
		}
	}
}

// --- host side ---

// HostSession is the host end of an established session: it correlates Results
// to the Calls that produced them.
type HostSession struct {
	pipe *MessagePipe
	sid  string

	ctx    context.Context
	cancel context.CancelFunc

	nextID  uint32
	mu      sync.Mutex
	waiters map[uint32]chan Result

	errOnce sync.Once
	err     error
}

// HostConnect waits for the helper's Hello, offers it to allow (which may reject
// it), replies with a HelloAck, and returns a session ready for Call. allow may
// be nil to accept any helper.
func HostConnect(ctx context.Context, pipe *MessagePipe, allow func(Hello) bool) (*HostSession, error) {
	raw, err := pipe.ReceiveMessage(ctx)
	if err != nil {
		return nil, err
	}
	msg, err := Unpack(raw)
	if err != nil {
		return nil, err
	}
	if op, _ := OpcodeOf(msg); op != OpHello {
		return nil, errNotHello
	}
	hello, err := DecodeHello(msg)
	if err != nil {
		return nil, err
	}
	if allow != nil && !allow(hello) {
		return nil, ErrRejected
	}
	if err := pipe.SendMessage(ctx, Pack(HelloAck{Token: hello.Token}.Encode())); err != nil {
		return nil, err
	}
	sctx, cancel := context.WithCancel(context.Background())
	s := &HostSession{
		pipe:    pipe,
		sid:     hello.Token,
		ctx:     sctx,
		cancel:  cancel,
		waiters: map[uint32]chan Result{},
	}
	go s.recvLoop()
	return s, nil
}

// SID returns the session id bound at handshake.
func (s *HostSession) SID() string { return s.sid }

// Close stops the session's receive loop.
func (s *HostSession) Close() error {
	s.cancel()
	return nil
}

// Call sends one command and waits for its correlated Result.
func (s *HostSession) Call(ctx context.Context, op uint8, arg string) (Result, error) {
	id := atomic.AddUint32(&s.nextID, 1)
	ch := make(chan Result, 1)
	s.mu.Lock()
	s.waiters[id] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.waiters, id)
		s.mu.Unlock()
	}()

	if err := s.pipe.SendMessage(ctx, Pack(Exec{ID: id, Op: op, Arg: arg}.Encode())); err != nil {
		return Result{}, err
	}
	select {
	case r := <-ch:
		return r, nil
	case <-ctx.Done():
		return Result{}, ctx.Err()
	case <-s.ctx.Done():
		if s.err != nil {
			return Result{}, s.err
		}
		return Result{}, ErrSessionClosed
	}
}

func (s *HostSession) recvLoop() {
	for {
		raw, err := s.pipe.ReceiveMessage(s.ctx)
		if err != nil {
			s.errOnce.Do(func() {
				if !errors.Is(err, context.Canceled) {
					s.err = err
				}
			})
			s.cancel()
			return
		}
		msg, err := Unpack(raw)
		if err != nil {
			continue
		}
		if op, _ := OpcodeOf(msg); op != OpResult {
			continue
		}
		r, err := DecodeResult(msg)
		if err != nil {
			continue
		}
		s.mu.Lock()
		ch := s.waiters[r.ID]
		s.mu.Unlock()
		if ch != nil {
			select {
			case ch <- r:
			default:
			}
		}
	}
}

// RemoteEngine proxies host calls to the in-session helper. It mirrors the shape
// of automation.Engine over the link: callers get the same operations, executed
// where the real UIA lives, and cannot tell local from remote but by latency.
// (The full automation.Engine surface is mechanical to add; these are the
// representative operations.)
type RemoteEngine struct{ s *HostSession }

// NewRemoteEngine wraps an established session.
func NewRemoteEngine(s *HostSession) *RemoteEngine { return &RemoteEngine{s: s} }

// ReadFile reads a file inside the session.
func (e *RemoteEngine) ReadFile(ctx context.Context, path string) ([]byte, error) {
	return e.call(ctx, ExecReadFile, path)
}

// Query runs a UIA query inside the session and returns its serialized result.
func (e *RemoteEngine) Query(ctx context.Context, selector string) ([]byte, error) {
	return e.call(ctx, ExecQuery, selector)
}

// Type types text into the focused control inside the session.
func (e *RemoteEngine) Type(ctx context.Context, text string) error {
	_, err := e.call(ctx, ExecType, text)
	return err
}

// Click clicks the control named by selector inside the session.
func (e *RemoteEngine) Click(ctx context.Context, selector string) error {
	_, err := e.call(ctx, ExecClick, selector)
	return err
}

func (e *RemoteEngine) call(ctx context.Context, op uint8, arg string) ([]byte, error) {
	r, err := e.s.Call(ctx, op, arg)
	if err != nil {
		return nil, err
	}
	if !r.OK {
		return nil, errors.New(string(r.Data))
	}
	return r.Data, nil
}

func randomToken() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "00000000"
	}
	return hex.EncodeToString(b[:])
}
