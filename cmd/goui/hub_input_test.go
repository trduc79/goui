//go:build windows

package main

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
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
	// Before a command runs, input is buffered.
	if rep := h.handleInput(hubRequest{Data: "early"}); !rep.OK {
		t.Fatalf("early input: %+v", rep)
	}
	inCh := h.beginInput()
	select {
	case item := <-inCh:
		if item.data != "early" || item.eof {
			t.Fatalf("flushed item = %+v", item)
		}
	case <-time.After(time.Second):
		t.Fatal("early input was not flushed")
	}
	// While it runs, input goes straight through.
	if rep := h.handleInput(hubRequest{Data: "live"}); !rep.OK {
		t.Fatalf("live input: %+v", rep)
	}
	if item := <-inCh; item.data != "live" {
		t.Fatalf("live item = %+v", item)
	}
	if rep := h.handleInput(hubRequest{EOF: true}); !rep.OK {
		t.Fatalf("eof: %+v", rep)
	}
	if item := <-inCh; !item.eof {
		t.Fatalf("eof item = %+v", item)
	}
	h.endInput(inCh)
	if _, ok := <-inCh; ok {
		t.Fatal("input channel not closed")
	}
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
		if rep := h.handleInput(hubRequest{Data: "x"}); !rep.OK {
			t.Fatalf("input %d: %+v", i, rep)
		}
	}
	if rep := h.handleInput(hubRequest{Data: "overflow"}); rep.OK {
		t.Fatal("overflow accepted")
	}
}
