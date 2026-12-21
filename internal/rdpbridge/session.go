package rdpbridge

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

// ErrSessionBye is returned by HelperServe when the host says goodbye, so the
// helper frees the session at once instead of waiting for the idle timeout.
var ErrSessionBye = errors.New("rdpbridge: host said goodbye")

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
	mu      sync.RWMutex
	ops     map[uint8]ExecFunc
	running atomic.Int32 // commands in progress; the idle timeout waits for them
	lastEnd atomic.Int64 // unix nanoseconds when the last result reached the host (or the command failed)

	working     atomic.Int32 // commands executing now (not counting sending their results)
	onWork      func(working bool)
	taskTimeout time.Duration
	maxParallel atomic.Int32
}

// SetMaxParallel bounds how many commands the helper runs at once. 1 is the
// default (commands run one after another); higher values let independent
// commands overlap when the host sends them concurrently. Set it before serving.
func (e *Executor) SetMaxParallel(n int) {
	if n < 1 {
		n = 1
	}
	e.maxParallel.Store(int32(n))
}

// MaxParallel returns the configured concurrency bound (at least 1).
func (e *Executor) MaxParallel() int {
	if n := e.maxParallel.Load(); n > 0 {
		return int(n)
	}
	return 1
}

// SetWorkHook registers f to be called when the executor starts working (a
// command begins) and when it goes idle again. The helper uses it to turn the
// billboard's code yellow while a task runs. Set it before serving.
func (e *Executor) SetWorkHook(f func(working bool)) { e.onWork = f }

// SetTaskTimeout limits how long one command may run: its context is cancelled
// after d. Zero means no limit. Set it before serving.
func (e *Executor) SetTaskTimeout(d time.Duration) { e.taskTimeout = d }

// LastFinished returns when the helper last finished with the host: the last
// result delivered to it, or the last command if that was not delivered; the
// zero time if there has been none.
func (e *Executor) LastFinished() time.Time {
	n := e.lastEnd.Load()
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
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
	e.running.Add(1)
	if e.working.Add(1) == 1 && e.onWork != nil {
		e.onWork(true)
	}
	defer func() {
		if e.working.Add(-1) == 0 && e.onWork != nil {
			e.onWork(false)
		}
		e.lastEnd.Store(time.Now().UnixNano())
		e.running.Add(-1)
	}()
	if e.taskTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, e.taskTimeout)
		defer cancel()
	}
	e.mu.RLock()
	fn := e.ops[op]
	e.mu.RUnlock()
	if fn == nil {
		return nil, ErrOpNotAllowed
	}
	t0 := time.Now()
	defer func() { Stats.Since("helper.task", t0) }()
	return fn(ctx, arg)
}

// --- helper side ---

// helperState dispatches execs idempotently and caches recent results.
type helperState struct {
	exec *Executor

	mu       sync.Mutex
	cache    map[uint32][]byte // exec id -> packed Result message
	order    []uint32          // insertion order, for bounded eviction
	inflight map[uint32]chan struct{}
	cap      int
}

func newHelperState(exec *Executor) *helperState {
	return &helperState{exec: exec, cache: map[uint32][]byte{}, inflight: map[uint32]chan struct{}{}, cap: 64}
}

// handle runs an exec (or returns the cached result for a repeated id) and
// returns the packed Result message to send back. Concurrent duplicates wait
// for the first run instead of executing twice.
func (h *helperState) handle(ctx context.Context, e Exec) []byte {
	h.mu.Lock()
	if cached, ok := h.cache[e.ID]; ok {
		h.mu.Unlock()
		return cached
	}
	if wait, ok := h.inflight[e.ID]; ok {
		h.mu.Unlock()
		<-wait
		h.mu.Lock()
		cached := h.cache[e.ID]
		h.mu.Unlock()
		return cached
	}
	wait := make(chan struct{})
	h.inflight[e.ID] = wait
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
	delete(h.inflight, e.ID)
	h.cache[e.ID] = packed
	h.order = append(h.order, e.ID)
	for len(h.order) > h.cap {
		delete(h.cache, h.order[0])
		h.order = h.order[1:]
	}
	close(wait)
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

// resultSendLimit bounds how long the helper keeps trying to deliver one result.
const resultSendLimit = 60 * time.Second

// HelperServe runs the command loop until ctx is done or the pipe fails,
// dispatching each exec through the Executor and replying with a Result. Up to
// Executor.MaxParallel commands run at once, and every result is sent from its
// own goroutine, so this loop keeps reading - and can always hear the host's
// goodbye - while commands run or results are on their way.
func HelperServe(ctx context.Context, pipe *MessagePipe, exec *Executor) error {
	h := newHelperState(exec)
	execCtx, cancelExec := context.WithCancel(ctx)
	defer cancelExec()
	sem := make(chan struct{}, exec.MaxParallel())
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
		if op == OpBye {
			cancelExec() // the host has what it needs: stop running and sending
			return ErrSessionBye
		}
		if op != OpExec {
			continue // ignore anything that is not a command
		}
		e, err := DecodeExec(msg)
		if err != nil {
			continue
		}
		go func(e Exec) {
			select {
			case sem <- struct{}{}:
			case <-execCtx.Done():
				return
			}
			defer func() { <-sem }()
			reply := h.handle(execCtx, e)
			// Delivering the result can take seconds over the optical link. The
			// idle time runs from when the host has received it, so the session
			// counts as busy while it is sent, but only for a bounded time.
			exec.running.Add(1)
			defer exec.running.Add(-1)
			sctx, cancel := context.WithTimeout(execCtx, resultSendLimit)
			defer cancel()
			err := pipe.SendMessage(sctx, reply)
			exec.lastEnd.Store(time.Now().UnixNano())
			if err != nil {
				Logf("helper: result delivery failed: %v", err)
			}
		}(e)
	}
}

