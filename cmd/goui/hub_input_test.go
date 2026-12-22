//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"goui/internal/rdpbridge"
)

type fakeSender struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeSender) SendInput(_ context.Context, id uint32, data string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf("%d:%s", id, data))
	return nil
}

func (f *fakeSender) SendInputEOF(_ context.Context, id uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf("%d:EOF", id))
	return nil
}

func (f *fakeSender) snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestHubInputEarlyThenDelivered(t *testing.T) {
	h := &hubServer{}
	// Before a call runs, input is buffered per call token.
	if rep := h.handleInput(hubRequest{Call: "t1", Data: "early1"}); !rep.OK {
		t.Fatalf("early input: %+v", rep)
	}
	if rep := h.handleInput(hubRequest{Call: "t2", Data: "early2"}); !rep.OK {
		t.Fatalf("early input: %+v", rep)
	}
	inCh := h.beginInput("t1")
	select {
	case item := <-inCh:
		if item.data != "early1" || item.eof {
			t.Fatalf("flushed item = %+v", item)
		}
	case <-time.After(time.Second):
		t.Fatal("early input was not flushed")
	}
	select {
	case item := <-inCh:
		t.Fatalf("another call's early input leaked in: %+v", item)
	default:
	}
	// While t1 runs, input for t2 is buffered for t2 (not delivered to t1).
	if rep := h.handleInput(hubRequest{Call: "t2", Data: "queued"}); !rep.OK {
		t.Fatalf("input for queued call: %+v", rep)
	}
	select {
	case item := <-inCh:
		t.Fatalf("queued input leaked into the running call: %+v", item)
	default:
	}
	if rep := h.handleInput(hubRequest{Call: "t1", Data: "live"}); !rep.OK {
		t.Fatalf("live input: %+v", rep)
	}
	if item := <-inCh; item.data != "live" {
		t.Fatalf("live item = %+v", item)
	}
	if rep := h.handleInput(hubRequest{Call: "t1", EOF: true}); !rep.OK {
		t.Fatalf("eof: %+v", rep)
	}
	if item := <-inCh; !item.eof {
		t.Fatalf("eof item = %+v", item)
	}
	h.endInput("t1", inCh)
	if _, ok := <-inCh; ok {
		t.Fatal("input channel not closed")
	}
	inCh2 := h.beginInput("t2")
	if item := <-inCh2; item.data != "early2" {
		t.Fatalf("t2 early item = %+v", item)
	}
	h.endInput("t2", inCh2)
}

func TestHubInputPumpBuffersUntilID(t *testing.T) {
	f := &fakeSender{}
	inCh := make(chan execInput, 8)
	idCh := make(chan uint32, 1)
	done := make(chan struct{})
	go inputPump(context.Background(), f, inCh, idCh, done)

	inCh <- execInput{data: "a"}
	inCh <- execInput{data: "b"}
	time.Sleep(50 * time.Millisecond)
	if got := f.snapshot(); len(got) != 0 {
		t.Fatalf("delivered before the exec id was known: %v", got)
	}
	idCh <- 7
	waitFor(t, "buffered delivery", func() bool { return len(f.snapshot()) == 2 })
	inCh <- execInput{data: "c"}
	waitFor(t, "live delivery", func() bool { return len(f.snapshot()) == 3 })
	close(inCh)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("pump did not stop")
	}
	got := f.snapshot()
	want := []string{"7:a", "7:b", "7:c", "7:EOF"}
	if len(got) != len(want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("calls = %v, want %v", got, want)
		}
	}
}

func TestHubInputBufferFull(t *testing.T) {
	h := &hubServer{}
	for i := 0; i < inputQueueSize; i++ {
		if rep := h.handleInput(hubRequest{Call: "t1", Data: "x"}); !rep.OK {
			t.Fatalf("input %d: %+v", i, rep)
		}
	}
	if rep := h.handleInput(hubRequest{Call: "t1", Data: "overflow"}); rep.OK {
		t.Fatal("overflow accepted")
	}
}

