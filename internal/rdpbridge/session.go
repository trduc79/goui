package rdpbridge

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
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

// ExecStreamFunc runs one allowed operation that also consumes stdin while it
// runs. stdin is closed when the host signals EOF, the command is cancelled,
// or it finishes.
type ExecStreamFunc func(ctx context.Context, arg string, stdin <-chan string) ([]byte, error)

// inputBuffer bounds stdin queued for one command.
const inputBuffer = 64

// Executor is the helper's allowlist: only registered opcodes may run.
type Executor struct {
	mu      sync.RWMutex
	ops     map[uint8]ExecFunc
	streams map[uint8]ExecStreamFunc
	running atomic.Int32 // commands in progress; the idle timeout waits for them
	lastEnd atomic.Int64 // unix nanoseconds when the last result reached the host (or the command failed)

	working     atomic.Int32 // commands executing now (not counting sending their results)
	onWork      func(working bool)
	workMu      sync.Mutex
	taskTimeout time.Duration
	maxParallel atomic.Int32
	// sem bounds the commands that run at once (sized by MaxParallel). The
	// screen link's workers and the disk request queue both take a slot, so
	// with one slot the queue cannot run a family beside a screen request.
	sem chan struct{}
	// drives, when set, names the ops that drive windows (SetWindowOps); such
	// an op takes every slot of sem. Commands take their slots through gate,
	// one at a time, and an op that runs alone keeps it until it has them
	// all: a command that arrives later waits behind it, and two such ops
	// cannot each hold half the slots.
	drives func(op uint8) bool
	gate   chan struct{}
	// beforeReply, when set, runs before a result is sent (a docking helper's
	// wait for a person to be done). Set it before serving.
	beforeReply func(context.Context)
	person      *PersonGate
}

// inputState owns stdin routing for one served session. The Executor is reused
// across sessions, so keeping this per session stops input from a finished
// session reaching a command that later reuses the same exec id.
type inputState struct {
	mu         sync.Mutex
	inputs     map[uint32]chan string
	pending    map[uint32][]string // input that arrived before the command started
	pendingEOF map[uint32]bool
	done       map[uint32]bool // commands that already ran; further input is refused
}

func newInputState() *inputState {
	return &inputState{
		inputs:     map[uint32]chan string{},
		pending:    map[uint32][]string{},
		pendingEOF: map[uint32]bool{},
		done:       map[uint32]bool{},
	}
}

// deliverInput queues stdin data for command id. It never blocks and reports
// whether the data was accepted.
func (s *inputState) deliverInput(id uint32, data string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done[id] || s.pendingEOF[id] {
		return false // after EOF or completion: discard
	}
	if ch := s.inputs[id]; ch != nil {
		select {
		case ch <- data:
			return true
		default:
			return false
		}
	}
	if len(s.pending[id]) >= inputBuffer {
		return false
	}
	s.pending[id] = append(s.pending[id], data)
	return true
}

// deliverEOF closes the stdin of command id (or marks it closed before it
// starts). It reports whether there was anything to close.
func (s *inputState) deliverEOF(id uint32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ch := s.inputs[id]; ch != nil {
		delete(s.inputs, id)
		close(ch)
		return true
	}
	if s.done[id] || s.pendingEOF[id] {
		return false
	}
	s.pendingEOF[id] = true
	return true
}

// begin registers stdin for a starting command, draining early input.
func (s *inputState) begin(id uint32) (ch chan string, earlyEOF bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch = make(chan string, inputBuffer)
	for _, line := range s.pending[id] {
		ch <- line
	}
	earlyEOF = s.pendingEOF[id]
	delete(s.pending, id)
	delete(s.pendingEOF, id)
	if !earlyEOF {
		s.inputs[id] = ch
	}
	return ch, earlyEOF
}

// end retires a command, closing stdin exactly once.
func (s *inputState) end(id uint32, ch chan string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.done[id] = true
	delete(s.pending, id)
	delete(s.pendingEOF, id)
	if cur, ok := s.inputs[id]; ok && cur == ch {
		delete(s.inputs, id)
		close(ch)
	}
}

// notifyWork reports the current busy level to the work hook. Calls are
// serialized and level-driven, so a late goroutine cannot report "idle" while
// another command is running. The hook must not call back into the executor.
func (e *Executor) notifyWork() {
	e.workMu.Lock()
	defer e.workMu.Unlock()
	if e.onWork == nil {
		return
	}
	defer func() { _ = recover() }() // a panicking hook must not corrupt the counters
	e.onWork(e.working.Load() > 0)
}

