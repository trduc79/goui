package rdpbridge

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// startHelper runs the handshake + serve loop in the background and reports the
// session id it bound.
func startHelper(ctx context.Context, pipe *MessagePipe, exec *Executor, sidOut chan<- string) {
	go func() {
		sid, err := HelperHandshake(ctx, pipe, Hello{Host: "RDP-01", User: "edwin", Caps: 1, Ver: 1})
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
