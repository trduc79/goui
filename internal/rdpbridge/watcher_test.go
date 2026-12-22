package rdpbridge

import (
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"goui/internal/visualcode"
)

// sessionScreen is a ScreenReader whose picture a test can change while the
// watcher looks at it.
type sessionScreen struct {
	mu    sync.Mutex
	img   image.Image
	shots atomic.Int32
}

func (s *sessionScreen) Capture() (image.Image, error) {
	s.shots.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.img == nil {
		return nil, errors.New("no picture")
	}
	return s.img, nil
}

func (s *sessionScreen) show(img image.Image) {
	s.mu.Lock()
	s.img = img
	s.mu.Unlock()
}

var (
	darkBlack  = color.RGBA{0, 0, 0, 0xFF}
	darkRed    = color.RGBA{0xFF, 0, 0, 0xFF}
	darkYellow = color.RGBA{190, 140, 0, 0xFF} // the billboard's amber
)

// sessionWith renders the billboard code with its dark modules in dark, at
// (40,30) on a white session-sized canvas; dark == nil gives a blank session
// (covered or locked: no code to read).
func sessionWith(t *testing.T, p visualcode.Params, dark *color.RGBA) image.Image {
	t.Helper()
	return sessionShowing(t, p, dark, []byte("idle"))
}

// sessionShowing is sessionWith with the code carrying payload.
func sessionShowing(t *testing.T, p visualcode.Params, dark *color.RGBA, payload []byte) image.Image {
	t.Helper()
	canvas := image.NewRGBA(image.Rect(0, 0, 640, 560))
	draw.Draw(canvas, canvas.Bounds(), image.White, image.Point{}, draw.Src)
	if dark == nil {
		return canvas
	}
	gray, err := p.Encode(visualcode.Header{Ver: 1, Seq: 0, Total: 1}, payload)
	if err != nil {
		t.Fatal(err)
	}
	b := gray.Bounds()
	off := image.Pt(40, 30)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if gray.GrayAt(x, y).Y < 128 {
				canvas.Set(x+off.X, y+off.Y, *dark)
			}
		}
	}
	return canvas
}

func newTestWatcher(t *testing.T, dark *color.RGBA) (*codeWatcher, *sessionScreen, visualcode.Params) {
	t.Helper()
	p := visualcode.Default()
	scr := &sessionScreen{}
	scr.show(sessionWith(t, p, dark))
	return &codeWatcher{capture: scr, params: p}, scr, p
}

func ptr(c color.RGBA) *color.RGBA { return &c }

func TestWatcherLookRecordsBoxAndTint(t *testing.T) {
	w, _, _ := newTestWatcher(t, ptr(darkBlack))
	w.look()
	if w.box().Empty() {
		t.Fatal("code not found in the capture")
	}
	w.mu.Lock()
	tint, bad, seen := w.tint, w.badAt, w.seen
	w.mu.Unlock()
	if tint != visualcode.TintBlack || !bad.IsZero() || seen.IsZero() {
		t.Fatalf("tint %v, badAt %v, seen %v: want black, never bad, seen", tint, bad, seen)
	}
}

// A capture without a readable code changes nothing: the last sighting goes
// stale instead of being replaced.
func TestWatcherLookKeepsLastSightingWhenCodeIsGone(t *testing.T) {
	w, scr, p := newTestWatcher(t, ptr(darkBlack))
	w.look()
	box := w.box()
	w.mu.Lock()
	seen := w.seen
	w.mu.Unlock()
	scr.show(sessionWith(t, p, nil))
	time.Sleep(5 * time.Millisecond)
	w.look()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.code != box || !w.seen.Equal(seen) {
		t.Fatalf("a blank capture changed the sighting: %v at %v, was %v at %v", w.code, w.seen, box, seen)
	}
}

func TestWatcherRedAndYellowAreBad(t *testing.T) {
	for _, c := range []struct {
		tint visualcode.Tint
		bad  bool
	}{{visualcode.TintBlack, false}, {visualcode.TintRed, true}, {visualcode.TintYellow, true}, {visualcode.TintUnknown, false}} {
		w := &codeWatcher{}
		w.SetTint(c.tint)
		if got := !w.badAt.IsZero(); got != c.bad {
			t.Errorf("SetTint(%v): bad = %v, want %v", c.tint, got, c.bad)
		}
	}
}