// SetMaxParallel bounds how many commands the helper runs at once. 1 is the
// default (commands run one after another); higher values let independent
// commands overlap when the host sends them concurrently. Set it before serving.
func (e *Executor) SetMaxParallel(n int) {
	if n < 1 {
		n = 1
	}
	e.maxParallel.Store(int32(n))
	e.sem = make(chan struct{}, n)
}

// MaxParallel returns the configured concurrency bound (at least 1).
func (e *Executor) MaxParallel() int {
	if n := e.maxParallel.Load(); n > 0 {
		return int(n)
	}
	return 1
}

// SetPersonGate keeps the ops that drive windows (SetWindowOps) from starting
// while a person uses the session. Set it before serving.
func (e *Executor) SetPersonGate(g *PersonGate) { e.person = g }

// SetWorkHook registers f to be called when the executor starts working (a
// command begins) and when it goes idle again. The helper uses it to turn the
// billboard's code yellow while a task runs. Set it before serving. With
// SetWindowOps, only the ops that drive windows count as working.
func (e *Executor) SetWorkHook(f func(working bool)) { e.onWork = f }

// SetWindowOps names the ops that drive windows in the helper's session (real
// input, focus or a window's state; plan 13.9). Only they turn the work hook
// on, which makes the code yellow: the host types nothing more and the
// billboard does not take focus back from the window being driven. Each runs
// alone: it waits for the commands already running and holds new ones back.
// The other ops (shells, CLI, disk) leave the code black and may overlap one
// another up to MaxParallel. Without it every op turns the hook on and none
// runs alone. Set it before serving.
func (e *Executor) SetWindowOps(drives func(op uint8) bool) { e.drives = drives }

// drivesWindows reports whether op counts as working (the hook) and whether it
// runs alone.
func (e *Executor) drivesWindows(op uint8) (working, alone bool) {
	if e.drives == nil {
		return true, false
	}
	d := e.drives(op)
	return d, d
}

// acquire takes one slot of sem, or every slot for an op that runs alone. It
// returns the function that gives them back.
func (e *Executor) acquire(ctx context.Context, alone bool) (func(), error) {
	if e.sem == nil {
		return func() {}, nil
	}
	sem, want := e.sem, 1
	if alone {
		want = cap(sem)
	}
	select {
	case e.gate <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	taken := 0
	release := func() {
		for ; taken > 0; taken-- {
			<-sem
		}
	}
	for taken < want {
		select {
		case sem <- struct{}{}:
			taken++
		case <-ctx.Done():
			release()
			<-e.gate
			return nil, ctx.Err()
		}
	}
	<-e.gate
	return release, nil
}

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
func NewExecutor() *Executor {
	return &Executor{
		ops:     map[uint8]ExecFunc{},
		streams: map[uint8]ExecStreamFunc{},
		sem:     make(chan struct{}, 1),
		gate:    make(chan struct{}, 1),
	}
}

// Register adds (or replaces) the handler for op.
func (e *Executor) Register(op uint8, fn ExecFunc) {
	e.mu.Lock()
	e.ops[op] = fn
	e.mu.Unlock()
}

// RegisterStream adds (or replaces) a handler for op that also receives stdin.
// Input messages carrying the command's id are delivered to it until EOF.
func (e *Executor) RegisterStream(op uint8, fn ExecStreamFunc) {
	e.mu.Lock()
	e.streams[op] = fn
	e.mu.Unlock()
}

func (e *Executor) account(ctx context.Context, op uint8, fn func(context.Context) ([]byte, error)) ([]byte, error) {
	working, alone := e.drivesWindows(op)
	gate := e.person
	if !alone { // only an op known to drive windows is held
		gate = nil
	}
	var until time.Time
	if gate != nil {
		// Held before the code turns yellow, so shells and other commands go on.
		// It counts as running, so the session does not end under it.
		e.running.Add(1)
		defer e.running.Add(-1)
		until = gate.giveUpAt(ctx, e.taskTimeout)
		if err := gate.wait(ctx, op, until); err != nil {
			return nil, err
		}
	}
	if working {
		// The code turns yellow as soon as the command is in hand, before it
		// waits for its slots: the host then sends nothing more, so the
		// commands running finish and none joins them.
		e.working.Add(1)
		e.notifyWork()
		defer func() {
			e.working.Add(-1)
			e.notifyWork()
		}()
	}
	release, err := e.acquire(ctx, alone)
	// The person may have come back while it waited for its slots.
	for err == nil && gate != nil && gate.Presence.InUse() {
		release()
		if err = gate.wait(ctx, op, until); err == nil {
			release, err = e.acquire(ctx, alone)
		}
	}
	if err != nil {
		return nil, err
	}
	defer release()
	if gate != nil && gate.Watch != nil {
		defer gate.Watch(gate.clock())()
	}
	e.running.Add(1)
	defer func() {
		e.running.Add(-1)
		e.lastEnd.Store(time.Now().UnixNano())
	}()
	if e.taskTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, e.taskTimeout)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return nil, err // already cancelled (bye/close): do not start the handler
	}
	return fn(ctx)
}

