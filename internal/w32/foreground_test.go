//go:build windows

package w32

import "testing"

func TestShouldGiveBackForeground(t *testing.T) {
	const app, user, other = 0x10, 0x20, 0x30
	cases := []struct {
		name               string
		appRoot, orig, cur uintptr
		alive, want        bool
	}{
		{"app took the user's foreground", app, user, app, true, true},
		{"user was in the app", app, app, app, true, false},
		{"app is not in front", app, user, user, true, false},
		{"user moved to another window", app, user, other, true, false},
		{"original window is gone", app, user, app, false, false},
		{"no original recorded", app, 0, app, true, false},
		{"no app window", 0, user, 0, true, false},
	}
	for _, c := range cases {
		if got := shouldGiveBackForeground(c.appRoot, c.orig, c.cur, c.alive); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
