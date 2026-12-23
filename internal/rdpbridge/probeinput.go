package rdpbridge

import (
	"fmt"
	"strings"
)

// Decoy probes, plan 13.7: do the remote desktop client's own keyboard habits
// mix with background input? Each row posts one probe line to the helper's
// idle code while real keys go to a goui-owned window, and reads the result
// back from the echo. Real Ctrl is never pressed, and no key goes to the app
// the user has in front (decision 1 in section 15 of the plan).

// ProbeRow names a decoy probe by its row in the plan's probe table.
type ProbeRow string

const (
	// ProbeModifierBleed (#10): the decoy in front, real Shift held while a
	// probe line is posted. Shifted letters in the echo mean the client mixes
	// the real modifier state into posted keys.
	ProbeModifierBleed ProbeRow = "10"
	// ProbeRemoteInterleave (#11): the session in front, real keys typed into
	// it while a probe line is posted. Keys inside the line mean the two
	// streams mix.
	ProbeRemoteInterleave ProbeRow = "11"
	// ProbeLocalCapture (#12): the decoy in front, real keys typed into it
	// while a probe line is posted. Keys missing from the decoy, or found in
	// the echo, mean the client takes the user's keys while it believes it has
	// focus.
	ProbeLocalCapture ProbeRow = "12"
	// ProbePostedClick (7b, plan 13.3): the helper makes its code red on
	// purpose (probe-focus), and the host posts one click on it, wrapped in
	// the technique, while the session stays behind. Black within 2 s: a
	// posted click gives the billboard focus. It needs a session, so the link
	// key, and is run only when asked for by name.
	ProbePostedClick ProbeRow = "7b"
)

// ProbeRows are every decoy row, in the order they run: the two with the
// decoy in front first, so it is brought forward once. 7b is not among them:
// it needs the link key.
var ProbeRows = []ProbeRow{ProbeModifierBleed, ProbeLocalCapture, ProbeRemoteInterleave}

// ParseProbeRows reads a comma list such as "10,12" ("all" or empty: rows 10,
// 12 and 11; 7b only by name, last).
func ParseProbeRows(s string) ([]ProbeRow, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == "all" {
		return append([]ProbeRow(nil), ProbeRows...), nil
	}
	seen := map[ProbeRow]bool{}
	for _, part := range strings.Split(s, ",") {
		r := ProbeRow(strings.TrimPrefix(strings.TrimSpace(part), "#"))
		switch r {
		case ProbeModifierBleed, ProbeRemoteInterleave, ProbeLocalCapture, ProbePostedClick:
			seen[r] = true
		default:
			return nil, fmt.Errorf("unknown probe row %q: use 10, 11, 12 or 7b", part)
		}
	}
	var out []ProbeRow
	for _, r := range append(append([]ProbeRow(nil), ProbeRows...), ProbePostedClick) {
		if seen[r] {
			out = append(out, r)
		}
	}
	return out, nil
}

// ProbeVerdict is what a row found.
type ProbeVerdict string

const (
	ProbeClean        ProbeVerdict = "clean"        // the client kept the two streams apart
	ProbePositive     ProbeVerdict = "positive"     // they mixed: the plan's "Then" column applies
	ProbeInconclusive ProbeVerdict = "inconclusive" // the probe line itself did not come back whole
	ProbeSkipped      ProbeVerdict = "skipped"      // the row did not run (see Detail)
	// 7b answers a different question (can a posted click give focus?), so it
	// has its own two verdicts.
	ProbeWorks ProbeVerdict = "works" // 7b: the posted click turned the code black
	ProbeFails ProbeVerdict = "fails" // 7b: it did not, or it brought the session forward
)

// ProbeOutcome is one row's result.
type ProbeOutcome struct {
	Row       ProbeRow     `json:"row"`
	Technique string       `json:"technique"` // how the probe line was posted
	Verdict   ProbeVerdict `json:"verdict"`
	Detail    string       `json:"detail"`
	Probe     string       `json:"probe,omitempty"` // the posted line
	Echo      string       `json:"echo,omitempty"`  // what the helper's idle code showed
	Sent      string       `json:"sent,omitempty"`  // the real keys typed (#11, #12)
	Decoy     string       `json:"decoy,omitempty"` // what the decoy window received (#12)
}

// probeSegment returns the part of echo that holds the probe line, found by
// its prefix and nonce in any case, and whether all of it arrived.
func probeSegment(probe, echo string) (string, bool) {
	key := asciiLower(probe[:len(echoPrefix)+probeNonceLen])
	i := strings.Index(asciiLower(echo), key)
	if i < 0 {
		return "", false
	}
	if len(echo)-i < len(probe) {
		return echo[i:], false
	}
	return echo[i : i+len(probe)], true
}

