//go:build windows

package main

import (
	"strings"
	"testing"
	"time"

	"goui/internal/rdpbridge"
)

func TestParseProbeTechniques(t *testing.T) {
	got, err := parseProbeTechniques("focus, attach,sendtimeout")
	if err != nil || len(got) != 3 || got[1] != rdpbridge.InputAttachFocus {
		t.Fatalf("got %v, %v", got, err)
	}
	for _, bad := range []string{"auto", "focus,bogus", ""} {
		if _, err := parseProbeTechniques(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// TestProbeInputRefusesBadOptionsFirst: wrong options are refused before the
// warning, the countdown or any window.
func TestProbeInputRefusesBadOptionsFirst(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-rows", "7c"}, "-rows"},
		{[]string{"-techniques", "auto"}, "-techniques"},
		{[]string{"extra"}, "usage"},
	} {
		if err := cmdRemoteProbeInput(c.args); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.args, err, c.want)
		}
	}
}

// TestProbeWarning: the warning names what happens to the screen and how to
// stop, for the rows that run.
func TestProbeWarning(t *testing.T) {
	all := probeWarning(rdpbridge.ProbeRows, "insert", 3*time.Second)
	for _, want := range []string{"Shift", "abc123", "decoy", "hands off", "insert five times"} {
		if !strings.Contains(all, want) {
			t.Errorf("the warning does not say %q: %s", want, all)
		}
	}
	only11 := probeWarning([]rdpbridge.ProbeRow{rdpbridge.ProbeRemoteInterleave}, "insert", time.Second)
	if strings.Contains(only11, "Shift") {
		t.Errorf("row 11 alone presses no Shift: %s", only11)
	}
}

func TestProbeReportText(t *testing.T) {
	out := probeReportText(rdpbridge.ProbeInputReport{
		Client: "mstsc.exe 10.0.26100.1", Delivers: []string{"focus", "attach"}, TakesForeground: []string{"sendtimeout"},
		Outcomes: []rdpbridge.ProbeOutcome{{Row: rdpbridge.ProbeModifierBleed, Technique: "focus", Verdict: rdpbridge.ProbeClean, Detail: "no posted key was shifted"}},
	})
	for _, want := range []string{"mstsc.exe 10.0.26100.1", "Caps Lock off", "focus, attach", "front, left out: sendtimeout", "#10", "clean", "no posted key was shifted"} {
		if !strings.Contains(out, want) {
			t.Errorf("the report does not show %q:\n%s", want, out)
		}
	}
}
