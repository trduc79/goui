package rdpbridge

import (
	"crypto/rand"
	"fmt"
	"strings"
	"unicode/utf8"
)

// The helper's idle code echoes probe lines (plan 13.4). While it waits for a
// knock, an older helper shows the idle code with the payload "idle"; a newer
// one shows "idle", a mark byte, and the echo: the line typed into the
// billboard so far, but only when it is a probe line. The host posts a probe
// line, without the Enter that would submit it, and reads the echo from the
// idle code, which tells it whether the keys arrived and whether the keyboard
// layout types what the link needs. The knock's leading Enter ends the probe
// line later, and the helper skips it as a garbled line.

const (
	// echoPrefix starts every probe line. x and j sit on the same keys in the
	// US, UK, AZERTY, QWERTZ and Nordic layouts, so the prefix arrives intact
	// even on a layout goui does not support.
	echoPrefix = "xj"
	// echoMax is the most of a probe line the idle code shows, in bytes.
	echoMax = 48
	// echoMark follows "idle" in the idle code of a helper that echoes.
	echoMark = '\x01'
	// probeNonceLetters are on the same keys in all those layouts too (not a,
	// q, w, z, y or m), so the nonce identifies the probe on any of them.
	probeNonceLetters = "bcdefghilnoprstuvx"
	probeNonceLen     = 4
	// probeAlphabet is every symbol the link types: Base32, lower case as
	// posted keys send it. With the k of the knock and the space, it covers
	// every key the host types.
	probeAlphabet = "abcdefghijklmnopqrstuvwxyz234567"
)

// idleEcho is what the idle code shows of the partial line typed into the
// billboard: the line when it is a probe line (it starts with echoPrefix, in
// any case), cut to echoMax bytes; otherwise nothing. Nothing else typed into
// the billboard, a password typed into the wrong window say, ever appears in
// the code.
func idleEcho(partial string) string {
	if len(partial) < len(echoPrefix) || !strings.EqualFold(partial[:len(echoPrefix)], echoPrefix) {
		return ""
	}
	return cutBytes(partial, echoMax)
}

// cutBytes cuts s to at most n bytes without splitting a character, such as
// an é that a foreign layout produced.
func cutBytes(s string, n int) string {
	if n < 0 {
		n = 0
	}
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// idleCodePayload is the idle code of a helper that echoes, showing echo.
func idleCodePayload(echo string) []byte {
	return append(append(append([]byte(nil), idlePayload...), echoMark), echo...)
}

// parseIdlePayload reads a code's payload as an idle code. idle reports that
// the helper waits for a knock; echoes that it is a helper that echoes probe
// lines; echo is what it shows. An older helper's idle code is idle without
// echoes.
func parseIdlePayload(p []byte) (idle, echoes bool, echo string) {
	if len(p) < len(idlePayload) || string(p[:len(idlePayload)]) != string(idlePayload) {
		return false, false, ""
	}
	rest := p[len(idlePayload):]
	switch {
	case len(rest) == 0:
		return true, false, ""
	case rest[0] == echoMark:
		return true, true, string(rest[1:])
	}
	return false, false, "" // not an idle code: "idle" followed by something else
}

// newProbeLine returns a probe line: echoPrefix, a random nonce, a space and
// probeAlphabet.
func newProbeLine() (string, error) {
	b := make([]byte, probeNonceLen)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i := range b {
		b[i] = probeNonceLetters[int(b[i])%len(probeNonceLetters)]
	}
	return echoPrefix + string(b) + " " + probeAlphabet, nil
}

// echoResult is what an echo says about a probe line (plan 13.4).
type echoResult int

const (
	echoNone       echoResult = iota // nothing of the probe arrived: not delivered with this technique
	echoDelivered                    // arrived as typed (either case): the layout covers every key the link types
	echoCapsLock                     // arrived in upper case: Caps Lock is on, which is fine (the helper decodes either case)
	echoLayout                       // arrived, but some keys typed other characters: a layout goui does not support
	echoIncomplete                   // the prefix and nonce arrived, but keys after them were lost
)

func (r echoResult) String() string {
	switch r {
	case echoDelivered:
		return "delivered"
	case echoCapsLock:
		return "delivered, Caps Lock on"
	case echoLayout:
		return "delivered, layout not supported"
	case echoIncomplete:
		return "keys lost"
	}
	return "not delivered"
}

// classifyEcho compares what the idle code echoed with the probe line that was
// posted. The probe is found in the echo by its prefix and nonce, in any case,
// so an earlier partial line in front of it does not matter. For echoLayout it
// also lists the keys that typed something else, as "want>got".
func classifyEcho(probe, echo string) (echoResult, []string) {
	key := asciiLower(probe[:len(echoPrefix)+probeNonceLen])
	i := strings.Index(asciiLower(echo), key)
	if i < 0 {
		return echoNone, nil
	}
	want, got := []rune(probe), []rune(echo[i:])
	if len(got) < len(want) {
		return echoIncomplete, nil
	}
	got = got[:len(want)]
	if string(got) == probe {
		return echoDelivered, nil
	}
	if string(got) == asciiUpper(probe) {
		return echoCapsLock, nil
	}
	if strings.EqualFold(string(got), probe) {
		return echoDelivered, nil // mixed case: Shift or Caps Lock changed part of it, which the helper ignores
	}
	var differ []string
	for j := range want {
		if !strings.EqualFold(string(want[j]), string(got[j])) {
			differ = append(differ, fmt.Sprintf("%c>%c", want[j], got[j]))
		}
	}
	return echoLayout, differ
}

// echoComplete reports whether echo holds the whole probe line, so the host
// can stop waiting for more keys.
func echoComplete(probe, echo string) bool {
	r, _ := classifyEcho(probe, echo)
	return r != echoNone && r != echoIncomplete
}

// asciiLower and asciiUpper change only ASCII letters, so byte offsets stay
// the same as in the original string.
func asciiLower(s string) string { return mapASCII(s, 'A', 'Z', 'a'-'A') }
func asciiUpper(s string) string { return mapASCII(s, 'a', 'z', -('a' - 'A')) }

func mapASCII(s string, lo, hi byte, delta int) string {
	b := []byte(s)
	for i, c := range b {
		if c >= lo && c <= hi {
			b[i] = byte(int(c) + delta)
		}
	}
	return string(b)
}
