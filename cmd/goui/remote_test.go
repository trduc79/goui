package main

import "testing"

func TestCornerPosition(t *testing.T) {
	cases := map[string][2]int{
		"br": {1920 - 600 - 16, 1080 - 600 - 16},
		"bl": {16, 1080 - 600 - 16},
		"tr": {1920 - 600 - 16, 16},
		"tl": {16, 16},
	}
	for corner, want := range cases {
		x, y, err := cornerPosition(corner, 1920, 1080, 600, 600, 16)
		if err != nil || x != want[0] || y != want[1] {
			t.Errorf("%s = (%d,%d,%v), want (%d,%d)", corner, x, y, err, want[0], want[1])
		}
	}
	if _, _, err := cornerPosition("middle", 1920, 1080, 600, 600, 16); err == nil {
		t.Error("unknown corner accepted")
	}
	if _, _, err := cornerPosition("br", 800, 600, 600, 600, 16); err == nil {
		t.Error("oversized billboard accepted")
	}
}
