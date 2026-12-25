//go:build windows

package rdpbridge

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// recordingDelivery is a background lineDelivery that only records what is
// sent and when; afterSend runs after each piece.
type recordingDelivery struct {
	mu        sync.Mutex
	pieces    []string
	at        []time.Time
	afterSend func(i int)
}

func (d *recordingDelivery) posted() bool                                 { return true }
func (d *recordingDelivery) bring() error                                 { return nil }
func (d *recordingDelivery) focus(ctx context.Context, _ time.Time) error { return nil }
func (d *recordingDelivery) refocus(ctx context.Context) error            { return ErrBillboardNotFocused }
func (d *recordingDelivery) beforePiece(ctx context.Context) error        { return nil }
func (d *recordingDelivery) sessionForeground() bool                      { return false }

func (d *recordingDelivery) send(piece string, _ time.Duration) error {
	d.mu.Lock()
	d.pieces = append(d.pieces, piece)
	d.at = append(d.at, time.Now())
	i := len(d.pieces) - 1
	d.mu.Unlock()
	if d.afterSend != nil {
		d.afterSend(i)
	}
	return nil
}

// After a lock between pieces, the next piece waits for the code to be seen
// again. While the workstation is locked the capture is blank; a sighting from
// before the lock must not let a piece go out the moment it is unlocked, when
// nothing has been seen yet.
func TestTypeChunksAfterALockWaitsForTheCodeAgain(t *testing.T) {
	var locked atomic.Bool
	lockedFor(t, &locked)
	w, scr, p := newTestWatcher(t, ptr(darkBlack))
	black, blank := sessionWith(t, p, ptr(darkBlack)), sessionWith(t, p, nil)
	var unlockedAt, shownAt atomic.Int64
	d := &recordingDelivery{afterSend: func(i int) {
		if i != 0 {
			return
		}
		time.Sleep(60 * time.Millisecond) // sightings after the first piece began
		scr.show(blank)
		locked.Store(true)
		go func() {
			time.Sleep(300 * time.Millisecond)
			unlockedAt.Store(time.Now().UnixNano())
			locked.Store(false)
			time.Sleep(300 * time.Millisecond)
			shownAt.Store(time.Now().UnixNano())
			scr.show(black)
		}()
	}}
	ty := &lineTyper{w: w}
	ok, err := ty.typeChunks(context.Background(), d, "abcdefghijklmnopqrstuvwxyz2345", true)
	if err != nil || !ok {
		t.Fatalf("typeChunks = %v, %v", ok, err)
	}
	if len(d.pieces) != 3 {
		t.Fatalf("pieces %q, want the two text pieces and Enter", d.pieces)
	}
	second := d.at[1].UnixNano()
	if second < shownAt.Load() {
		t.Fatalf("the piece after the lock went out %v after the unlock, before the code was seen again (%v after it)",
			time.Duration(second-unlockedAt.Load()), time.Duration(shownAt.Load()-unlockedAt.Load()))
	}
}

// A line starts with Enter only while something may be left in the billboard:
// at first, and after a line that was never submitted.
func TestTypeChunksLeadingEnter(t *testing.T) {
	w, scr, p := newTestWatcher(t, ptr(darkBlack))
	scr.show(sessionWith(t, p, ptr(darkBlack)))
	d := &recordingDelivery{}
	ty := &lineTyper{w: w}
	for _, c := range []struct {
		line  string
		enter bool
		first string
	}{
		{"one", true, "\none"}, // nothing known yet
		{"two", true, "two"},   // the billboard was left empty
		{"probe", false, "probe"},
		{"four", true, "\nfour"}, // ends the unsubmitted probe
		{"five", true, "five"},
	} {
		at := len(d.pieces)
		if ok, err := ty.typeChunks(context.Background(), d, c.line, c.enter); err != nil || !ok {
			t.Fatalf("typeChunks(%q) = %v, %v", c.line, ok, err)
		}
		if got := d.pieces[at]; got != c.first {
			t.Errorf("line %q starts with %q, want %q", c.line, got, c.first)
		}
	}
}