func TestStdinIsPiped(t *testing.T) {
	f, err := os.CreateTemp("", "goui-stdin")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if !stdinIsPiped(f) { // a regular file is redirected input
		t.Error("regular file should look piped")
	}
	dev, err := os.OpenFile("NUL", os.O_RDONLY, 0)
	if err != nil {
		t.Skipf("cannot open NUL: %v", err)
	}
	defer dev.Close()
	if stdinIsPiped(dev) {
		t.Error("console device should not look piped")
	}
}

func TestStdinLines(t *testing.T) {
	var got []string
	for line := range stdinLines(strings.NewReader("a\nb\n")) {
		got = append(got, line)
	}
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("lines = %v", got)
	}
}

func TestForwardInput(t *testing.T) {
	lines := make(chan string, 3)
	lines <- "a"
	lines <- "b"
	close(lines)
	var got []string
	forwardInput(context.Background(), lines, func(line string, eof bool) error {
		if eof {
			got = append(got, "EOF")
		} else {
			got = append(got, line)
		}
		return nil
	})
	want := []string{"a", "b", "EOF"}
	if len(got) != len(want) {
		t.Fatalf("sent = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sent = %v, want %v", got, want)
		}
	}
}

func TestForwardInputStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	lines := make(chan string)
	sent := make(chan string, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		forwardInput(ctx, lines, func(line string, _ bool) error { sent <- line; return nil })
	}()
	lines <- "x"
	<-sent
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("forwarder ignored cancellation")
	}
}

func TestForwardInputStopsOnSendError(t *testing.T) {
	lines := make(chan string, 2)
	lines <- "a"
	lines <- "b"
	calls := 0
	forwardInput(context.Background(), lines, func(string, bool) error {
		calls++
		return errors.New("hub gone")
	})
	if calls != 1 {
		t.Fatalf("kept sending after an error: %d calls", calls)
	}
}

func TestHubInputForQueuedCallBuffered(t *testing.T) {
	h := &hubServer{}
	inCh1 := h.beginInput("t1")
	// Input for a call that is queued behind t1 is buffered, not refused.
	if rep := h.handleInput(hubRequest{Call: "t2", Data: "queued"}); !rep.OK {
		t.Fatalf("queued call input: %+v", rep)
	}
	select {
	case item := <-inCh1:
		t.Fatalf("queued input leaked into the running call: %+v", item)
	default:
	}
	h.endInput("t1", inCh1)
	// Late input for the ended call is refused, not buffered forever.
	if rep := h.handleInput(hubRequest{Call: "t1", Data: "late"}); rep.OK {
		t.Fatal("late input for a finished call accepted")
	}
	inCh2 := h.beginInput("t2")
	if item := <-inCh2; item.data != "queued" {
		t.Fatalf("queued item = %+v", item)
	}
	h.endInput("t2", inCh2)
}

func TestHubInputTokenReuse(t *testing.T) {
	h := &hubServer{}
	inCh := h.beginInput("t1")
	h.endInput("t1", inCh)
	// A retried call reuses its token: its input is accepted again.
	inCh2 := h.beginInput("t1")
	if rep := h.handleInput(hubRequest{Call: "t1", Data: "again"}); !rep.OK {
		t.Fatalf("retry input: %+v", rep)
	}
	if item := <-inCh2; item.data != "again" {
		t.Fatalf("item = %+v", item)
	}
	h.endInput("t1", inCh2)
}

func TestHubAbandonInput(t *testing.T) {
	h := &hubServer{}
	h.handleInput(hubRequest{Call: "t1", Data: "early"})
	h.abandonInput("t1")
	if rep := h.handleInput(hubRequest{Call: "t1", Data: "late"}); rep.OK {
		t.Fatal("late input for an abandoned call accepted")
	}
	inCh := h.beginInput("t1")
	select {
	case item := <-inCh:
		t.Fatalf("abandoned input was flushed: %+v", item)
	default:
	}
	h.endInput("t1", inCh)
}

func TestHubFinishedPruning(t *testing.T) {
	h := &hubServer{finished: map[string]time.Time{"old": time.Now().Add(-2 * time.Minute)}}
	inCh := h.beginInput("t2")
	h.endInput("t2", inCh)
	if _, ok := h.finished["old"]; ok {
		t.Fatal("old finished entry not pruned")
	}
	if _, ok := h.finished["t2"]; !ok {
		t.Fatal("finished token not recorded")
	}
}

