package rdpbridge

import "testing"

func TestStrictEnterAction(t *testing.T) {
	tests := []struct {
		strict, fg, visible bool
		send, revert        bool
	}{
		// Not strict: unchanged behaviour.
		{false, false, false, true, false},
		{false, true, false, true, false},
		// Strict: Enter only after a fresh sighting and with the session in front.
		{true, true, true, true, false},
		{true, true, false, false, false}, // unverified remote screen: type nothing more
		{true, false, true, false, true},  // text may be in another app: undo there
		{true, false, false, false, true},
	}
	for _, tt := range tests {
		send, revert := strictEnterAction(tt.strict, tt.fg, tt.visible)
		if send != tt.send || revert != tt.revert {
			t.Errorf("strictEnterAction(%v,%v,%v) = %v,%v; want %v,%v",
				tt.strict, tt.fg, tt.visible, send, revert, tt.send, tt.revert)
		}
	}
}

func TestInputModeName(t *testing.T) {
	if got := inputModeName(true); got != "background" {
		t.Fatalf("posted mode label = %q", got)
	}
	if got := inputModeName(false); got != "foreground" {
		t.Fatalf("foreground mode label = %q", got)
	}
}

func TestStrictEnterActionFor(t *testing.T) {
	// Posted mode never reverts, whatever the foreground state.
	for _, fg := range []bool{false, true} {
		if _, revert := strictEnterActionFor(true, true, fg, true); revert {
			t.Errorf("posted mode reverted (fg=%v)", fg)
		}
	}
	if send, _ := strictEnterActionFor(true, true, false, true); !send {
		t.Error("posted mode with a fresh sighting should send Enter")
	}
	if send, _ := strictEnterActionFor(true, true, false, false); send {
		t.Error("posted mode without a sighting sent Enter")
	}
	// Foreground mode keeps the old policy.
	if _, revert := strictEnterActionFor(true, false, false, true); !revert {
		t.Error("foreground mode should revert when the session is not in front")
	}
}