// --- host side ---

// HostSession is the host end of an established session: it correlates Results
// to the Calls that produced them.
type HostSession struct {
	pipe  *MessagePipe
	sid   string
	hello Hello

	ctx    context.Context
	cancel context.CancelFunc

	nextID  uint32
	mu      sync.Mutex
	waiters map[uint32]chan Result
	onClose []func()

	errOnce sync.Once
	err     error

	// SendTimeout, when set, bounds how long Call may take to deliver a command
	// (not to get its result). A session kept open between commands can have been
	// closed by the helper meanwhile; this makes that show up in seconds as a
	// *NotSentError instead of waiting for the whole call timeout.
	SendTimeout time.Duration

	release func() // gives the user's window back; set by ConnectHost
}

// NotSentError reports that a command was not delivered to the helper, so the
// caller may reconnect and send it again. (If only the last acknowledgement was
// lost the helper may already have run it, so retry only commands that are safe
// to repeat or only on a session that was kept open.)
type NotSentError struct{ Err error }

func (e *NotSentError) Error() string { return "command not delivered: " + e.Err.Error() }
func (e *NotSentError) Unwrap() error { return e.Err }

// SetRelease registers what Release does.
func (s *HostSession) SetRelease(f func()) { s.release = f }

// Release gives the user's own window back after a command, without ending the
// session. The next command brings the remote session forward again.
func (s *HostSession) Release() {
	if s.release != nil {
		s.release()
	}
}

// Alive reports whether the session has not been closed or failed.
func (s *HostSession) Alive() bool { return s.ctx.Err() == nil }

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
		hello:   hello,
		ctx:     sctx,
		cancel:  cancel,
		waiters: map[uint32]chan Result{},
	}
	go s.recvLoop()
	return s, nil
}

// SID returns the session id bound at handshake.
func (s *HostSession) SID() string { return s.sid }

// HelperHello returns the helper's opening message: who it is and what it offers
// (Caps). The host reads it to refuse an operation the helper was not started
// for before typing anything.
func (s *HostSession) HelperHello() Hello { return s.hello }

// Close says goodbye to the helper, so it frees the session at once, and stops
// the session's receive loop. The goodbye is best effort: if it cannot be
// delivered the helper falls back to its idle timeout.
func (s *HostSession) Close() error {
	gb := time.Now()
	defer func() { Stats.Since("goodbye", gb) }()
	bctx, bcancel := context.WithTimeout(context.Background(), 4*time.Second)
	if err := s.pipe.SendMessage(bctx, Pack([]byte{OpBye})); err != nil {
		Logf("host: goodbye sent, no acknowledgement (%v)", err)
	} else {
		Logf("host: goodbye sent")
	}
	bcancel()
	s.cancel()
	s.mu.Lock()
	hooks := s.onClose
	s.onClose = nil
	s.mu.Unlock()
	for _, f := range hooks {
		f()
	}
	return nil
}

// OnClose registers f to run once when the session is closed, after the link
// has stopped. Hooks run in registration order.
func (s *HostSession) OnClose(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onClose = append(s.onClose, f)
}

// Call sends one command and waits for its correlated Result.
func (s *HostSession) Call(ctx context.Context, op uint8, arg string) (Result, error) {
	if err := waitWhilePaused(ctx); err != nil {
		return Result{}, err
	}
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

	t0 := time.Now()
	sctx := ctx
	if s.SendTimeout > 0 {
		var c context.CancelFunc
		sctx, c = context.WithTimeout(ctx, s.SendTimeout)
		defer c()
	}
	if err := s.pipe.SendMessage(sctx, Pack(Exec{ID: id, Op: op, Arg: arg}.Encode())); err != nil {
		if ctx.Err() == nil {
			return Result{}, &NotSentError{Err: err}
		}
		return Result{}, err
	}
	Stats.Since("call.send", t0)
	t1 := time.Now()
	select {
	case r := <-ch:
		Stats.Since("call.wait", t1)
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

// Busy reports whether a command is running. The helper does not end an idle
// session while one is, so a long app action is not cut short.
func (e *Executor) Busy() bool { return e.running.Load() > 0 }

// Has reports whether op is registered, that is, whether the helper would run it.
func (e *Executor) Has(op uint8) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.ops[op] != nil
}
