package jobs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func testScheduler(t *testing.T, opts Options) *Scheduler {
	t.Helper()
	s := New(opts)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.Shutdown(ctx); err != nil {
			t.Errorf("shutdown: %v", err)
		}
	})
	return s
}

func waitStarted(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("job did not start")
	}
}

func assertNotStarted(t *testing.T, ch <-chan struct{}, label string) {
	t.Helper()
	select {
	case <-ch:
		t.Fatalf("%s started unexpectedly", label)
	case <-time.After(60 * time.Millisecond):
	}
}

// blockingRun signals started, then blocks until release or cancellation.
func blockingRun(started, release chan struct{}, result any) func(context.Context, <-chan Input) (any, error) {
	return func(ctx context.Context, _ <-chan Input) (any, error) {
		close(started)
		select {
		case <-release:
			return result, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func TestForegroundDrainsAndBlocks(t *testing.T) {
	s := testScheduler(t, Options{MaxParallel: 2})

	bg1Started, bg1Release := make(chan struct{}), make(chan struct{})
	bg1, err := s.Submit(Spec{Name: "bg1", Access: Exclusive, Resources: []Resource{"app:x"},
		Run: blockingRun(bg1Started, bg1Release, nil)})
	if err != nil {
		t.Fatal(err)
	}
	waitStarted(t, bg1Started)

	fgStarted, fgRelease := make(chan struct{}), make(chan struct{})
	fg, err := s.Submit(Spec{Name: "fg", Mode: Foreground, Resources: []Resource{"app:x"},
		Run: blockingRun(fgStarted, fgRelease, nil)})
	if err != nil {
		t.Fatal(err)
	}
	bg2Started, bg2Release := make(chan struct{}), make(chan struct{})
	bg2, err := s.Submit(Spec{Name: "bg2", Access: Exclusive, Resources: []Resource{"app:y"},
		Run: blockingRun(bg2Started, bg2Release, nil)})
	if err != nil {
		t.Fatal(err)
	}

	assertNotStarted(t, fgStarted, "foreground while background runs")
	close(bg1Release)
	waitStarted(t, fgStarted)
	assertNotStarted(t, bg2Started, "background while foreground runs")
	close(fgRelease)
	waitStarted(t, bg2Started)
	close(bg2Release)

	ctx := context.Background()
	for _, j := range []*Job{bg1, fg, bg2} {
		if _, err := j.Wait(ctx); err != nil {
			t.Fatalf("job %d: %v", j.ID(), err)
		}
	}
	st := s.Status()
	if st.Totals.Done != 3 || len(st.Running) != 0 {
		t.Fatalf("status = %+v", st)
	}
}

func TestBackgroundParallelismAndResourceConflict(t *testing.T) {
	s := testScheduler(t, Options{MaxParallel: 2})

	aStarted, aRelease := make(chan struct{}), make(chan struct{})
	a, _ := s.Submit(Spec{Name: "a", Access: Exclusive, Resources: []Resource{"app:x"},
		Run: blockingRun(aStarted, aRelease, nil)})
	waitStarted(t, aStarted)

	bStarted, bRelease := make(chan struct{}), make(chan struct{})
	b, _ := s.Submit(Spec{Name: "b", Access: Exclusive, Resources: []Resource{"app:y"},
		Run: blockingRun(bStarted, bRelease, nil)})
	waitStarted(t, bStarted) // parallel slot and disjoint resource

	cStarted, cRelease := make(chan struct{}), make(chan struct{})
	c, _ := s.Submit(Spec{Name: "c", Access: Exclusive, Resources: []Resource{"app:x"},
		Run: blockingRun(cStarted, cRelease, nil)})
	assertNotStarted(t, cStarted, "c (conflicts with a and no free slot)")

	close(aRelease)
	waitStarted(t, cStarted) // slot freed and resource released
	close(bRelease)
	close(cRelease)
	for _, j := range []*Job{a, b, c} {
		if _, err := j.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSharedReadersAndExclusiveWriter(t *testing.T) {
	s := testScheduler(t, Options{MaxParallel: 3})

	r1Started, r1Release := make(chan struct{}), make(chan struct{})
	r1, _ := s.Submit(Spec{Name: "r1", Access: Shared, Resources: []Resource{"window:1"},
		Run: blockingRun(r1Started, r1Release, nil)})
	waitStarted(t, r1Started)

	r2Started, r2Release := make(chan struct{}), make(chan struct{})
	r2, _ := s.Submit(Spec{Name: "r2", Access: Shared, Resources: []Resource{"window:1"},
		Run: blockingRun(r2Started, r2Release, nil)})
	waitStarted(t, r2Started) // readers share

	wStarted, wRelease := make(chan struct{}), make(chan struct{})
	w, _ := s.Submit(Spec{Name: "w", Access: Exclusive, Resources: []Resource{"window:1"},
		Run: blockingRun(wStarted, wRelease, nil)})
	assertNotStarted(t, wStarted, "writer while readers run")

	close(r1Release)
	close(r2Release)
	waitStarted(t, wStarted)
	close(wRelease)
	for _, j := range []*Job{r1, r2, w} {
		if _, err := j.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPriorityOrderWithinLane(t *testing.T) {
	s := testScheduler(t, Options{MaxParallel: 1})

	blockStarted, blockRelease := make(chan struct{}), make(chan struct{})
	blocker, _ := s.Submit(Spec{Name: "blocker", Access: Exclusive, Resources: []Resource{"app:z"},
		Run: blockingRun(blockStarted, blockRelease, nil)})
	waitStarted(t, blockStarted)

	var order []string
	var orderMu sync.Mutex
	mk := func(name string, prio int) *Job {
		started := make(chan struct{})
		j, _ := s.Submit(Spec{Name: name, Priority: prio, Access: Exclusive, Resources: []Resource{"app:z"},
			Run: func(context.Context, <-chan Input) (any, error) {
				orderMu.Lock()
				order = append(order, name)
				orderMu.Unlock()
				close(started)
				return nil, nil
			}})
		return j
	}
	low1 := mk("low1", 0)
	high := mk("high", 5)
	low2 := mk("low2", 0)

	close(blockRelease)
	for _, j := range []*Job{blocker, low1, high, low2} {
		if _, err := j.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"high", "low1", "low2"}
	if len(order) != len(want) {
		t.Fatalf("order = %v", order)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order = %v, want %v", order, want)
		}
	}
}

func TestCancelQueued(t *testing.T) {
	s := testScheduler(t, Options{MaxParallel: 1})
	blockStarted, blockRelease := make(chan struct{}), make(chan struct{})
	if _, err := s.Submit(Spec{Name: "blocker", Access: Exclusive, Resources: []Resource{"app:z"},
		Run: blockingRun(blockStarted, blockRelease, nil)}); err != nil {
		t.Fatal(err)
	}
	waitStarted(t, blockStarted)

	queuedStarted := make(chan struct{})
	queued, err := s.Submit(Spec{Name: "queued", Access: Exclusive, Resources: []Resource{"app:z"},
		Run: func(ctx context.Context, _ <-chan Input) (any, error) {
			close(queuedStarted)
			return nil, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Cancel(queued.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := queued.Wait(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatalf("wait err = %v", err)
	}
	if queued.State() != Canceled {
		t.Fatalf("state = %s", queued.State())
	}
	close(blockRelease)
	assertNotStarted(t, queuedStarted, "cancelled job")
	if err := s.Cancel(9999); err == nil {
		t.Fatal("expected not-found error")
	}
}

func TestCancelRunning(t *testing.T) {
	s := testScheduler(t, Options{MaxParallel: 1})
	started := make(chan struct{})
	j, err := s.Submit(Spec{Name: "runner", Run: func(ctx context.Context, _ <-chan Input) (any, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}})
	if err != nil {
		t.Fatal(err)
	}
	waitStarted(t, started)
	if err := s.Cancel(j.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Wait(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatalf("wait err = %v", err)
	}
	if j.State() != Canceled {
		t.Fatalf("state = %s", j.State())
	}
}

func TestInputDelivery(t *testing.T) {
	s := testScheduler(t, Options{MaxParallel: 2})
	started := make(chan struct{})
	gate := make(chan struct{})
	received := make(chan Input, 8)
	j, err := s.Submit(Spec{Name: "in", InputSafe: true, InputBuffer: 2,
		Run: func(ctx context.Context, in <-chan Input) (any, error) {
			close(started)
			<-gate // let the mailbox fill before consuming
			for v := range in {
				received <- v
				if v.Data == "stop" {
					return "stopped", nil
				}
			}
			return nil, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	waitStarted(t, started)
	if err := j.SendInput("a"); err != nil {
		t.Fatal(err)
	}
	if err := j.SendInput("b"); err != nil {
		t.Fatal(err)
	}
	if err := j.SendInput("overflow"); err == nil {
		t.Fatal("expected mailbox-full error")
	}
	close(gate)
	if v := <-received; v.Data != "a" || v.Seq != 1 {
		t.Fatalf("input = %+v", v)
	}
	if v := <-received; v.Data != "b" || v.Seq != 2 {
		t.Fatalf("input = %+v", v)
	}
	if err := j.SendInput("stop"); err != nil {
		t.Fatal(err)
	}
	res, err := j.Wait(context.Background())
	if err != nil || res != "stopped" {
		t.Fatalf("wait = %v, %v", res, err)
	}
	if err := j.SendInput("late"); err == nil {
		t.Fatal("expected error after finish")
	}

	// A job that is not input-safe refuses input.
	other, _ := s.Submit(Spec{Name: "no-input", Run: func(context.Context, <-chan Input) (any, error) { return nil, nil }})
	_, _ = other.Wait(context.Background())
	if err := other.SendInput("x"); err == nil {
		t.Fatal("expected non-input-safe error")
	}
}

func TestCancelClosesInput(t *testing.T) {
	s := testScheduler(t, Options{MaxParallel: 1})
	started := make(chan struct{})
	exited := make(chan struct{})
	j, err := s.Submit(Spec{Name: "reads-forever", InputSafe: true,
		Run: func(ctx context.Context, in <-chan Input) (any, error) {
			close(started)
			// Deliberately ignores ctx and ranges over input only.
			for range in {
			}
			close(exited)
			return nil, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	waitStarted(t, started)
	if err := s.Cancel(j.ID()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled job did not see its input close")
	}
	if _, err := j.Wait(context.Background()); err == nil {
		t.Fatal("expected cancellation error")
	}
}

func TestStatusView(t *testing.T) {
	s := testScheduler(t, Options{MaxParallel: 1})
	blockStarted, blockRelease := make(chan struct{}), make(chan struct{})
	running, _ := s.Submit(Spec{Name: "running", Access: Exclusive, Resources: []Resource{"app:x"},
		Run: blockingRun(blockStarted, blockRelease, nil)})
	waitStarted(t, blockStarted)
	queued, _ := s.Submit(Spec{Name: "queued", Access: Exclusive, Resources: []Resource{"app:x"},
		Run: func(context.Context, <-chan Input) (any, error) { return nil, nil }})
	fg, _ := s.Submit(Spec{Name: "fg", Mode: Foreground,
		Run: func(context.Context, <-chan Input) (any, error) { return nil, nil }})

	st := s.Status()
	if len(st.Running) != 1 || st.Running[0].ID != running.ID() {
		t.Fatalf("running = %+v", st.Running)
	}
	if len(st.BackgroundQueued) != 1 || st.BackgroundQueued[0].ID != queued.ID() {
		t.Fatalf("bg queued = %+v", st.BackgroundQueued)
	}
	if len(st.ForegroundQueued) != 1 || st.ForegroundQueued[0].ID != fg.ID() {
		t.Fatalf("fg queued = %+v", st.ForegroundQueued)
	}
	if st.Totals.Submitted != 3 {
		t.Fatalf("totals = %+v", st.Totals)
	}
	close(blockRelease)
	_, _ = running.Wait(context.Background())
	_, _ = queued.Wait(context.Background())
	_, _ = fg.Wait(context.Background())
}

// Regression: cancelling a queued foreground job must reschedule the
// background lane, not wait for some other job to finish.
func TestCancelQueuedForegroundUnblocksLane(t *testing.T) {
	s := testScheduler(t, Options{MaxParallel: 2})
	bg1Started, bg1Release := make(chan struct{}), make(chan struct{})
	bg1, _ := s.Submit(Spec{Name: "bg1", Access: Exclusive, Resources: []Resource{"app:x"},
		Run: blockingRun(bg1Started, bg1Release, nil)})
	waitStarted(t, bg1Started)

	fgRelease := make(chan struct{})
	fg, _ := s.Submit(Spec{Name: "fg", Mode: Foreground, Run: blockingRun(make(chan struct{}), fgRelease, nil)})

	bg2Started, bg2Release := make(chan struct{}), make(chan struct{})
	bg2, _ := s.Submit(Spec{Name: "bg2", Access: Exclusive, Resources: []Resource{"app:y"},
		Run: blockingRun(bg2Started, bg2Release, nil)})
	assertNotStarted(t, bg2Started, "bg2 while foreground is pending")

	if err := s.Cancel(fg.ID()); err != nil {
		t.Fatal(err)
	}
	waitStarted(t, bg2Started)
	close(bg1Release)
	close(bg2Release)
	if _, err := bg1.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := bg2.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := fg.Wait(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatalf("foreground wait = %v", err)
	}
}

func TestMaxParallelBound(t *testing.T) {
	s := testScheduler(t, Options{MaxParallel: 2})
	type ent struct{ started, release chan struct{} }
	all := make([]ent, 3)
	for i := range all {
		all[i] = ent{make(chan struct{}), make(chan struct{})}
		en := all[i]
		if _, err := s.Submit(Spec{Name: fmt.Sprintf("j%d", i), Access: Exclusive,
			Resources: []Resource{Resource(fmt.Sprintf("app:%d", i))},
			Run:       blockingRun(en.started, en.release, nil)}); err != nil {
			t.Fatal(err)
		}
	}
	waitStarted(t, all[0].started)
	waitStarted(t, all[1].started)
	assertNotStarted(t, all[2].started, "third job beyond MaxParallel")
	close(all[0].release)
	waitStarted(t, all[2].started)
	close(all[1].release)
	close(all[2].release)
}

func TestSecondForegroundQueued(t *testing.T) {
	s := testScheduler(t, Options{})
	fg1Started, fg1Release := make(chan struct{}), make(chan struct{})
	fg1, _ := s.Submit(Spec{Name: "fg1", Mode: Foreground, Run: blockingRun(fg1Started, fg1Release, nil)})
	waitStarted(t, fg1Started)
	fg2Started, fg2Release := make(chan struct{}), make(chan struct{})
	fg2, _ := s.Submit(Spec{Name: "fg2", Mode: Foreground, Run: blockingRun(fg2Started, fg2Release, nil)})
	assertNotStarted(t, fg2Started, "second foreground while first runs")
	close(fg1Release)
	waitStarted(t, fg2Started)
	close(fg2Release)
	for _, j := range []*Job{fg1, fg2} {
		if _, err := j.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFailedJob(t *testing.T) {
	s := testScheduler(t, Options{})
	boom := errors.New("boom")
	j, _ := s.Submit(Spec{Name: "f", Run: func(context.Context, <-chan Input) (any, error) {
		return "partial", boom
	}})
	res, err := j.Wait(context.Background())
	if !errors.Is(err, boom) || res != "partial" || j.State() != Failed {
		t.Fatalf("wait = %v, %v state=%s", res, err, j.State())
	}
	st := s.Status()
	if st.Totals.Failed != 1 || st.Totals.Done != 0 {
		t.Fatalf("totals = %+v", st.Totals)
	}
}

func TestWaitFinishedWinsOverCancelledContext(t *testing.T) {
	s := testScheduler(t, Options{})
	j, _ := s.Submit(Spec{Name: "q", Run: func(context.Context, <-chan Input) (any, error) {
		return "value", nil
	}})
	if _, err := j.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := j.Wait(ctx)
	if err != nil || res != "value" {
		t.Fatalf("wait = %v, %v", res, err)
	}
}

func TestSendInputNotInputSafeWhileRunning(t *testing.T) {
	s := testScheduler(t, Options{})
	started, release := make(chan struct{}), make(chan struct{})
	j, _ := s.Submit(Spec{Name: "noinput", Run: blockingRun(started, release, nil)})
	waitStarted(t, started)
	if err := j.SendInput("x"); err == nil || !strings.Contains(err.Error(), "does not accept input") {
		t.Fatalf("err = %v", err)
	}
	close(release)
	if _, err := j.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestShutdownCancelsAndCloses(t *testing.T) {
	s := New(Options{MaxParallel: 1})
	started := make(chan struct{})
	running, _ := s.Submit(Spec{Name: "long", Run: func(ctx context.Context, _ <-chan Input) (any, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}})
	waitStarted(t, started)
	queued, _ := s.Submit(Spec{Name: "queued", Run: func(context.Context, <-chan Input) (any, error) {
		return nil, nil
	}})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if queued.State() != Canceled {
		t.Fatalf("queued state = %s", queued.State())
	}
	if _, err := running.Wait(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatalf("running wait = %v", err)
	}
	if _, err := s.Submit(Spec{Name: "late", Run: func(context.Context, <-chan Input) (any, error) {
		return nil, nil
	}}); !errors.Is(err, ErrClosed) {
		t.Fatalf("submit after shutdown = %v", err)
	}
	// A second shutdown reuses the completed waiter.
	if err := s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestStatusEmptyAndOrdered(t *testing.T) {
	s := testScheduler(t, Options{MaxParallel: 2})
	st := s.Status()
	if st.Running == nil || st.ForegroundQueued == nil || st.BackgroundQueued == nil {
		t.Fatalf("empty status has nil slices: %+v", st)
	}
	var releases []chan struct{}
	for i := 0; i < 2; i++ {
		started, release := make(chan struct{}), make(chan struct{})
		releases = append(releases, release)
		if _, err := s.Submit(Spec{Name: "j", Access: Exclusive,
			Resources: []Resource{Resource(fmt.Sprintf("app:%d", i))},
			Run:       blockingRun(started, release, nil)}); err != nil {
			t.Fatal(err)
		}
		waitStarted(t, started)
	}
	st = s.Status()
	if len(st.Running) != 2 || st.Running[0].ID >= st.Running[1].ID {
		t.Fatalf("running not ordered by id: %+v", st.Running)
	}
	for _, r := range releases {
		close(r)
	}
}

func TestCloseInput(t *testing.T) {
	s := testScheduler(t, Options{})
	started := make(chan struct{})
	j, err := s.Submit(Spec{Name: "x", InputSafe: true, Run: func(_ context.Context, in <-chan Input) (any, error) {
		close(started)
		n := 0
		for range in {
			n++
		}
		return n, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	waitStarted(t, started)
	if err := j.SendInput("a"); err != nil {
		t.Fatal(err)
	}
	if err := j.CloseInput(); err != nil {
		t.Fatal(err)
	}
	if err := j.SendInput("b"); err == nil {
		t.Fatal("input after EOF accepted")
	}
	res, err := j.Wait(context.Background())
	if err != nil || res != 1 {
		t.Fatalf("wait = %v, %v", res, err)
	}
	if err := j.CloseInput(); err == nil {
		t.Fatal("close after finish accepted")
	}
}

// TestCloseInputRace runs CloseInput against job completion: j.mu must make
// the mailbox close happen exactly once whatever the order.
func TestCloseInputRace(t *testing.T) {
	s := testScheduler(t, Options{})
	started := make(chan struct{})
	release := make(chan struct{})
	j, err := s.Submit(Spec{Name: "race", InputSafe: true, Run: func(_ context.Context, in <-chan Input) (any, error) {
		close(started)
		<-release
		for range in {
		}
		return nil, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	waitStarted(t, started)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _ = j.CloseInput() }()
	go func() { defer wg.Done(); close(release) }()
	wg.Wait()
	_ = j.CloseInput() // in case the release won the race
	if _, err := j.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// TestSharedListWithExclusiveTarget: remote commands share their session and
// hold their remote target alone; a job exclusive on the session waits for
// them all.
func TestSharedListWithExclusiveTarget(t *testing.T) {
	s := testScheduler(t, Options{MaxParallel: 3})
	remote := func(name, target string, started, release chan struct{}) *Job {
		t.Helper()
		j, err := s.Submit(Spec{Name: name, Access: Exclusive,
			Resources: []Resource{Resource("remote:" + target)}, Shared: []Resource{"session:remote"},
			Run: blockingRun(started, release, nil)})
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	aStarted, aRelease := make(chan struct{}), make(chan struct{})
	a := remote("sql 1", "sql", aStarted, aRelease)
	waitStarted(t, aStarted)
	bStarted, bRelease := make(chan struct{}), make(chan struct{})
	b := remote("ps", "ps", bStarted, bRelease)
	waitStarted(t, bStarted) // another target on the same session overlaps

	cStarted, cRelease := make(chan struct{}), make(chan struct{})
	c := remote("sql 2", "sql", cStarted, cRelease)
	assertNotStarted(t, cStarted, "a second command on the same remote target")

	dStarted, dRelease := make(chan struct{}), make(chan struct{})
	d, _ := s.Submit(Spec{Name: "move the session window", Access: Exclusive,
		Resources: []Resource{"session:remote"}, Run: blockingRun(dStarted, dRelease, nil)})
	assertNotStarted(t, dStarted, "an exclusive session job while remote commands run")

	close(aRelease)
	waitStarted(t, cStarted)
	assertNotStarted(t, dStarted, "an exclusive session job while remote commands still run")
	close(bRelease)
	close(cRelease)
	waitStarted(t, dStarted)
	close(dRelease)
	for _, j := range []*Job{a, b, c, d} {
		if _, err := j.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if info := a.info(); len(info.Shared) != 1 || info.Shared[0] != "session:remote" {
		t.Errorf("JobInfo.Shared = %v, want [session:remote]", info.Shared)
	}
}
