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
