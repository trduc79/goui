//go:build windows

package rdpbridge

import (
	"errors"
	"image"
	"testing"

	"goui/internal/w32"
)

func TestPointInClient(t *testing.T) {
	client := w32.RECT{Left: 100, Top: 50, Right: 300, Bottom: 250}
	cases := []struct {
		name string
		x, y int32
		want bool
	}{
		{"middle", 200, 150, true},
		{"just inside the inset", 104, 54, true},
		{"on the edge, inside the inset", 101, 150, false},
		{"title bar above the client", 200, 20, false},
		{"close button area", 290, 10, false},
		{"left of the client", 50, 150, false},
		{"right edge is exclusive", 300, 150, false},
		{"below the client", 200, 250, false},
	}
	for _, c := range cases {
		if got := pointInClient(c.x, c.y, client, 4); got != c.want {
			t.Errorf("%s: pointInClient(%d,%d) = %v, want %v", c.name, c.x, c.y, got, c.want)
		}
	}
}

func TestCheckClickTargetRefusesInvalidSession(t *testing.T) {
	f := &foregroundDelivery{session: 0}
	if err := f.checkClickTarget(10, 10); !errors.Is(err, ErrClickOutsideSession) {
		t.Errorf("err = %v, want ErrClickOutsideSession", err)
	}
}

func TestClickOffsetIsTopRightOfTheCode(t *testing.T) {
	box := image.Rect(100, 200, 420, 520) // 320 wide: margin 40
	x, y := clickOffset(box)
	if x <= box.Max.X || x >= box.Max.X+40 {
		t.Errorf("x = %d, want in the right margin (%d..%d)", x, box.Max.X, box.Max.X+40)
	}
	if y < box.Min.Y || y > box.Min.Y+40 {
		t.Errorf("y = %d, want near the top edge (%d)", y, box.Min.Y)
	}
}