// Call runs op through the allowlist exactly as a request from the host would.
// The disk request queue uses it, so a queued request has the same families,
// guards and audit as a screen request. A panic in a family handler becomes an
// error here instead of taking the helper down.
func (e *Executor) Call(ctx context.Context, op uint8, arg string) (out []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("the operation panicked: %v", r)
		}
	}()
	return e.run(ctx, op, arg)
}

func (e *Executor) run(ctx context.Context, op uint8, arg string) ([]byte, error) {
	return e.account(ctx, op, func(ctx context.Context) ([]byte, error) {
		e.mu.RLock()
		fn := e.ops[op]
		e.mu.RUnlock()
		if fn == nil {
			return nil, ErrOpNotAllowed
		}
		t0 := time.Now()
		defer func() { Stats.Since("helper.task", t0) }()
		return fn(ctx, arg)
	})
}

// runInput runs op with stdin when a stream handler is registered for it,
// otherwise it behaves like run. stdin is closed when the host signals EOF,
// when ctx is done, or when the handler returns.
func (e *Executor) runInput(ctx context.Context, st *inputState, id uint32, op uint8, arg string) ([]byte, error) {
	e.mu.RLock()
	stream := e.streams[op]
	e.mu.RUnlock()
	if stream == nil {
		return e.run(ctx, op, arg)
	}
	return e.account(ctx, op, func(ctx context.Context) ([]byte, error) {
		stdin, earlyEOF := st.begin(id)
		if earlyEOF {
			close(stdin)
		}
		stop := make(chan struct{})
		defer func() {
			close(stop)
			st.end(id, stdin)
		}()
		// A handler is allowed to range over stdin, so stdin must close when
		// the command is cancelled, not only when the handler returns.
		go func() {
			select {
			case <-ctx.Done():
				st.end(id, stdin)
			case <-stop:
			}
		}()
		t0 := time.Now()
		defer func() { Stats.Since("helper.task", t0) }()
		return stream(ctx, arg, stdin)
	})
}

// --- helper side ---

// execWait is one in-flight command that duplicate exec ids can wait on.
type execWait struct {
	done   chan struct{}
	result []byte
}

// helperState dispatches execs idempotently and caches recent results.
type helperState struct {
	exec *Executor
	in   *inputState

	mu       sync.Mutex
	cache    map[uint32][]byte // exec id -> packed Result message
	order    []uint32          // insertion order, for bounded eviction
	inflight map[uint32]*execWait
	cap      int
}

func newHelperState(exec *Executor) *helperState {
	return &helperState{exec: exec, in: newInputState(), cache: map[uint32][]byte{}, inflight: map[uint32]*execWait{}, cap: 64}
}

// handle runs an exec (or returns the cached result for a repeated id) and
// returns the packed Result message to send back. Concurrent duplicates wait
// for the first run instead of executing twice, and a panic becomes an error
// result rather than killing the helper.
func (h *helperState) handle(ctx context.Context, e Exec) (packed []byte) {
	h.mu.Lock()
	if cached, ok := h.cache[e.ID]; ok {
		h.mu.Unlock()
		return cached
	}
	if ew, ok := h.inflight[e.ID]; ok {
		h.mu.Unlock()
		select {
		case <-ew.done:
			return ew.result
		case <-ctx.Done():
			// Do not fabricate a result for the original command id: the first
			// run will still deliver the real one. nil tells the caller to skip.
			return nil
		}
	}
	ew := &execWait{done: make(chan struct{})}
	h.inflight[e.ID] = ew
	h.mu.Unlock()

	defer func() {
		if r := recover(); r != nil {
			packed = Pack(Result{ID: e.ID, Data: []byte(fmt.Sprintf("panic: %v", r))}.Encode())
		}
		ew.result = packed
		close(ew.done)
		h.mu.Lock()
		delete(h.inflight, e.ID)
		h.cache[e.ID] = packed
		h.order = append(h.order, e.ID)
		for len(h.order) > h.cap {
			delete(h.cache, h.order[0])
			h.order = h.order[1:]
		}
		h.mu.Unlock()
	}()

	data, err := h.exec.runInput(ctx, h.in, e.ID, e.Op, e.Arg)
	res := Result{ID: e.ID, OK: err == nil}
	if err != nil {
		res.Data = []byte(err.Error())
	} else {
		res.Data = data
	}
	return Pack(res.Encode())
}

