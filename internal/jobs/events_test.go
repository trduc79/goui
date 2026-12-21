package jobs

import (
	"context"
	"errors"
	"testing"
	"time"
)

func waitEvent(t *testing.T, ch <-chan JobInfo, want State) JobInfo {
	t.Helper()
	select {
	case e := <-ch:
		if e.State != want {
			t.Fatalf("event state = %s, want %s (%+v)", e.State, want, e)
		}
		return e
	case <-time.After(2 * time.Second):
		t.Fatalf("no event, want %s", want)
	}
	return JobInfo{}
}

func TestEventsFollowLifecycle(t *testing.T) {
	ch := make(chan JobInfo, 16)
	s := New(Options{MaxParallel: 1, OnEvent: func(i JobInfo) { ch <- i }})
	j, err := s.Submit(Spec{Name: "ok", Run: func(context.Context, <-chan Input) (any, error) {
		return "res", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if e := waitEvent(t, ch, Queued); e.ID != j.ID() {
		t.Fatalf("queued event id = %d, want %d", e.ID, j.ID())
	}
	waitEvent(t, ch, Running)
	if e := waitEvent(t, ch, Done); e.Error != "" || e.Finished == "" {
		t.Fatalf("done event = %+v", e)
	}
	if err := s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestEventsReportFailureAndCancel(t *testing.T) {
	ch := make(chan JobInfo, 16)
	s := New(Options{MaxParallel: 1, OnEvent: func(i JobInfo) { ch <- i }})
	release := make(chan struct{})
	j, err := s.Submit(Spec{Name: "block", Run: func(context.Context, <-chan Input) (any, error) {
		<-release
		return nil, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	waitEvent(t, ch, Queued)
	waitEvent(t, ch, Running)
	if err := s.Cancel(j.ID()); err != nil {
		t.Fatal(err)
	}
	close(release)
	waitEvent(t, ch, Canceled) // cancelled jobs are reported when they return

	_, err = s.Submit(Spec{Name: "bad", Run: func(context.Context, <-chan Input) (any, error) {
		return nil, errors.New("boom")
	}})
	if err != nil {
		t.Fatal(err)
	}
	waitEvent(t, ch, Queued)
	waitEvent(t, ch, Running)
	if e := waitEvent(t, ch, Failed); e.Error != "boom" {
		t.Fatalf("failed event = %+v", e)
	}
	if err := s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestShutdownDrainsEvents(t *testing.T) {
	got := make(chan JobInfo, 16)
	gate := make(chan struct{})
	s := New(Options{MaxParallel: 1, OnEvent: func(i JobInfo) {
		<-gate // hold the listener so Shutdown has to wait for it
		got <- i
	}})
	j, err := s.Submit(Spec{Name: "quick", Run: func(context.Context, <-chan Input) (any, error) {
		return nil, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Shutdown(context.Background()) }()
	select {
	case err := <-done:
		t.Fatalf("Shutdown returned before the events drained: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(gate)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// Shutdown waited for the listener, so every event is here and no more
	// will arrive: the channel can be drained safely.
	close(got)
	var states []State
	for e := range got {
		states = append(states, e.State)
	}
	want := []State{Queued, Running, Done}
	if len(states) != len(want) {
		t.Fatalf("events = %v, want %v", states, want)
	}
	for i := range want {
		if states[i] != want[i] {
			t.Fatalf("events = %v, want %v", states, want)
		}
	}
}

func TestEventsReportQueuedCancel(t *testing.T) {
	ch := make(chan JobInfo, 16)
	s := New(Options{MaxParallel: 1, OnEvent: func(i JobInfo) { ch <- i }})
	release := make(chan struct{})
	if _, err := s.Submit(Spec{Name: "first", Run: func(context.Context, <-chan Input) (any, error) {
		<-release
		return nil, nil
	}}); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, ch, Queued)
	waitEvent(t, ch, Running)
	second, err := s.Submit(Spec{Name: "second", Run: func(context.Context, <-chan Input) (any, error) {
		return nil, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	waitEvent(t, ch, Queued)
	if err := s.Cancel(second.ID()); err != nil {
		t.Fatal(err)
	}
	if e := waitEvent(t, ch, Canceled); e.ID != second.ID() {
		t.Fatalf("canceled event = %+v", e)
	}
	close(release)
	waitEvent(t, ch, Done)
	if err := s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}
