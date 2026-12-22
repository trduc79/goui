package rdpbridge

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestDrivesWindows(t *testing.T) {
	for _, op := range []uint8{ExecAppAct, ExecAppSnapshot, ExecTeams, ExecPlugin, ExecRestart, ExecClick, ExecType, ExecKey, ExecQuery, ExecScreenshot, 0x7F} {
		if !DrivesWindows(op) {
			t.Errorf("op %#x does not count as driving windows", op)
		}
	}
	for _, op := range []uint8{ExecNop, ExecReadFile, ExecWriteFile, ExecLinkPing, ExecAppList, ExecPS, ExecPSStream, ExecCmd, ExecAz, ExecCtx, ExecRecipe, ExecSQL, ExecJob, ExecDisk} {
		if DrivesWindows(op) {
			t.Errorf("op %#x counts as driving windows", op)
		}
	}
}

// hookLog records the work hook's calls.
type hookLog struct {
	mu  sync.Mutex
	got []bool
}

func (h *hookLog) add(working bool) {
	h.mu.Lock()
	h.got = append(h.got, working)
	h.mu.Unlock()
}

func (h *hookLog) sawWorking() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, w := range h.got {
		if w {
			return true
		}
	}
	return false
}

// blockingOp registers op with a handler that reports its start on started
// and returns when release is closed.
func blockingOp(e *Executor, op uint8, started chan<- uint8, release <-chan struct{}) {
	e.Register(op, func(ctx context.Context, arg string) ([]byte, error) {
		started <- op
		select {
		case <-release:
			return []byte("ok"), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
}

func windowExecutor(hook *hookLog) *Executor {
	e := NewExecutor()
	e.SetMaxParallel(2)
	e.SetWindowOps(DrivesWindows)
	e.SetWorkHook(hook.add)
	return e
}

func waitStart(t *testing.T, started <-chan uint8, want uint8) {
	t.Helper()
	select {
	case op := <-started:
		if op != want {
			t.Fatalf("op %#x started, want %#x", op, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("op %#x did not start", want)
	}
}

func noStart(t *testing.T, started <-chan uint8, why string) {
	t.Helper()
	select {
	case op := <-started:
		t.Fatalf("op %#x started: %s", op, why)
	case <-time.After(150 * time.Millisecond):
	}
}

// TestWindowlessOpsOverlapAndStayBlack: two shell commands run at once and
// never turn the code yellow.
func TestWindowlessOpsOverlapAndStayBlack(t *testing.T) {
	var hook hookLog
	e := windowExecutor(&hook)
	started := make(chan uint8, 4)
	release := make(chan struct{})
	blockingOp(e, ExecPS, started, release)
	blockingOp(e, ExecAz, started, release)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, op := range []uint8{ExecPS, ExecAz} {
		wg.Add(1)
		go func(op uint8) {
			defer wg.Done()
			if _, err := e.Call(ctx, op, ""); err != nil {
				t.Errorf("op %#x: %v", op, err)
			}
		}(op)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatalf("only %d windowless command(s) ran at once", i)
		}
	}
	if !e.Busy() {
		t.Error("the executor is not busy while two commands run")
	}
	close(release)
	wg.Wait()
	if hook.sawWorking() {
		t.Errorf("a windowless command turned the work hook on: %v", hook.got)
	}
}

// TestWindowOpRunsAlone: an act that arrives while a shell runs turns the code
// yellow at once, waits for the shell, and holds a later shell back until it
// is done.
func TestWindowOpRunsAlone(t *testing.T) {
	var hook hookLog
	e := windowExecutor(&hook)
	started := make(chan uint8, 4)
	releasePS := make(chan struct{})
	releaseAct := make(chan struct{})
	blockingOp(e, ExecPS, started, releasePS)
	blockingOp(e, ExecAppAct, started, releaseAct)
	blockingOp(e, ExecSQL, started, releasePS)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	call := func(op uint8, wg *sync.WaitGroup) {
		defer wg.Done()
		if _, err := e.Call(ctx, op, ""); err != nil {
			t.Errorf("op %#x: %v", op, err)
		}
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go call(ExecPS, &wg)
	waitStart(t, started, ExecPS)

	wg.Add(1)
	go call(ExecAppAct, &wg)
	deadline := time.Now().Add(3 * time.Second)
	for !hook.sawWorking() {
		if time.Now().After(deadline) {
			t.Fatal("the act did not turn the work hook on while it waited")
		}
		time.Sleep(10 * time.Millisecond)
	}
	noStart(t, started, "the act must wait for the running shell")

	// The act is waiting for its slots: a later shell must not slip in
	// beside the running one once the act holds the gate.
	time.Sleep(50 * time.Millisecond)
	wg.Add(1)
	go call(ExecSQL, &wg)
	close(releasePS) // the first shell ends; the act takes every slot
	waitStart(t, started, ExecAppAct)
	noStart(t, started, "a shell must wait while the act runs")
	close(releaseAct)
	waitStart(t, started, ExecSQL)
	wg.Wait()
	hook.mu.Lock()
	last := hook.got[len(hook.got)-1]
	hook.mu.Unlock()
	if last {
		t.Error("the work hook is still on after the act")
	}
}

// TestWindowOpWaitCancelled: an act cancelled while it waits gives its slots
// and the gate back, so the next act runs.
func TestWindowOpWaitCancelled(t *testing.T) {
	var hook hookLog
	e := windowExecutor(&hook)
	started := make(chan uint8, 4)
	release := make(chan struct{})
	blockingOp(e, ExecPS, started, release)
	blockingOp(e, ExecAppAct, started, release)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = e.Call(ctx, ExecPS, "")
	}()
	waitStart(t, started, ExecPS)

	actCtx, actCancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer actCancel()
	if _, err := e.Call(actCtx, ExecAppAct, ""); err == nil {
		t.Fatal("an act waiting behind a shell ran anyway")
	}
	close(release)
	<-done
	got := make(chan error, 1)
	go func() {
		_, err := e.Call(ctx, ExecAppAct, "")
		got <- err
	}()
	waitStart(t, started, ExecAppAct)
	if err := <-got; err != nil {
		t.Fatalf("the next act: %v", err)
	}
	if e.working.Load() != 0 {
		t.Errorf("working is %d after every command ended", e.working.Load())
	}
}
