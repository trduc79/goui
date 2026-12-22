package rdpbridge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// startHelper runs the handshake + serve loop in the background and reports the
// session id it bound.
func startHelper(ctx context.Context, pipe *MessagePipe, exec *Executor, sidOut chan<- string) {
	go func() {
		sid, err := HelperHandshake(ctx, pipe, Hello{Host: "RDP-01", User: "edwin", Caps: 1 | HelloCapLowerLines, Ver: 1})
		if err != nil {
			sidOut <- ""
			return
		}
		sidOut <- sid
		_ = HelperServe(ctx, pipe, exec)
	}()
}

func TestSessionHandshakeAndRemoteEngine(t *testing.T) {
	a, b, stop := NewLoopback(FaultConfig{Seed: 5})
	defer stop()
	la := NewLink(a, LinkOptions{Retransmit: 5 * time.Millisecond})
	lb := NewLink(b, LinkOptions{Retransmit: 5 * time.Millisecond})
	defer la.Close()
	defer lb.Close()
	hostPipe := NewMessagePipe(la, 64)
	helperPipe := NewMessagePipe(lb, 64)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	exec := NewExecutor()
	exec.Register(ExecReadFile, func(_ context.Context, arg string) ([]byte, error) {
		return []byte("contents of " + arg), nil
	})
	exec.Register(ExecType, func(_ context.Context, _ string) ([]byte, error) { return nil, nil })

	sidOut := make(chan string, 1)
	startHelper(ctx, helperPipe, exec, sidOut)

	hs, err := HostConnect(ctx, hostPipe, func(h Hello) bool { return h.Host == "RDP-01" })
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer hs.Close()

	helperSID := <-sidOut
	if helperSID == "" || hs.SID() != helperSID {
		t.Fatalf("session id mismatch: host %q helper %q", hs.SID(), helperSID)
	}
	if !hs.HelperSupportsLowerLines() {
		t.Fatal("the lower-lines capability was not propagated")
	}

	eng := NewRemoteEngine(hs)

	// Registered op succeeds and runs inside the "session".
	data, err := eng.ReadFile(ctx, `C:\logs\deploy.log`)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if want := `contents of C:\logs\deploy.log`; string(data) != want {
		t.Fatalf("ReadFile = %q want %q", data, want)
	}

	// A registered no-result op works.
	if err := eng.Type(ctx, "hello"); err != nil {
		t.Fatalf("Type: %v", err)
	}

	// An unregistered op is refused by the allowlist, surfaced as an error.
	_, err = eng.Query(ctx, "button:OK")
	if err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("expected not-allowed error, got %v", err)
	}
}

func TestExecutorAllowlist(t *testing.T) {
	exec := NewExecutor()
	if _, err := exec.run(context.Background(), ExecClick, "x"); !errors.Is(err, ErrOpNotAllowed) {
		t.Fatalf("unregistered op: got %v", err)
	}
	exec.Register(ExecClick, func(_ context.Context, _ string) ([]byte, error) { return []byte("ok"), nil })
	if out, err := exec.run(context.Background(), ExecClick, "x"); err != nil || string(out) != "ok" {
		t.Fatalf("registered op: out=%q err=%v", out, err)
	}
}

func TestHelperIdempotentDispatch(t *testing.T) {
	var calls int32
	exec := NewExecutor()
	exec.Register(ExecReadFile, func(_ context.Context, _ string) ([]byte, error) {
		atomic.AddInt32(&calls, 1)
		return []byte("value"), nil
	})
	h := newHelperState(exec)
	e := Exec{ID: 7, Op: ExecReadFile, Arg: "x"}

	p1 := h.handle(context.Background(), e)
	p2 := h.handle(context.Background(), e) // same id: must be served from cache
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("handler ran %d times, want 1", got)
	}
	if !bytes.Equal(p1, p2) {
		t.Fatal("cached result differs from original")
	}

	// A different id runs the handler again.
	h.handle(context.Background(), Exec{ID: 8, Op: ExecReadFile, Arg: "y"})
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("handler ran %d times, want 2", got)
	}
}

