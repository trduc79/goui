//go:build windows

package rdpbridge

import (
	"errors"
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
	f := &ForegroundTyper{Session: 0}
	if err := f.checkClickTarget(10, 10); !errors.Is(err, ErrClickOutsideSession) {
		t.Errorf("err = %v, want ErrClickOutsideSession", err)
	}
}
