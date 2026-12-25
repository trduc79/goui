package rdpbridge

import (
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"slices"
	"testing"
	"time"
)

func TestTabReadAndClicked(t *testing.T) {
	keys, _ := ParseWakeKeys("F15,F16,F17,F18")
	want := TabStatus{State: TabDocked, InUse: true, Keys: keys}
	code, err := want.image()
	if err != nil {
		t.Fatal(err)
	}
	tw, th := TabSize()
	for _, scale := range []int{1, 2} {
		screen := image.NewRGBA(image.Rect(0, 0, 600, 500))
		draw.Draw(screen, screen.Bounds(), image.NewUniform(color.RGBA{20, 30, 40, 255}), image.Point{}, draw.Src)
		at := image.Pt(300, 200)
		window := image.Rectangle{at, at.Add(image.Pt(tw*scale, th*scale))}
		draw.Draw(screen, window, image.White, image.Point{}, draw.Src)
		for y := range code.Bounds().Dy() * scale {
			for x := range code.Bounds().Dx() * scale {
				screen.Set(at.X+x, at.Y+y, code.GrayAt(x/scale, y/scale))
			}
		}
		got, box, ok := findTab(screen)
		if !ok || got.State != want.State || !got.InUse || !slices.Equal(got.Keys, want.Keys) {
			t.Fatalf("scale %d: %+v ok=%v", scale, got, ok)
		}
		p := tabClickPoint(box)
		codeArea := image.Rectangle{at, at.Add(image.Pt(tw*scale, tw*scale))}
		if !p.In(window) || p.In(codeArea) {
			t.Errorf("scale %d: click %v must be on the tab %v below its code %v", scale, p, window, codeArea)
		}
	}
}

func TestParseTabRefusesOtherCodes(t *testing.T) {
	for _, p := range [][]byte{nil, []byte("idle"), {tabMark, tabVersion, 9, 0x7E}, {tabMark, tabVersion, byte(TabShown), 0x0D}, {tabMark, 2, 1, 0x7E}} {
		if _, ok := parseTab(p); ok {
			t.Errorf("parsed %v", p)
		}
	}
}

func TestDockPlacesDoNotOverlap(t *testing.T) {
	work := image.Rect(0, 0, 1280, 680)
	w, h := 260, 280
	tw, th := TabSize()
	for _, corner := range []string{"br", "bl", "tr", "tl"} {
		b, tab := DockPlaces(work, corner, 16, w, h)
		board := image.Rectangle{b, b.Add(image.Pt(w, h))}
		small := image.Rectangle{tab, tab.Add(image.Pt(tw, th))}
		if !board.In(work) || !small.In(work) || board.Overlaps(small) {
			t.Errorf("%s: board %v, tab %v", corner, board, small)
		}
	}
}

// wakeRig is a fake session for wakeHelper: the board comes back after the
// send numbered wakesOn (0 = never).
type wakeRig struct {
	state      TabState
	noTab      bool
	board      bool
	front      bool
	wakesOn    int
	inUseUntil time.Time
	sent       []string
	sentInUse  bool
	now        time.Time
}

func newWakeRig(r wakeRig) *wakeRig {
	r.now = time.Unix(1000, 0)
	return &r
}

func (r *wakeRig) inUse() bool { return r.now.Before(r.inUseUntil) }

func (r *wakeRig) io() wakeIO {
	send := func(what string) error {
		r.sentInUse = r.sentInUse || r.inUse()
		r.sent = append(r.sent, what)
		if len(r.sent) == r.wakesOn {
			r.state, r.board = TabShown, true
		}
		return nil
	}
	return wakeIO{
		look: func() wakeView {
			v := wakeView{Board: r.board}
			if !r.noTab {
				v.Tab = &TabStatus{State: r.state, InUse: r.inUse(), Keys: []uint16{0x7E}}
			}
			return v
		},
		inFront: func() bool { return r.front },
		keys:    func(context.Context, []uint16) error { return send("keys") },
		click:   func(context.Context, image.Rectangle) error { return send("click") },
		press:   func(context.Context, image.Rectangle) error { return send("press") },
		now:     func() time.Time { return r.now },
		sleep: func(ctx context.Context, d time.Duration) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			r.now = r.now.Add(d)
			return nil
		},
	}
}