// HelperHandshake sends the opening Hello (assigning a random Token if info has
// none) and waits for the host's matching HelloAck. It returns the session id.
func HelperHandshake(ctx context.Context, pipe *MessagePipe, info Hello) (sid string, err error) {
	ack, err := helperHandshake(ctx, pipe, info)
	return ack.Token, err
}

// helloAckCanWake is set in HelloAck.Nonce by a host that can wake a docked
// helper. An older host sends 0, and the helper then stays shown.
const helloAckCanWake uint32 = 1

func helperHandshake(ctx context.Context, pipe *MessagePipe, info Hello) (ack HelloAck, err error) {
	if info.Token == "" {
		info.Token = randomToken()
	}
	if err := pipe.SendMessage(ctx, Pack(info.Encode())); err != nil {
		return HelloAck{}, err
	}
	raw, err := pipe.ReceiveMessage(ctx)
	if err != nil {
		return HelloAck{}, err
	}
	msg, err := Unpack(raw)
	if err != nil {
		return HelloAck{}, err
	}
	if op, _ := OpcodeOf(msg); op != OpHelloAck {
		return HelloAck{}, errNotHelloAck
	}
	got, err := DecodeHelloAck(msg)
	if err != nil {
		return HelloAck{}, err
	}
	if got.Token != info.Token {
		return HelloAck{}, ErrTokenMismatch
	}
	return got, nil
}

// resultSendLimit bounds how long the helper keeps trying to deliver one result.
const resultSendLimit = 60 * time.Second

// execQueue is an unbounded FIFO between the read loop and the workers. It
// keeps arrival order and never blocks the reader, so the loop can always hear
// the host's goodbye.
type execQueue struct {
	mu     sync.Mutex
	cond   *sync.Cond
	items  []Exec
	closed bool
}

func newExecQueue() *execQueue {
	q := &execQueue{}
	q.cond = sync.NewCond(&q.mu)
	return q
}

func (q *execQueue) push(e Exec) {
	e.received = time.Now()
	q.mu.Lock()
	if !q.closed {
		q.items = append(q.items, e)
	}
	q.mu.Unlock()
	q.cond.Signal()
}

func (q *execQueue) pop() (Exec, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.items) == 0 && !q.closed {
		q.cond.Wait()
	}
	if q.closed || len(q.items) == 0 {
		return Exec{}, false
	}
	e := q.items[0]
	q.items[0] = Exec{} // do not retain the command payload
	q.items = q.items[1:]
	return e, true
}

// close drops pending commands and wakes every worker.
func (q *execQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.items = nil
	q.mu.Unlock()
	q.cond.Broadcast()
}

