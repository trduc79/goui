package main

import (
	"image"
	"testing"
)

func TestCornerPosition(t *testing.T) {
	cases := map[string][2]int{
		"br": {1920 - 600 - 16, 1080 - 600 - 16},
		"bl": {16, 1080 - 600 - 16},
		"tr": {1920 - 600 - 16, 16},
		"tl": {16, 16},
	}
	screen := image.Rect(0, 0, 1920, 1080)
	for corner, want := range cases {
		x, y, err := cornerPosition(corner, screen, 600, 600, 16)
		if err != nil || x != want[0] || y != want[1] {
			t.Errorf("%s = (%d,%d,%v), want (%d,%d)", corner, x, y, err, want[0], want[1])
		}
	}
	if _, _, err := cornerPosition("middle", screen, 600, 600, 16); err == nil {
		t.Error("unknown corner accepted")
	}
	if _, _, err := cornerPosition("br", image.Rect(0, 0, 800, 600), 600, 600, 16); err == nil {
		t.Error("oversized billboard accepted")
	}
	// A taskbar at the bottom, then at the left: the board stays clear of it.
	if _, y, err := cornerPosition("br", image.Rect(0, 0, 1920, 1040), 600, 600, 16); err != nil || y != 1040-600-16 {
		t.Errorf("above a bottom taskbar: y = %d, %v", y, err)
	}
	if x, _, err := cornerPosition("bl", image.Rect(48, 0, 1920, 1080), 600, 600, 16); err != nil || x != 48+16 {
		t.Errorf("beside a left taskbar: x = %d, %v", x, err)
	}
}