func TestSendHubInput(t *testing.T) {
	ctx := context.Background()
	// Transient replies are retried until one succeeds.
	tries := 0
	err := sendHubInput(ctx, func(hubRequest) (hubReply, error) {
		tries++
		if tries < 3 {
			return hubReply{Err: hubInputFull}, nil
		}
		return hubReply{OK: true}, nil
	}, hubRequest{Cmd: "input"})
	if err != nil || tries != 3 {
		t.Fatalf("err=%v tries=%d", err, tries)
	}
	// A permanent error stops at once.
	tries = 0
	err = sendHubInput(ctx, func(hubRequest) (hubReply, error) {
		tries++
		return hubReply{Err: "this hub was started with a different link key"}, nil
	}, hubRequest{})
	if err == nil || tries != 1 {
		t.Fatalf("err=%v tries=%d", err, tries)
	}
	// Cancellation stops the retry loop.
	cctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- sendHubInput(cctx, func(hubRequest) (hubReply, error) {
			return hubReply{Err: hubInputFull}, nil
		}, hubRequest{})
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("sendHubInput ignored cancellation")
	}
}

func TestHubInputLifecycleConcurrent(t *testing.T) {
	h := &hubServer{}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			token := fmt.Sprintf("t%d", i)
			for {
				select {
				case <-stop:
					return
				default:
				}
				h.handleInput(hubRequest{Call: token, Data: "x"})
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			token := fmt.Sprintf("t%d", i%4)
			inCh := h.beginInput(token)
			h.endInput(token, inCh)
			h.abandonInput(token)
		}
		close(stop)
	}()
	wg.Wait()
}

func TestHubRequestCarriesInputMode(t *testing.T) {
	req := hubRequest{Cmd: "call", Posted: true, Strict: true, Technique: "attach"}
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var got hubRequest
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if !got.Posted || !got.Strict || got.Technique != "attach" {
		t.Fatalf("roundtrip = %+v", got)
	}
}

// A session is reused only with the same input settings: foreground never
// shares with background, and background sessions differ by technique. The
// technique does not matter in the foreground.
func TestHubInputKey(t *testing.T) {
	fg := hubInputKey(false, rdpbridge.InputFocusMessages)
	if fg != hubInputKey(false, rdpbridge.InputAttachFocus) {
		t.Fatalf("foreground key depends on the technique: %q", fg)
	}
	bgFocus := hubInputKey(true, rdpbridge.InputFocusMessages)
	bgAttach := hubInputKey(true, rdpbridge.InputAttachFocus)
	if bgFocus == fg || bgAttach == fg {
		t.Fatalf("background shares a key with foreground: %q %q %q", fg, bgFocus, bgAttach)
	}
	if bgFocus == bgAttach {
		t.Fatalf("background techniques share a key: %q", bgFocus)
	}
	def, err := rdpbridge.ParseInputTechnique("")
	if err != nil || hubInputKey(true, def) != bgFocus {
		t.Fatalf("an empty technique (older CLI) is not the focus default: %v %q", err, hubInputKey(true, def))
	}
}

// An unknown technique is refused before anything runs, instead of silently
// keeping the previous request's technique (the setting is process-global).
func TestHubRunRefusesUnknownTechnique(t *testing.T) {
	rdpbridge.SetInputTechnique(rdpbridge.InputAttachFocus)
	defer rdpbridge.SetInputTechnique(rdpbridge.InputFocusMessages)
	h := &hubServer{stats: newHubStats(time.Second), locate: func(uintptr) (uintptr, uintptr, error) {
		t.Fatal("located a session for a request that should have been refused")
		return 0, 0, nil
	}}
	rep := h.run(&hubJob{req: hubRequest{Cmd: "call", Posted: true, Technique: "bogus"}, ctx: context.Background(), queued: time.Now()})
	if rep.OK || !strings.Contains(rep.Err, "bogus") {
		t.Fatalf("reply = %+v, want a refusal naming the technique", rep)
	}
	if got := rdpbridge.CurrentInputTechnique(); got != rdpbridge.InputAttachFocus {
		t.Fatalf("technique changed to %v by a refused request", got)
	}
}
