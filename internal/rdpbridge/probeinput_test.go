package rdpbridge

import (
	"reflect"
	"strings"
	"testing"
)

// A probe line as newProbeLine makes it: prefix, nonce, space, alphabet.
const testProbe = "xjkmpq " + probeAlphabet

func TestParseProbeRows(t *testing.T) {
	for in, want := range map[string][]ProbeRow{
		"":         ProbeRows,
		"all":      ProbeRows,
		"12,10":    {ProbeModifierBleed, ProbeLocalCapture}, // in run order
		"#11":      {ProbeRemoteInterleave},
		" 10 , 10": {ProbeModifierBleed},
		"7b":       {ProbePostedClick},
		"7b,10":    {ProbeModifierBleed, ProbePostedClick}, // 7b always last
	} {
		got, err := ParseProbeRows(in)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("ParseProbeRows(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := ParseProbeRows("10,7c"); err == nil {
		t.Error("an unknown row was accepted")
	}
}

func TestJudgeBleed(t *testing.T) {
	upper := strings.ToUpper(testProbe)
	mixed := "xjKmpq " + probeAlphabet
	shifted := "XJKMPQ ABCDEFGHIJKLMNOPQRSTUVWXYZ@#$%^&"
	for _, c := range []struct {
		echo string
		caps bool
		want ProbeVerdict
	}{
		{testProbe, false, ProbeClean},
		{upper, false, ProbePositive},
		{mixed, false, ProbePositive},
		{upper, true, ProbeClean},        // Caps Lock on: upper case is what no bleed looks like
		{testProbe, true, ProbePositive}, // ... and lower case is Shift cancelling it
		{"", false, ProbeInconclusive},
		{testProbe[:20], false, ProbeInconclusive},
		// Seen live on 2026-12-23 in a local window: Shift turned the digits 234567
		// into their US symbols as well as the letters into capitals.
		{shifted, false, ProbePositive},
		{"xjkmpq abcdefghijklmnopqrstuvwxyz@#$%^&", true, ProbePositive},       // Caps Lock on: Shift makes lower case
		{"xjkmpq abcdefghijklmnopqrstuvwxyz\"#$%^&", false, ProbeInconclusive}, // not a US layout
		{"xjkmpq abcdefghijklmnopqrstuvwxyz234568", false, ProbeInconclusive},  // a different key
	} {
		got, detail := judgeBleed(testProbe, c.echo, c.caps)
		if got != c.want {
			t.Errorf("judgeBleed(%q, caps=%v) = %v (%s), want %v", c.echo, c.caps, got, detail, c.want)
		}
	}
	if _, d := judgeBleed(testProbe, mixed, false); !strings.Contains(d, "1 of") {
		t.Errorf("a partial bleed should say how many keys: %s", d)
	}
	if _, d := judgeBleed(testProbe, shifted, false); !strings.Contains(d, "every posted key") {
		t.Errorf("a whole bleed should say every key was shifted: %s", d)
	}
}

func TestJudgeCapture(t *testing.T) {
	for _, c := range []struct {
		name, echo, got string
		want            ProbeVerdict
	}{
		{"clean", testProbe, "abc123", ProbeClean},
		{"clean with Caps Lock", strings.ToUpper(testProbe), "ABC123", ProbeClean},
		{"the decoy lost keys", testProbe, "ab", ProbePositive},
		{"the keys reached the session", testProbe + "abc", "abc123", ProbePositive},
		{"mixed into the line", "xjkm" + "a" + "pq " + probeAlphabet, "abc123", ProbePositive},
		{"lost and reached", testProbe + "c1", "ab23", ProbePositive},
		{"the probe did not come back", "", "abc123", ProbeInconclusive},
		{"lost even without an echo", "", "a", ProbePositive},
	} {
		got, detail := judgeCapture(testProbe, c.echo, "abc123", c.got)
		if got != c.want {
			t.Errorf("%s: judgeCapture = %v (%s), want %v", c.name, got, detail, c.want)
		}
	}
}

func TestJudgeInterleave(t *testing.T) {
	for _, c := range []struct {
		name, echo string
		want       ProbeVerdict
	}{
		{"the keys went elsewhere", testProbe, ProbeClean},
		{"appended", testProbe + "decoy", ProbeClean},
		{"mixed", "xjkmdepq " + probeAlphabet[:5] + "coy" + probeAlphabet[5:], ProbePositive},
		{"one key inside", testProbe[:10] + "d" + testProbe[10:] + "ecoy", ProbePositive},
		{"hidden", "", ProbeInconclusive},
		{"lost keys", testProbe[:15], ProbeInconclusive},
	} {
		got, detail := judgeInterleave(testProbe, c.echo, "decoy")
		if got != c.want {
			t.Errorf("%s: judgeInterleave = %v (%s), want %v", c.name, got, detail, c.want)
		}
	}
}

func TestResidue(t *testing.T) {
	for _, c := range []struct {
		want, got, rest string
		whole           bool
	}{
		{"abc", "abc", "", true},
		{"abc", "axbyc", "xy", true},
		{"abc", "abcz", "z", true},
		{"abc", "ab", "", false},
		{"", "xyz", "xyz", true},
	} {
		rest, whole := residue(c.want, c.got)
		if rest != c.rest || whole != c.whole {
			t.Errorf("residue(%q, %q) = %q, %v; want %q, %v", c.want, c.got, rest, whole, c.rest, c.whole)
		}
	}
}