func TestWaitBlackReturnsOnBlack(t *testing.T) {
	w, _, _ := newTestWatcher(t, ptr(darkBlack))
	red := 0
	err := w.waitBlack(context.Background(), time.Now(), time.Second, func() error { red++; return nil })
	if err != nil || red != 0 {
		t.Fatalf("err %v, onRed called %d times: want nil, 0", err, red)
	}
}

func TestWaitBlackCallsOnRedAndFailsWhenItStaysRed(t *testing.T) {
	w, _, _ := newTestWatcher(t, ptr(darkRed))
	red := 0
	err := w.waitBlack(context.Background(), time.Now(), 150*time.Millisecond, func() error { red++; return nil })
	if !errors.Is(err, ErrBillboardNotFocused) {
		t.Fatalf("err = %v, want ErrBillboardNotFocused", err)
	}
	if red == 0 {
		t.Fatal("onRed was never called for a red code")
	}
}

func TestWaitBlackWithoutOnRedJustWaits(t *testing.T) {
	w, _, _ := newTestWatcher(t, ptr(darkRed))
	if err := w.waitBlack(context.Background(), time.Now(), 80*time.Millisecond, nil); !errors.Is(err, ErrBillboardNotFocused) {
		t.Fatalf("err = %v, want ErrBillboardNotFocused", err)
	}
}

func TestWaitBlackPassesOnRedErrors(t *testing.T) {
	w, _, _ := newTestWatcher(t, ptr(darkRed))
	boom := errors.New("click refused")
	if err := w.waitBlack(context.Background(), time.Now(), time.Second, func() error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the onRed error", err)
	}
}

// Yellow (a task is running) stretches the wait past its timeout, never calls
// onRed, and ends when the code turns black.
func TestWaitBlackWaitsThroughYellow(t *testing.T) {
	w, scr, p := newTestWatcher(t, ptr(darkYellow))
	go func() {
		time.Sleep(200 * time.Millisecond)
		scr.show(sessionWith(t, p, ptr(darkBlack)))
	}()
	red := 0
	start := time.Now()
	err := w.waitBlack(context.Background(), time.Now(), 30*time.Millisecond, func() error { red++; return nil })
	if err != nil {
		t.Fatalf("err = %v, want nil once the code turned black", err)
	}
	if time.Since(start) < 150*time.Millisecond {
		t.Fatalf("returned after %v, before the code turned black", time.Since(start))
	}
	if red != 0 {
		t.Fatalf("onRed called %d times for a yellow code", red)
	}
}

func TestWaitBlackNotVisibleWithoutSightings(t *testing.T) {
	w, _, _ := newTestWatcher(t, nil)
	if err := w.waitBlack(context.Background(), time.Now(), 80*time.Millisecond, nil); !errors.Is(err, ErrBillboardNotVisible) {
		t.Fatalf("err = %v, want ErrBillboardNotVisible", err)
	}
}

