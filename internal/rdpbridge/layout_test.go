package rdpbridge

import (
	"bytes"
	"image"
	"strings"
	"testing"

	"goui/internal/visualcode"
)

func TestDefaultBoardSize(t *testing.T) {
	w, h := BoardSize(216, 0)
	if w != 260 || h+ButtonBarHeight != 280 {
		t.Errorf("default board = %dx%d, want 260x280", w, h+ButtonBarHeight)
	}
	if _, withLog := BoardSize(216, 5); withLog <= h {
		t.Errorf("the debug log got no room: %d, without it %d", withLog, h)
	}
}

// TestBoardLayout: at the default sizes and the older 12 px one, the buttons fit
// the width, the version line, buttons and menu stay off the code, and the
// host's click lands in the window, off the code and off everything clickable.
func TestBoardLayout(t *testing.T) {
	for _, c := range []struct{ module, quiet, logLines int }{{6, 2, 0}, {6, 2, 5}, {12, 4, 0}} {
		side := (32 + 2*c.quiet) * c.module
		w, h := BoardSize(side, c.logLines)
		h += ButtonBarHeight
		window := image.Rect(0, 0, w, h)
		code := image.Rect(0, 0, side, side)
		outline := code.Inset(c.quiet * c.module)
		l := layoutBoard(w, h, side)
		x, y := clickOffset(outline)
		click := image.Pt(x, y)
		// Clear of the modules by half the margin, and for the small code (a
		// quiet zone of 2 modules) outside its picture altogether.
		if !click.In(window) || click.X < outline.Max.X+c.module || (c.quiet == 2 && click.In(code)) {
			t.Errorf("%+v: click %v must be in the window %v and off the code %v", c, click, window, code)
		}
		if l.Version.Empty() {
			t.Errorf("%+v: no room for the version", c)
		}
		rects := append([]image.Rectangle{l.Stop, l.Restart, l.Menu}, menuCells(w, h, side, 5)...)
		for i, r := range append(rects, l.Version) {
			if !r.In(window) || r.Overlaps(code) || click.In(r) || r.Dy() < 18 || r.Dx() < 60 {
				t.Errorf("%+v: rectangle %d %v: window %v, code %v, click %v", c, i, r, window, code, click)
			}
		}
		for _, group := range [][]image.Rectangle{rects[:3], rects[3:]} {
			for i, a := range group {
				for _, b := range group[i+1:] {
					if a.Overlaps(b) {
						t.Errorf("%+v: %v overlaps %v", c, a, b)
					}
				}
			}
		}
	}
}

func TestRestPointLeavesTheCode(t *testing.T) {
	box := image.Rect(12, 12, 204, 204)
	for _, bounds := range []image.Rectangle{image.Rect(0, 0, 800, 600), image.Rect(0, 0, 210, 600)} {
		p := restPoint(box, bounds)
		if !p.In(bounds) || p.In(box) {
			t.Errorf("rest point %v: bounds %v, code %v", p, bounds, box)
		}
	}
}

// TestNewHostReadsOlderCode: a host with the small defaults still reads a helper
// that draws the older 12 px code, and the small code carries the longest idle
// echo.
func TestNewHostReadsOlderCode(t *testing.T) {
	host, err := CodeParams(6, 2, visualcode.ResistanceLow)
	if err != nil {
		t.Fatal(err)
	}
	old, err := CodeParams(12, 4, visualcode.ResistanceLow)
	if err != nil {
		t.Fatal(err)
	}
	if host.CapacityBytes() != old.CapacityBytes() {
		t.Fatalf("capacity changed: %d, was %d", host.CapacityBytes(), old.CapacityBytes())
	}
	for _, c := range []struct{ draw, read visualcode.Params }{{old, host}, {host, old}} {
		want := idleCodePayload(strings.Repeat("x", echoMax))
		img, err := c.draw.Encode(visualcode.Header{Ver: 1, Total: 1}, want)
		if err != nil {
			t.Fatal(err)
		}
		_, got, err := c.read.Decode(img)
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%d px code read with %d px params: %v", c.draw.Module, c.read.Module, err)
		}
	}
}
