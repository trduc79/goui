//go:build windows

package main

import (
	"strings"
	"testing"
	"time"

	"goui/internal/rdpbridge"
)

func TestParseFocusHold(t *testing.T) {
	for in, want := range map[string]time.Duration{"15": 15 * time.Second, " 3 ": 3 * time.Second, "40": maxFocusHold} {
		if got, err := parseFocusHold(in); err != nil || got != want {
			t.Errorf("parseFocusHold(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "0", "-1", "2.5", "ten"} {
		if _, err := parseFocusHold(in); err == nil {
			t.Errorf("parseFocusHold(%q) was accepted", in)
		}
	}
}

func TestFocusHeld(t *testing.T) {
	defer focusHoldUntil.Store(0)
	focusHoldUntil.Store(time.Now().Add(time.Second).UnixNano())
	if !focusHeld() {
		t.Error("a hold in force was not seen")
	}
	focusHoldUntil.Store(time.Now().Add(-time.Millisecond).UnixNano())
	if focusHeld() {
		t.Error("a hold that ended still counts")
	}
}

func TestSplitProbeRows(t *testing.T) {
	echo, click := splitProbeRows([]rdpbridge.ProbeRow{rdpbridge.ProbeModifierBleed, rdpbridge.ProbePostedClick})
	if len(echo) != 1 || echo[0] != rdpbridge.ProbeModifierBleed || !click {
		t.Errorf("split = %v, %v", echo, click)
	}
	if _, click := splitProbeRows(rdpbridge.ProbeRows); click {
		t.Error("the default rows include 7b")
	}
}

func TestProbeWarningNames7b(t *testing.T) {
	w := probeWarning([]rdpbridge.ProbeRow{rdpbridge.ProbePostedClick}, "insert", time.Second)
	if !strings.Contains(w, "7b") || strings.Contains(w, "Shift") {
		t.Errorf("warning: %s", w)
	}
}