func TestWakeHelper(t *testing.T) {
	cases := []struct {
		name   string
		rig    wakeRig
		posted bool
		sent   []string
		woke   bool
		fails  bool
	}{
		{"no tab, board shown", wakeRig{noTab: true, board: true}, true, nil, false, false},
		{"no tab, nothing on screen", wakeRig{noTab: true}, true, nil, false, false},
		{"shown, behind: hold it", wakeRig{state: TabShown, board: true}, true, []string{"keys"}, false, false},
		{"shown, in front", wakeRig{state: TabShown, board: true, front: true}, true, nil, false, false},
		{"docked, first keys", wakeRig{state: TabDocked, wakesOn: 1}, true, []string{"keys"}, true, false},
		{"docked, retried", wakeRig{state: TabDocked, wakesOn: 2}, true, []string{"keys", "keys"}, true, false},
		{"leaving, the click works", wakeRig{state: TabLeaving, board: true, wakesOn: 3}, true, []string{"keys", "keys", "click"}, true, false},
		{"never wakes", wakeRig{state: TabDocked}, true, []string{"keys", "keys", "click", "click"}, true, true},
		{"session in front: real click only", wakeRig{state: TabDocked, front: true, wakesOn: 1}, true, []string{"press"}, true, false},
		{"foreground connection", wakeRig{state: TabDocked, wakesOn: 1}, false, []string{"press"}, true, false},
	}
	for _, c := range cases {
		r := newWakeRig(c.rig)
		woke, err := wakeHelper(context.Background(), r.io(), c.posted, false)
		if woke != c.woke || (err != nil) != c.fails || !slices.Equal(r.sent, c.sent) {
			t.Errorf("%s: woke %v err %v sent %v; want %v, fails %v, %v", c.name, woke, err, r.sent, c.woke, c.fails, c.sent)
		}
	}
}

// Nothing is sent once the tab is no longer seen, and a busy helper is waited
// out without a send.
func TestWakeHelperSendsOnlyWhatItSaw(t *testing.T) {
	r := newWakeRig(wakeRig{state: TabDocked})
	io := r.io()
	keys := io.keys
	io.keys = func(ctx context.Context, k []uint16) error {
		err := keys(ctx, k)
		r.noTab = true // the session was covered
		return err
	}
	if _, err := wakeHelper(context.Background(), io, true, false); err == nil || len(r.sent) != 1 {
		t.Errorf("err %v, sent %v", err, r.sent)
	}

	b := newWakeRig(wakeRig{state: TabBusy})
	if _, err := wakeHelper(context.Background(), b.io(), true, false); err != ErrBillboardBusy || len(b.sent) != 0 {
		t.Errorf("busy: err %v, sent %v", err, b.sent)
	}
}

// While the tab says the session is in use nothing is sent: the host retries
// later and then wakes, or fails saying so when its time runs out.
func TestWakeHelperWaitsForThePerson(t *testing.T) {
	r := newWakeRig(wakeRig{state: TabDocked, wakesOn: 1})
	r.inUseUntil = r.now.Add(30 * time.Second)
	if woke, err := wakeHelper(context.Background(), r.io(), true, false); !woke || err != nil || r.sentInUse || len(r.sent) != 1 {
		t.Errorf("retry then success: woke %v err %v sent %v (in use %v)", woke, err, r.sent, r.sentInUse)
	}

	// The command's time runs out while the person is still there.
	r = newWakeRig(wakeRig{state: TabShown, board: true})
	r.inUseUntil = r.now.Add(time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	io := r.io()
	sleep, deadline := io.sleep, r.now.Add(time.Minute)
	io.sleep = func(ctx context.Context, d time.Duration) error {
		if r.now.After(deadline) {
			cancel()
		}
		return sleep(ctx, d)
	}
	_, err := wakeHelper(ctx, io, true, false)
	if !errors.Is(err, ErrSessionInUse) || len(r.sent) != 0 {
		t.Errorf("timeout: err %v, sent %v", err, r.sent)
	}

	// The keep-alive does not wait at all.
	r = newWakeRig(wakeRig{state: TabDocked})
	r.inUseUntil = r.now.Add(time.Hour)
	start := r.now
	if _, err := wakeHelper(context.Background(), r.io(), true, true); !errors.Is(err, ErrSessionInUse) || r.now != start || len(r.sent) != 0 {
		t.Errorf("skip: err %v after %v, sent %v", err, r.now.Sub(start), r.sent)
	}
}

// A host of this build says in the handshake that it can wake the helper.
func TestHandshakeSaysTheHostCanWake(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, b, closeFn := NewLoopback(FaultConfig{})
	defer closeFn()
	la, lb := NewLink(a, LinkOptions{}), NewLink(b, LinkOptions{})
	defer la.Close()
	defer lb.Close()
	got := make(chan uint32, 1)
	go func() {
		ack, err := helperHandshake(ctx, NewMessagePipe(lb, 200), Hello{Ver: 1})
		if err != nil {
			t.Error(err)
		}
		got <- ack.Nonce
	}()
	sess, err := HostConnect(ctx, NewMessagePipe(la, 200), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if n := <-got; n&helloAckCanWake == 0 {
		t.Errorf("nonce = %d", n)
	}
}