func TestHostConnectRejects(t *testing.T) {
	a, b, stop := NewLoopback(FaultConfig{})
	defer stop()
	la := NewLink(a, LinkOptions{Retransmit: 5 * time.Millisecond})
	lb := NewLink(b, LinkOptions{Retransmit: 5 * time.Millisecond})
	defer la.Close()
	defer lb.Close()
	hostPipe := NewMessagePipe(la, 64)
	helperPipe := NewMessagePipe(lb, 64)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	go func() { _, _ = HelperHandshake(ctx, helperPipe, Hello{Host: "EVIL", Ver: 1}) }()

	_, err := HostConnect(ctx, hostPipe, func(h Hello) bool { return h.Host == "RDP-01" })
	if !errors.Is(err, ErrRejected) {
		t.Fatalf("expected ErrRejected, got %v", err)
	}
}

// dropAcks discards every frame that carries no data, so the peer never gets an
// acknowledgement from this end.
type dropAcks struct{ Transport }

func (d dropAcks) WriteFrame(ctx context.Context, f []byte) error {
	if fr, err := decodeFrame(f); err == nil && !fr.isData() {
		return nil
	}
	return d.Transport.WriteFrame(ctx, f)
}

// A helper whose last result is never acknowledged must still read the host's
// goodbye and leave, instead of retrying the result forever and ignoring it.
func TestHelperServeHearsGoodbyeWhileResultUnacked(t *testing.T) {
	a, b, closeFn := NewLoopback(FaultConfig{})
	defer closeFn()
	opt := LinkOptions{Retransmit: 5 * time.Millisecond, BatchWait: 30 * time.Millisecond}
	host := NewLink(dropAcks{a}, opt)
	helper := NewLink(b, opt)
	defer host.Close()
	defer helper.Close()
	hostPipe := NewMessagePipe(host, 20)
	helperPipe := NewMessagePipe(helper, 20)

	exec := NewExecutor()
	exec.Register(ExecReadFile, func(context.Context, string) ([]byte, error) { return make([]byte, 200), nil })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- HelperServe(ctx, helperPipe, exec) }()

	if err := hostPipe.SendMessage(ctx, Pack(Exec{ID: 1, Op: ExecReadFile}.Encode())); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond) // the result is on its way and will never be acked
	if err := hostPipe.SendMessage(ctx, Pack([]byte{OpBye})); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrSessionBye) {
			t.Fatalf("HelperServe returned %v, want ErrSessionBye", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("helper stayed stuck sending its result and never heard the goodbye")
	}
	for i := 0; exec.Busy(); i++ {
		if i > 100 {
			t.Fatal("executor still busy after the goodbye")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// helperPipePair wires a host and helper pipe over the in-memory loopback.
func helperPipePair(t *testing.T) (hostPipe, helperPipe *MessagePipe) {
	t.Helper()
	a, b, stop := NewLoopback(FaultConfig{})
	t.Cleanup(stop)
	opt := LinkOptions{Retransmit: 5 * time.Millisecond}
	host := NewLink(a, opt)
	helper := NewLink(b, opt)
	t.Cleanup(func() { host.Close(); helper.Close() })
	return NewMessagePipe(host, 64), NewMessagePipe(helper, 64)
}

func TestHelperServeRunsCommandsInParallel(t *testing.T) {
	hostPipe, helperPipe := helperPipePair(t)
	exec := NewExecutor()
	exec.SetMaxParallel(2)
	reached := make(chan struct{}, 2)
	release := make(chan struct{})
	exec.Register(ExecReadFile, func(ctx context.Context, arg string) ([]byte, error) {
		reached <- struct{}{}
		select {
		case <-release:
			return []byte("done:" + arg), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- HelperServe(ctx, helperPipe, exec) }()

	for id, arg := range []string{"a", "b"} {
		if err := hostPipe.SendMessage(ctx, Pack(Exec{ID: uint32(id + 1), Op: ExecReadFile, Arg: arg}.Encode())); err != nil {
			t.Fatal(err)
		}
	}
	// Both handlers must run at the same time: a serialized helper would only
	// reach the first one before the release.
	for i := 0; i < 2; i++ {
		select {
		case <-reached:
		case <-time.After(3 * time.Second):
			t.Fatalf("only %d command(s) ran concurrently", i)
		}
	}
	close(release)
	got := map[uint32]string{}
	for len(got) < 2 {
		raw, err := hostPipe.ReceiveMessage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		msg, _ := Unpack(raw)
		r, err := DecodeResult(msg)
		if err != nil {
			t.Fatal(err)
		}
		if !r.OK {
			t.Fatalf("result %d not ok: %s", r.ID, r.Data)
		}
		got[r.ID] = string(r.Data)
	}
	if got[1] != "done:a" || got[2] != "done:b" {
		t.Fatalf("results = %v (a result was delivered for the wrong id)", got)
	}
	cancel()
	<-done
}

func TestHelperServeDefaultIsSequential(t *testing.T) {
	hostPipe, helperPipe := helperPipePair(t)
	exec := NewExecutor() // default MaxParallel is 1
	reached := make(chan struct{}, 2)
	release := make(chan struct{})
	exec.Register(ExecReadFile, func(context.Context, string) ([]byte, error) {
		reached <- struct{}{}
		<-release
		return nil, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- HelperServe(ctx, helperPipe, exec) }()

	for id := uint32(1); id <= 2; id++ {
		if err := hostPipe.SendMessage(ctx, Pack(Exec{ID: id, Op: ExecReadFile}.Encode())); err != nil {
			t.Fatal(err)
		}
	}
	<-reached
	select {
	case <-reached:
		t.Fatal("second command ran while the first was still blocked")
	case <-time.After(250 * time.Millisecond):
	}
	close(release)
	select { // the second command now runs
	case <-reached:
	case <-time.After(3 * time.Second):
		t.Fatal("second command never ran")
	}
	cancel()
	<-done
}

func TestHelperIdempotentDispatchConcurrent(t *testing.T) {
	var calls int32
	exec := NewExecutor()
	block := make(chan struct{})
	exec.Register(ExecReadFile, func(context.Context, string) ([]byte, error) {
		atomic.AddInt32(&calls, 1)
		<-block
		return []byte("value"), nil
	})
	h := newHelperState(exec)
	var wg sync.WaitGroup
	outs := make([][]byte, 2)
	for i := range outs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			outs[i] = h.handle(context.Background(), Exec{ID: 9, Op: ExecReadFile})
		}(i)
	}
	time.Sleep(100 * time.Millisecond) // let both callers reach handle
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("handler ran %d times while the first was still blocked, want 1", got)
	}
	close(block)
	wg.Wait()
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("handler ran %d times, want 1", got)
	}
	if !bytes.Equal(outs[0], outs[1]) {
		t.Fatal("duplicate callers got different results")
	}
}

func TestHelperServePreservesArrivalOrder(t *testing.T) {
	// One OS thread makes the old goroutine-per-command dispatcher reorder
	// reliably, so this test actually guards the regression.
	prev := runtime.GOMAXPROCS(1)
	t.Cleanup(func() { runtime.GOMAXPROCS(prev) })
	hostPipe, helperPipe := helperPipePair(t)
	exec := NewExecutor() // sequential: order must be exactly arrival order
	var mu sync.Mutex
	var order []string
	exec.Register(ExecReadFile, func(context.Context, string) ([]byte, error) {
		return nil, nil
	})
	exec.Register(ExecType, func(_ context.Context, arg string) ([]byte, error) {
		mu.Lock()
		order = append(order, arg)
		mu.Unlock()
		time.Sleep(time.Millisecond) // encourage reordering in a broken dispatcher
		return nil, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- HelperServe(ctx, helperPipe, exec) }()

	const n = 50
	for i := 0; i < n; i++ {
		if err := hostPipe.SendMessage(ctx, Pack(Exec{ID: uint32(i + 1), Op: ExecType, Arg: fmt.Sprint(i)}.Encode())); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < n; i++ {
		if _, err := hostPipe.ReceiveMessage(ctx); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	got := append([]string(nil), order...)
	mu.Unlock()
	if len(got) != n {
		t.Fatalf("ran %d commands, want %d", len(got), n)
	}
	for i, v := range got {
		if v != fmt.Sprint(i) {
			t.Fatalf("execution %d was command %q: arrival order not preserved (first reorder at %d)", i, v, i)
		}
	}
	cancel()
	<-done
}

// Close runs the before-bye hooks while the helper is still in the session
// (ConnectHost switches the typer there, before the goodbye is typed), and
// before the close hooks.
func TestHostCloseRunsBeforeByeHooksFirst(t *testing.T) {
	a, b, stop := NewLoopback(FaultConfig{Seed: 7})
	defer stop()
	la := NewLink(a, LinkOptions{Retransmit: 5 * time.Millisecond})
	lb := NewLink(b, LinkOptions{Retransmit: 5 * time.Millisecond})
	defer la.Close()
	defer lb.Close()
	hostPipe := NewMessagePipe(la, 64)
	helperPipe := NewMessagePipe(lb, 64)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	left := make(chan struct{})
	var helperErr error
	go func() {
		defer close(left)
		if _, err := HelperHandshake(ctx, helperPipe, Hello{Host: "RDP-01", Caps: HelloCapLowerLines, Ver: 1}); err != nil {
			helperErr = err
			return
		}
		helperErr = HelperServe(ctx, helperPipe, NewExecutor())
	}()
	hs, err := HostConnect(ctx, hostPipe, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}

	var order []string // Close runs every hook on this goroutine
	hs.OnClose(func() { order = append(order, "close") })
	hs.OnBeforeBye(func() {
		select {
		case <-left:
			t.Error("the helper had already left when the before-bye hook ran")
		default:
		}
		order = append(order, "before-bye")
	})
	if err := hs.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case <-left:
	case <-ctx.Done():
		t.Fatal("the helper never heard the goodbye")
	}
	if !errors.Is(helperErr, ErrSessionBye) {
		t.Fatalf("helper ended with %v, want ErrSessionBye", helperErr)
	}
	if got := strings.Join(order, ","); got != "before-bye,close" {
		t.Fatalf("hooks ran as %q, want before-bye,close", got)
	}
}

func TestHelperServeNoRunAfterBye(t *testing.T) {
	prev := runtime.GOMAXPROCS(1)
	t.Cleanup(func() { runtime.GOMAXPROCS(prev) })
	hostPipe, helperPipe := helperPipePair(t)
	exec := NewExecutor()
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	exec.Register(ExecReadFile, func(context.Context, string) ([]byte, error) {
		started <- struct{}{}
		<-release
		return nil, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- HelperServe(ctx, helperPipe, exec) }()

	if err := hostPipe.SendMessage(ctx, Pack(Exec{ID: 1, Op: ExecReadFile}.Encode())); err != nil {
		t.Fatal(err)
	}
	<-started
	for id := uint32(2); id <= 3; id++ {
		if err := hostPipe.SendMessage(ctx, Pack(Exec{ID: id, Op: ExecReadFile}.Encode())); err != nil {
			t.Fatal(err)
		}
	}
	if err := hostPipe.SendMessage(ctx, Pack([]byte{OpBye})); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrSessionBye) {
			t.Fatalf("HelperServe returned %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("HelperServe did not return on goodbye")
	}
	close(release)
	select {
	case <-started:
		t.Fatal("a queued command started after the goodbye")
	case <-time.After(300 * time.Millisecond):
	}
}

func TestHelperPanicBecomesErrorResult(t *testing.T) {
	hostPipe, helperPipe := helperPipePair(t)
	exec := NewExecutor()
	exec.Register(ExecReadFile, func(context.Context, string) ([]byte, error) {
		panic("boom")
	})
	exec.Register(ExecType, func(context.Context, string) ([]byte, error) {
		return []byte("still serving"), nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- HelperServe(ctx, helperPipe, exec) }()
	if err := hostPipe.SendMessage(ctx, Pack(Exec{ID: 1, Op: ExecReadFile}.Encode())); err != nil {
		t.Fatal(err)
	}
	raw, err := hostPipe.ReceiveMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	msg, _ := Unpack(raw)
	r, err := DecodeResult(msg)
	if err != nil {
		t.Fatal(err)
	}
	if r.OK || !strings.Contains(string(r.Data), "panic:") {
		t.Fatalf("panic result = ok:%v data:%q", r.OK, r.Data)
	}
	// The helper keeps serving after the panic.
	if err := hostPipe.SendMessage(ctx, Pack(Exec{ID: 2, Op: ExecType}.Encode())); err != nil {
		t.Fatal(err)
	}
	raw, err = hostPipe.ReceiveMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	msg, _ = Unpack(raw)
	r, err = DecodeResult(msg)
	if err != nil || !r.OK || string(r.Data) != "still serving" {
		t.Fatalf("next command = %+v, %v", r, err)
	}
	cancel()
	<-done
}

func TestExecQueueFIFOAndClose(t *testing.T) {
	q := newExecQueue()
	for i := 0; i < 3; i++ {
		q.push(Exec{ID: uint32(i + 1)})
	}
	for i := 0; i < 3; i++ {
		e, ok := q.pop()
		if !ok || e.ID != uint32(i+1) {
			t.Fatalf("pop %d = %+v ok=%v", i, e, ok)
		}
	}
	got := make(chan Exec, 1)
	go func() {
		if e, ok := q.pop(); ok {
			got <- e
		}
	}()
	time.Sleep(50 * time.Millisecond) // the popper is blocked
	q.push(Exec{ID: 9})
	select {
	case e := <-got:
		if e.ID != 9 {
			t.Fatalf("blocked popper got %+v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("push did not wake the blocked popper")
	}
	exited := make(chan struct{})
	go func() {
		_, _ = q.pop()
		close(exited)
	}()
	time.Sleep(50 * time.Millisecond)
	q.close()
	select {
	case <-exited:
	case <-time.After(2 * time.Second):
		t.Fatal("close did not wake the blocked popper")
	}
	q.push(Exec{ID: 10}) // dropped after close
	if _, ok := q.pop(); ok {
		t.Fatal("pop after close returned an item")
	}
}

func TestInputCodec(t *testing.T) {
	for _, in := range []Input{{ID: 7, Data: "hello"}, {ID: 8, EOF: true}, {ID: 9}} {
		got, err := DecodeInput(in.Encode())
		if err != nil || got != in {
			t.Fatalf("roundtrip %+v = %+v, %v", in, got, err)
		}
	}
	if _, err := DecodeInput(Exec{ID: 1}.Encode()); err == nil {
		t.Fatal("decoding an exec as input succeeded")
	}
}

func TestExecutorStreamInput(t *testing.T) {
	exec := NewExecutor()
	exec.RegisterStream(ExecType, func(_ context.Context, arg string, stdin <-chan string) ([]byte, error) {
		var lines []string
		for line := range stdin {
			lines = append(lines, line)
		}
		return []byte(arg + ":" + strings.Join(lines, ",")), nil
	})
	h := newHelperState(exec)
	// Input and EOF that arrive before the command starts are buffered.
	if !h.in.deliverInput(5, "early") || !h.in.deliverEOF(5) {
		t.Fatal("early input/EOF refused")
	}
	if h.in.deliverInput(5, "after-eof") {
		t.Fatal("input after EOF accepted")
	}
	out, err := h.exec.runInput(context.Background(), h.in, 5, ExecType, "arg")
	if err != nil || string(out) != "arg:early" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	// A non-stream op still runs normally.
	exec.Register(ExecReadFile, func(context.Context, string) ([]byte, error) { return []byte("plain"), nil })
	if out, err := h.exec.runInput(context.Background(), h.in, 7, ExecReadFile, "f"); err != nil || string(out) != "plain" {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestStreamInputClosesOnCancel(t *testing.T) {
	exec := NewExecutor()
	exec.RegisterStream(ExecType, func(_ context.Context, _ string, stdin <-chan string) ([]byte, error) {
		n := 0
		for range stdin {
			n++
		}
		return []byte(fmt.Sprint(n)), nil
	})
	h := newHelperState(exec)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := h.exec.runInput(ctx, h.in, 1, ExecType, "")
		done <- err
	}()
	time.Sleep(50 * time.Millisecond) // the handler is ranging over stdin
	cancel()                          // must close stdin and unblock it
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not return after cancel: stdin was not closed")
	}
}

func TestCallWithInputStreamsInput(t *testing.T) {
	a, b, stop := NewLoopback(FaultConfig{})
	defer stop()
	la := NewLink(a, LinkOptions{Retransmit: 5 * time.Millisecond})
	lb := NewLink(b, LinkOptions{Retransmit: 5 * time.Millisecond})
	defer la.Close()
	defer lb.Close()
	hostPipe := NewMessagePipe(la, 64)
	helperPipe := NewMessagePipe(lb, 64)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	exec := NewExecutor()
	exec.RegisterStream(ExecType, func(_ context.Context, arg string, stdin <-chan string) ([]byte, error) {
		var lines []string
		for line := range stdin {
			lines = append(lines, line)
		}
		return []byte(arg + ":" + strings.Join(lines, ",")), nil
	})
	sidOut := make(chan string, 1)
	startHelper(ctx, helperPipe, exec, sidOut)
	hs, err := HostConnect(ctx, hostPipe, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer hs.Close()
	<-sidOut

	input := make(chan string, 8)
	for _, line := range []string{"a", "b", "c"} {
		input <- line
	}
	close(input)
	data, err := NewRemoteEngine(hs).CallStream(ctx, ExecType, "arg", input)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "arg:a,b,c" {
		t.Fatalf("data = %q", data)
	}
	// nil input closes stdin immediately instead of hanging the command.
	if data, err := NewRemoteEngine(hs).CallStream(ctx, ExecType, "arg", nil); err != nil || string(data) != "arg:" {
		t.Fatalf("nil input = %q, %v", data, err)
	}
}

func TestSendInputToRunningCommand(t *testing.T) {
	a, b, stop := NewLoopback(FaultConfig{})
	defer stop()
	la := NewLink(a, LinkOptions{Retransmit: 5 * time.Millisecond})
	lb := NewLink(b, LinkOptions{Retransmit: 5 * time.Millisecond})
	defer la.Close()
	defer lb.Close()
	hostPipe := NewMessagePipe(la, 64)
	helperPipe := NewMessagePipe(lb, 64)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	exec := NewExecutor()
	exec.RegisterStream(ExecType, func(_ context.Context, arg string, stdin <-chan string) ([]byte, error) {
		var lines []string
		for line := range stdin {
			lines = append(lines, line)
		}
		return []byte(arg + ":" + strings.Join(lines, ",")), nil
	})
	sidOut := make(chan string, 1)
	startHelper(ctx, helperPipe, exec, sidOut)
	hs, err := HostConnect(ctx, hostPipe, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer hs.Close()
	<-sidOut

	idOut := make(chan uint32, 1)
	done := make(chan struct{})
	var data []byte
	var callErr error
	go func() {
		defer close(done)
		r, err := hs.CallWithInputStream(ctx, ExecType, "arg", nil, func(id uint32) { idOut <- id })
		callErr, data = err, r.Data
	}()
	id := <-idOut
	for _, line := range []string{"x", "y"} {
		if err := hs.SendInput(ctx, id, line); err != nil {
			t.Fatal(err)
		}
	}
	if err := hs.SendInputEOF(ctx, id); err != nil {
		t.Fatal(err)
	}
	<-done
	if callErr != nil {
		t.Fatal(callErr)
	}
	if string(data) != "arg:x,y" {
		t.Fatalf("data = %q", data)
	}
}