// HelperServe runs the command loop until ctx is done or the pipe fails,
// dispatching each exec through the Executor and replying with a Result.
// Exactly Executor.MaxParallel workers drain an ordered queue, so commands run
// concurrently but in arrival order per worker, and the read loop stays free to
// hear the host's goodbye while commands run or results are on their way.
func HelperServe(ctx context.Context, pipe *MessagePipe, exec *Executor) error {
	h := newHelperState(exec)
	execCtx, cancelExec := context.WithCancel(ctx)
	defer cancelExec()
	queue := newExecQueue()
	for i := 0; i < exec.MaxParallel(); i++ {
		go func() {
			for {
				e, ok := queue.pop()
				if !ok {
					return
				}
				if execCtx.Err() != nil {
					return // never start a command after bye/cancel
				}
				hctx := execCtx
				if e.Hold > 0 {
					hctx = withHostHold(execCtx, e.received.Add(time.Duration(e.Hold-1)*time.Second))
				}
				reply := h.handle(hctx, e)
				if reply == nil {
					continue // cancelled while waiting on a duplicate
				}
				// Delivering the result can take seconds over the optical link.
				// The idle time runs from when the host has received it, so the
				// session counts as busy while it is sent, but only for a bounded
				// time.
				exec.running.Add(1)
				// A docked board does not come back over a person's work: the
				// result is held before its send clock starts.
				if exec.beforeReply != nil {
					exec.beforeReply(execCtx)
				}
				sctx, cancel := context.WithTimeout(execCtx, resultSendLimit)
				err := pipe.SendMessage(sctx, reply)
				cancel()
				exec.lastEnd.Store(time.Now().UnixNano())
				exec.running.Add(-1)
				if err != nil {
					Logf("helper: result delivery failed: %v", err)
				}
			}
		}()
	}
	for {
		raw, err := pipe.ReceiveMessage(ctx)
		if err != nil {
			queue.close()
			return err
		}
		msg, err := Unpack(raw)
		if err != nil {
			continue
		}
		op, _ := OpcodeOf(msg)
		if op == OpBye {
			lastBye.Store(time.Now().UnixNano())
			cancelExec() // the host has what it needs: stop running and sending
			queue.close()
			return ErrSessionBye
		}
		if op != OpExec {
			if op == OpInput {
				in, derr := DecodeInput(msg)
				if derr == nil {
					if in.EOF {
						h.in.deliverEOF(in.ID)
					} else if !h.in.deliverInput(in.ID, in.Data) {
						Logf("helper: dropped input for exec %d (buffer full or closed)", in.ID)
					}
				} else {
					Logf("helper: bad input message: %v", derr)
				}
			}
			continue // ignore anything that is not a command
		}
		e, err := DecodeExec(msg)
		if err != nil {
			continue
		}
		queue.push(e)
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
	onBye   []func()
	onClose []func()

	errOnce sync.Once
	err     error

	// SendTimeout, when set, bounds how long Call may take to deliver a command
	// (not to get its result). A session kept open between commands can have been
	// closed by the helper meanwhile; this makes that show up in seconds as a
	// *NotSentError instead of waiting for the whole call timeout.
	SendTimeout time.Duration

	release func() // gives the user's window back; set by ConnectHost
	// wake posts wake keys into the session's window (PostWakeKeys); set by
	// ConnectHost.
	wake func(context.Context, []uint16, InputTechnique) (InputTechnique, error)
	// prepare runs before anything is sent and before its send clock starts
	// (waiting while the remote session is in use); set by ConnectHost.
	prepare func(context.Context) error

	input     InputMode      // how the lines are typed: foreground or background, decided at connect
	fallback  string         // the connect step at which auto fell back to the foreground, if it did
	technique InputTechnique // how posted lines are delivered, picked at connect
}

// InputMode reports how this session types its lines: InputForeground or
// InputBackground. An auto connection reports what it settled on.
func (s *HostSession) InputMode() InputMode { return s.input }

// Fallback names the connect step at which an auto connection fell back to the
// foreground ("hello", "focus", ...), or is empty.
func (s *HostSession) Fallback() string { return s.fallback }

// Technique reports how this session's posted lines are delivered: for a
// background session, the technique its probe line picked (plan 13.5) or the
// one it was given; for a foreground session, the one its goodbye is posted
// with while the session is behind.
func (s *HostSession) Technique() InputTechnique { return s.technique }

func (s *HostSession) setInput(mode InputMode, fallback string, tech InputTechnique) {
	s.input, s.fallback, s.technique = mode, fallback, tech
}

// sendPerByte is the time allowed to type one byte of a command: a byte is
// about 1.6 typed characters of 8 ms or more each, with room for a resend.
const sendPerByte = 30 * time.Millisecond

// sendLimit is SendTimeout for a command of n argument bytes.
func sendLimit(base time.Duration, n int) time.Duration {
	return base + time.Duration(n)*sendPerByte
}

// NotSentError reports that the delivery of a command to the helper was not
// confirmed. Unless MaybeDelivered is true, nothing of it was written and the
// caller may reconnect and send it again.
type NotSentError struct{ Err error }

// MaybeDelivered reports that the command was written but not acknowledged: the
// helper may have run it, so sending it again could run it twice.
func (e *NotSentError) MaybeDelivered() bool { return errors.Is(e.Err, ErrSendAbandoned) }

func (e *NotSentError) Error() string {
	if e.MaybeDelivered() {
		return "command delivery not confirmed (it may have run: check before repeating it): " + e.Err.Error()
	}
	return "command not delivered: " + e.Err.Error()
}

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
	if err := pipe.SendMessage(ctx, Pack(HelloAck{Token: hello.Token, Nonce: helloAckCanWake}.Encode())); err != nil {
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

// HelperSupportsLowerLines reports whether the helper decodes lowercase lines,
// which background input needs (posted keys cannot send Shift).
func (s *HostSession) HelperSupportsLowerLines() bool {
	return s.hello.Caps&HelloCapLowerLines != 0
}

// Close says goodbye to the helper, so it frees the session at once, and stops
// the session's receive loop. The goodbye is best effort: if it cannot be
// delivered the helper falls back to its idle timeout.
func (s *HostSession) Close() error {
	gb := time.Now()
	defer func() { Stats.Since("goodbye", gb) }()
	s.mu.Lock()
	bye := s.onBye
	s.onBye = nil
	s.mu.Unlock()
	for _, f := range bye {
		f()
	}
	// The timeout covers typing the goodbye, not only its acknowledgement. On a
	// link closed by an abandoned command this fails at once and the helper
	// leaves the session on its idle timeout or at the next knock. No goodbye is
	// typed into a session in use, or to a helper that already left it.
	// A helper docked during a task is woken, so the goodbye stops the task.
	pctx, pcancel := context.WithTimeout(context.Background(), goodbyeWakeLimit)
	var err error
	if s.pipe.link.ctx.Err() == nil {
		err = s.ready(pctx)
	}
	pcancel()
	if err == nil {
		bctx, bcancel := context.WithTimeout(context.Background(), 8*time.Second)
		err = s.pipe.SendMessage(bctx, Pack([]byte{OpBye}))
		bcancel()
	}
	if err != nil {
		Logf("host: goodbye not acknowledged (%v)", err)
	} else {
		Logf("host: goodbye sent")
	}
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

// OnBeforeBye registers f to run once when the session is closed, just before
// the goodbye is sent. ConnectHost uses it to type the goodbye without taking
// the foreground. Hooks run in registration order.
func (s *HostSession) OnBeforeBye(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onBye = append(s.onBye, f)
}

// OnClose registers f to run once when the session is closed, after the link
// has stopped. Hooks run in registration order.
func (s *HostSession) OnClose(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onClose = append(s.onClose, f)
}

// exec builds the command to send, saying how long a helper that can hold it
// for a person may do so.
func (s *HostSession) exec(ctx context.Context, id uint32, op uint8, arg string) Exec {
	e := Exec{ID: id, Op: op, Arg: arg}
	if s.hello.Caps&HelloCapHold != 0 {
		e.Hold = hostHold(ctx, time.Now())
	}
	return e
}

// goodbyeWakeLimit is how long closing a session may take to wake a docked
// helper for its goodbye.
const goodbyeWakeLimit = 20 * time.Second

// ready runs prepare, when there is one.
func (s *HostSession) ready(ctx context.Context) error {
	if s.prepare == nil {
		return nil
	}
	return s.prepare(ctx)
}

// readyToRun is ready for a command: a helper that has left the session is a
// delivery that did not happen, so the caller may reconnect and send it.
func (s *HostSession) readyToRun(ctx context.Context) error {
	err := s.ready(ctx)
	if errors.Is(err, ErrHelperLeft) {
		return &NotSentError{Err: err}
	}
	return err
}

// Call sends one command and waits for its correlated Result.
func (s *HostSession) Call(ctx context.Context, op uint8, arg string) (Result, error) {
	if err := waitWhilePaused(ctx); err != nil {
		return Result{}, err
	}
	// Waiting for a person to finish comes before the send clock starts.
	if err := s.readyToRun(ctx); err != nil {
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
		sctx, c = context.WithTimeout(ctx, sendLimit(s.SendTimeout, len(arg)))
		defer c()
	}
	if err := s.pipe.SendMessageOrClose(sctx, Pack(s.exec(ctx, id, op, arg).Encode())); err != nil {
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
		return maskResult(op, r), nil
	case <-ctx.Done():
		return Result{}, ctx.Err()
	case <-s.ctx.Done():
		if s.err != nil {
			return Result{}, s.err
		}
		return Result{}, ErrSessionClosed
	}
}

// CallWithInput sends one command and streams input lines to it while it runs.
// The command's stdin is closed when input is closed or ctx is done. It returns
// the command's Result, like Call. input may be nil for no stdin.
func (s *HostSession) CallWithInput(ctx context.Context, op uint8, arg string, input <-chan string) (Result, error) {
	return s.CallWithInputStream(ctx, op, arg, input, nil)
}

// SendInput delivers stdin data to a running stream command on the helper,
// addressed by the exec id from CallWithInputStream's onStart.
func (s *HostSession) SendInput(ctx context.Context, id uint32, data string) error {
	if err := s.ready(ctx); err != nil {
		return err
	}
	return s.pipe.SendMessage(ctx, Pack(Input{ID: id, Data: data}.Encode()))
}

// SendInputEOF closes a running stream command's stdin.
func (s *HostSession) SendInputEOF(ctx context.Context, id uint32) error {
	if err := s.ready(ctx); err != nil {
		return err
	}
	return s.pipe.SendMessage(ctx, Pack(Input{ID: id, EOF: true}.Encode()))
}

// CallWithInputStream is CallWithInput with an onStart callback that receives
// the exec id as soon as the command has been sent, so other goroutines can
// address its stdin with SendInput/SendInputEOF. With onStart set and input nil,
// stdin is left open for those calls (the caller must send EOF).
func (s *HostSession) CallWithInputStream(ctx context.Context, op uint8, arg string, input <-chan string, onStart func(uint32)) (Result, error) {
	if err := waitWhilePaused(ctx); err != nil {
		return Result{}, err
	}
	// Waiting for a person to finish comes before the send clock starts.
	if err := s.readyToRun(ctx); err != nil {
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
		sctx, c = context.WithTimeout(ctx, sendLimit(s.SendTimeout, len(arg)))
		defer c()
	}
	if err := s.pipe.SendMessageOrClose(sctx, Pack(s.exec(ctx, id, op, arg).Encode())); err != nil {
		if ctx.Err() == nil {
			return Result{}, &NotSentError{Err: err}
		}
		return Result{}, err
	}
	Stats.Since("call.send", t0)

	if onStart != nil {
		onStart(id)
	}

	if input == nil {
		// No stdin at all: close it at once so a stream handler can finish.
		// With onStart set the caller manages stdin itself (SendInput/EOF).
		if onStart == nil {
			_ = s.pipe.SendMessage(sctx, Pack(Input{ID: id, EOF: true}.Encode()))
		}
	} else {
		ictx, icancel := context.WithCancel(ctx)
		defer icancel()
		go func() {
			defer func() {
				// Best effort: never leave the remote stdin open when we stop
				// streaming (input closed, send failed or call returned). The
				// timeout covers typing the line, not only its acknowledgement.
				// A docked helper is woken first, so that is outside the limit.
				wctx, wc := context.WithTimeout(context.Background(), goodbyeWakeLimit)
				_ = s.ready(wctx)
				wc()
				eofCtx, c := context.WithTimeout(context.Background(), 10*time.Second)
				_ = s.pipe.SendMessage(eofCtx, Pack(Input{ID: id, EOF: true}.Encode()))
				c()
			}()
			for {
				select {
				case line, ok := <-input:
					if !ok {
						return
					}
					if err := s.ready(ictx); err != nil {
						return
					}
					if err := s.pipe.SendMessage(ictx, Pack(Input{ID: id, Data: line}.Encode())); err != nil {
						return
					}
				case <-ictx.Done():
					return
				}
			}
		}()
	}

	t1 := time.Now()
	select {
	case r := <-ch:
		Stats.Since("call.wait", t1)
		return maskResult(op, r), nil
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

// CallStream runs one command and feeds input lines to it while it runs. A nil
// input runs the command without stdin. The helper must have registered op as
// a stream handler.
func (e *RemoteEngine) CallStream(ctx context.Context, op uint8, arg string, input <-chan string) ([]byte, error) {
	r, err := e.s.CallWithInput(ctx, op, arg, input)
	if err != nil {
		return nil, err
	}
	if !r.OK {
		return nil, errors.New(string(r.Data))
	}
	return r.Data, nil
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

// Has reports whether op is registered (as a normal or a stream handler),
// that is, whether the helper would run it.
func (e *Executor) Has(op uint8) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.ops[op] != nil || e.streams[op] != nil
}