func TestWaitBlackStopsOnCancel(t *testing.T) {
	w, _, _ := newTestWatcher(t, ptr(darkRed))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := w.waitBlack(ctx, time.Now(), time.Minute, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

// tick lets the clock move on. Go's clock on Windows can advance in steps of
// up to about 15.6 ms, and the watcher compares times strictly (After), so two
// events in the same step look simultaneous.
func tick() { time.Sleep(20 * time.Millisecond) }

func TestClearSince(t *testing.T) {
	ctx := context.Background()
	t.Run("black after since", func(t *testing.T) {
		w := &codeWatcher{}
		lineStart := time.Now()
		tick()
		w.SetTint(visualcode.TintBlack)
		w.SetCode(image.Rect(0, 0, 10, 10))
		if ok, err := w.clearSince(ctx, lineStart, lineStart, time.Second); !ok || err != nil {
			t.Fatalf("ok %v err %v, want true", ok, err)
		}
	})
	t.Run("red since the line began", func(t *testing.T) {
		w := &codeWatcher{}
		lineStart := time.Now()
		tick()
		w.SetTint(visualcode.TintRed)
		w.SetTint(visualcode.TintBlack) // black again: the red still spoils the line
		w.SetCode(image.Rect(0, 0, 10, 10))
		start := time.Now()
		if ok, _ := w.clearSince(ctx, lineStart, lineStart, time.Second); ok {
			t.Fatal("clear after a red sighting during the line")
		}
		if waited := time.Since(start); waited > 500*time.Millisecond {
			t.Fatalf("took %v: refused by the timeout, not by the red sighting", waited)
		}
	})
	t.Run("red before the line began", func(t *testing.T) {
		w := &codeWatcher{}
		w.SetTint(visualcode.TintRed)
		tick()
		lineStart := time.Now()
		tick()
		w.SetTint(visualcode.TintBlack)
		w.SetCode(image.Rect(0, 0, 10, 10))
		if ok, _ := w.clearSince(ctx, lineStart, lineStart, time.Second); !ok {
			t.Fatal("a red sighting from before the line spoiled it")
		}
	})
	t.Run("no fresh sighting", func(t *testing.T) {
		w := &codeWatcher{}
		w.SetTint(visualcode.TintBlack)
		w.SetCode(image.Rect(0, 0, 10, 10))
		tick()
		since := time.Now()
		if ok, _ := w.clearSince(ctx, since, since, 30*time.Millisecond); ok {
			t.Fatal("clear without a sighting taken after since")
		}
	})
}

func TestCodeVisible(t *testing.T) {
	ctx := context.Background()
	w, _, _ := newTestWatcher(t, ptr(darkBlack))
	if err := w.codeVisible(ctx, time.Second); err != nil {
		t.Fatalf("visible code: %v", err)
	}
	blank, _, _ := newTestWatcher(t, nil)
	if err := blank.codeVisible(ctx, 50*time.Millisecond); !errors.Is(err, ErrBillboardNotVisible) {
		t.Fatalf("never-seen code: %v, want ErrBillboardNotVisible", err)
	}
	// Seen long ago and gone now: not visible.
	stale, _, _ := newTestWatcher(t, nil)
	stale.code, stale.seen = image.Rect(0, 0, 10, 10), time.Now().Add(-2*codeMaxAge)
	if err := stale.codeVisible(ctx, 50*time.Millisecond); !errors.Is(err, ErrBillboardNotVisible) {
		t.Fatalf("stale code: %v, want ErrBillboardNotVisible", err)
	}
}

func TestWaitCode(t *testing.T) {
	ctx := context.Background()
	w := &codeWatcher{}
	if w.waitCode(ctx, 50*time.Millisecond) {
		t.Fatal("waitCode true before any sighting")
	}
	go func() { time.Sleep(30 * time.Millisecond); w.SetCode(image.Rect(1, 1, 9, 9)) }()
	if !w.waitCode(ctx, time.Second) {
		t.Fatal("waitCode false after a sighting")
	}
}

func TestWatchCapturesUntilStopped(t *testing.T) {
	w, scr, _ := newTestWatcher(t, ptr(darkBlack))
	stop := w.watch(context.Background())
	deadline := time.Now().Add(time.Second)
	for scr.shots.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	stop()
	n := scr.shots.Load()
	if n < 3 {
		t.Fatalf("watch captured %d times in a second", n)
	}
	time.Sleep(40 * time.Millisecond)
	if after := scr.shots.Load(); after != n {
		t.Fatalf("watch kept capturing after stop: %d -> %d", n, after)
	}
	if w.box().Empty() {
		t.Fatal("watch did not record the code")
	}
}

// The watcher tells the helper's idle code (waiting for a knock) from a
// session's frames: the hello wait depends on it.
func TestWatcherHelperIdle(t *testing.T) {
	w, scr, p := newTestWatcher(t, ptr(darkBlack))
	w.look()
	if !w.helperIdle() {
		t.Fatal("the idle code was not recognised")
	}
	frame, err := p.Encode(visualcode.Header{Ver: 1, Seq: 3, Total: 1}, []byte("a session frame"))
	if err != nil {
		t.Fatal(err)
	}
	canvas := image.NewRGBA(image.Rect(0, 0, 640, 560))
	draw.Draw(canvas, canvas.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(canvas, frame.Bounds().Add(image.Pt(40, 30)), frame, frame.Bounds().Min, draw.Src)
	scr.show(canvas)
	w.look()
	if w.helperIdle() {
		t.Fatal("a session frame was taken for the idle code")
	}
}