// usShiftedDigits are what Shift makes of the digits 0-9 on a US keyboard:
// the symbol at index d is Shift+d. The probe line's digits come back as these
// when the real Shift bleeds into posted keys.
const usShiftedDigits = ")!@#$%^&*("

// judgeBleed reads row #10: the probe line was posted while Shift was held on
// the local keyboard. capsOn is Caps Lock's state, which flips the case the
// helper should show. A letter in the other case, or a digit that came back as
// its US shifted symbol, is a shifted key.
func judgeBleed(probe, echo string, capsOn bool) (ProbeVerdict, string) {
	seg, whole := probeSegment(probe, echo)
	if !whole || len(seg) != len(probe) {
		r, _ := classifyEcho(probe, echo)
		return ProbeInconclusive, "the probe line did not come back whole (" + r.String() + ")"
	}
	keys, shifted := 0, 0
	for i := 0; i < len(probe); i++ {
		want, got := probe[i], seg[i]
		switch {
		case want >= 'a' && want <= 'z':
			if got|0x20 != want { // ASCII lower case
				return ProbeInconclusive, fmt.Sprintf("the probe line came back as %q, not %q: another keyboard layout?", seg, probe)
			}
			keys++
			if (got >= 'A' && got <= 'Z') != capsOn {
				shifted++
			}
		case want >= '0' && want <= '9':
			keys++
			if got == usShiftedDigits[want-'0'] {
				shifted++
			} else if got != want {
				return ProbeInconclusive, fmt.Sprintf("the probe line came back as %q, not %q: another keyboard layout?", seg, probe)
			}
		default:
			if got != want {
				return ProbeInconclusive, fmt.Sprintf("the probe line came back as %q, not %q: another keyboard layout?", seg, probe)
			}
		}
	}
	switch {
	case shifted == 0:
		return ProbeClean, "no posted key was shifted while Shift was held"
	case shifted == keys:
		return ProbePositive, "every posted key was shifted: the client combines the real Shift with posted keys"
	}
	return ProbePositive, fmt.Sprintf("%d of %d posted keys were shifted: the client combines the real Shift with posted keys", shifted, keys)
}

// judgeCapture reads row #12: sent was typed for real into the decoy while
// the probe line was posted; got is what the decoy received.
func judgeCapture(probe, echo, sent, got string) (ProbeVerdict, string) {
	var found []string
	if asciiLower(got) != asciiLower(sent) { // Caps Lock may change the case
		found = append(found, fmt.Sprintf("the decoy got %q of %q", got, sent))
	}
	rest, whole := residue(asciiLower(probe), asciiLower(echo))
	if whole && rest != "" {
		found = append(found, fmt.Sprintf("the session got %q besides the probe line", rest))
	}
	switch {
	case len(found) > 0:
		return ProbePositive, strings.Join(found, "; ") + ": the client takes local keys while it believes it has focus"
	case !whole:
		r, _ := classifyEcho(probe, echo)
		return ProbeInconclusive, "the decoy got every key, but the probe line did not come back whole (" + r.String() + ")"
	}
	return ProbeClean, "the decoy got every key and none reached the session"
}

// judgeInterleave reads row #11: sent was typed for real into the session
// (in front) while the probe line was posted to it.
func judgeInterleave(probe, echo, sent string) (ProbeVerdict, string) {
	p, e := asciiLower(probe), asciiLower(echo)
	if e == "" {
		// The idle code shows only a line that starts with the probe prefix.
		return ProbeInconclusive, "nothing was echoed: the typed keys came first, which hides the line, or nothing arrived"
	}
	rest, whole := residue(p, e)
	switch {
	case !whole:
		r, _ := classifyEcho(probe, echo)
		return ProbeInconclusive, "the probe line did not come back whole (" + r.String() + ")"
	case rest == "":
		return ProbeClean, "the typed keys did not reach the posted line"
	case strings.HasPrefix(e, p):
		return ProbeClean, fmt.Sprintf("not mixed: the typed keys (%q) came after the whole posted line, which they extended", rest)
	}
	return ProbePositive, fmt.Sprintf("the typed keys (%q) landed inside the posted line: the two streams mix", rest)
}

// residue removes want from got as a subsequence, leftmost first, and returns
// what is left of got; whole is false when got does not hold all of want.
func residue(want, got string) (rest string, whole bool) {
	var b strings.Builder
	i := 0
	for j := 0; j < len(got); j++ {
		if i < len(want) && got[j] == want[i] {
			i++
			continue
		}
		b.WriteByte(got[j])
	}
	return b.String(), i == len(want)
}
