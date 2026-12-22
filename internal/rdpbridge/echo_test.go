package rdpbridge

import (
	"context"
	"strings"
	"testing"
	"time"

	"goui/internal/visualcode"
)

func TestIdleEchoShowsOnlyProbeLines(t *testing.T) {
	long := "xjbcde " + strings.Repeat("a", 100)
	for _, c := range []struct{ partial, want string }{
		{"", ""},
		{"x", ""},
		{"xj", "xj"},
		{"XJbcde abc", "XJbcde abc"},
		{"hunter2", ""},        // a password typed into the wrong window never shows
		{"K 7ABC", ""},         // nor a knock being typed
		{"axjbcde", ""},        // the prefix must start the line
		{long, long[:echoMax]}, // cut to echoMax
	} {
		if got := idleEcho(c.partial); got != c.want {
			t.Errorf("idleEcho(%q) = %q, want %q", c.partial, got, c.want)
		}
	}
	// A cut never splits a character a layout produced.
	accented := "xj" + strings.Repeat("é", 40)
	if got := idleEcho(accented); len(got) > echoMax || !strings.HasPrefix(accented, got) || strings.ContainsRune(got, '\uFFFD') || !utf8Valid(got) {
		t.Errorf("cut %q is not a whole-character prefix of at most %d bytes", got, echoMax)
	}
}

func utf8Valid(s string) bool { return strings.ToValidUTF8(s, "?") == s }

func TestCutBytesKeepsWholeCharacters(t *testing.T) {
	for _, c := range []struct {
		s    string
		n    int
		want string
	}{
		{"xjab", 10, "xjab"},
		{"xjab", 4, "xjab"},
		{"xjab", 3, "xja"},
		{"xjé", 3, "xj"}, // é is two bytes: cutting at 3 would split it
		{"xjé", 4, "xjé"},
		{"xjab", 0, ""},
		{"xjab", -1, ""},
	} {
		if got := cutBytes(c.s, c.n); got != c.want {
			t.Errorf("cutBytes(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
	}
}

func TestIdlePayloadRoundTrip(t *testing.T) {
	for _, echo := range []string{"", "xjbcde abc", "xj" + strings.Repeat("z", 46)} {
		idle, echoes, got := parseIdlePayload(idleCodePayload(echo))
		if !idle || !echoes || got != echo {
			t.Errorf("echo %q: idle=%v echoes=%v got %q", echo, idle, echoes, got)
		}
	}
	// An older helper: idle, but no echo.
	if idle, echoes, _ := parseIdlePayload([]byte("idle")); !idle || echoes {
		t.Errorf("old idle code: idle=%v echoes=%v", idle, echoes)
	}
	for _, p := range []string{"", "idl", "idler", "frame", "\x00idle"} {
		if idle, _, _ := parseIdlePayload([]byte(p)); idle {
			t.Errorf("%q taken for an idle code", p)
		}
	}
}

// The longest idle code fits in one code at every error-correction level.
func TestIdlePayloadFitsTheCode(t *testing.T) {
	payload := idleCodePayload("xj" + strings.Repeat("e", echoMax-2))
	for _, r := range []visualcode.Resistance{visualcode.ResistanceLow, visualcode.ResistanceMedium, visualcode.ResistanceHigh} {
		p := visualcode.Default()
		p.Resistance = r
		if _, err := p.Encode(visualcode.Header{Ver: 1, Seq: 0, Total: 1}, payload); err != nil {
			t.Errorf("resistance %v: %v", r, err)
		}
	}
}

func TestNewProbeLine(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		probe, err := newProbeLine()
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(probe, echoPrefix) || !strings.HasSuffix(probe, " "+probeAlphabet) {
			t.Fatalf("probe %q: wrong shape", probe)
		}
		nonce := probe[len(echoPrefix) : len(echoPrefix)+probeNonceLen]
		for _, r := range nonce {
			if !strings.ContainsRune(probeNonceLetters, r) {
				t.Fatalf("probe %q: nonce letter %q is not layout-invariant", probe, r)
			}
		}
		if len(probe) > echoMax {
			t.Fatalf("probe %q is longer than the echo (%d bytes)", probe, echoMax)
		}
		if idleEcho(probe) != probe {
			t.Fatalf("probe %q is not echoed whole", probe)
		}
		// Every key the posted typer can send.
		for _, r := range probe {
			if keyFor(r) == 0 {
				t.Fatalf("probe %q: %q cannot be posted", probe, r)
			}
		}
		seen[nonce] = true
	}
	if len(seen) < 2 {
		t.Fatal("the nonce does not change")
	}
}

func TestClassifyEcho(t *testing.T) {
	probe := "xjbcde " + probeAlphabet
	// AZERTY without Shift: the digit row types symbols; a and q, z and w swap.
	azerty := strings.NewReplacer("a", "q", "q", "a", "z", "w", "w", "z", "2", "é", "3", "\"", "4", "'", "5", "(", "6", "-", "7", "è").Replace(probe)
	for _, c := range []struct {
		name, echo string
		want       echoResult
	}{
		{"nothing", "", echoNone},
		{"another line", "xjzzzz abc", echoNone},
		{"exact", probe, echoDelivered},
		{"caps lock", strings.ToUpper(probe), echoCapsLock},
		{"mixed case", "XJbcde " + strings.ToUpper(probeAlphabet[:5]) + probeAlphabet[5:], echoDelivered},
		{"after an earlier partial line", "xjpppp abcxjbcde " + probeAlphabet, echoDelivered},
		{"keys still arriving or lost", probe[:20], echoIncomplete},
		{"azerty", azerty, echoLayout},
	} {
		got, differ := classifyEcho(probe, c.echo)
		if got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
		if c.want == echoLayout && len(differ) == 0 {
			t.Errorf("%s: no differing keys listed", c.name)
		}
		if c.want == echoLayout && !strings.Contains(strings.Join(differ, " "), "2>é") {
			t.Errorf("%s: differences %v do not name 2>é", c.name, differ)
		}
		if complete := echoComplete(probe, c.echo); complete != (c.want != echoNone && c.want != echoIncomplete) {
			t.Errorf("%s: echoComplete = %v", c.name, complete)
		}
	}
}

func TestWatcherReadsTheEcho(t *testing.T) {
	w, scr, p := newTestWatcher(t, ptr(darkBlack))
	w.look()
	if !w.helperIdle() || w.helperEchoes() {
		t.Fatalf("old idle code: idle=%v echoes=%v", w.helperIdle(), w.helperEchoes())
	}
	scr.show(sessionShowing(t, p, ptr(darkBlack), idleCodePayload("")))
	w.look()
	if !w.helperIdle() || !w.helperEchoes() {
		t.Fatalf("echoing idle code: idle=%v echoes=%v", w.helperIdle(), w.helperEchoes())
	}
}

func TestWaitEcho(t *testing.T) {
	probe := "xjbcde " + probeAlphabet
	w, scr, p := newTestWatcher(t, ptr(darkBlack))
	scr.show(sessionShowing(t, p, ptr(darkBlack), idleCodePayload("")))
	half := sessionShowing(t, p, ptr(darkBlack), idleCodePayload(probe[:15]))
	whole := sessionShowing(t, p, ptr(darkBlack), idleCodePayload(probe))
	go func() {
		time.Sleep(60 * time.Millisecond)
		scr.show(half)
		time.Sleep(60 * time.Millisecond)
		scr.show(whole)
	}()
	echo, ok := w.waitEcho(context.Background(), probe, 2*time.Second)
	if !ok || echo != probe {
		t.Fatalf("waitEcho = %q, %v; want the whole probe", echo, ok)
	}

	// Nothing arrives: not delivered, after the timeout.
	w2, scr2, _ := newTestWatcher(t, ptr(darkBlack))
	scr2.show(sessionShowing(t, p, ptr(darkBlack), idleCodePayload("")))
	start := time.Now()
	if echo, ok := w2.waitEcho(context.Background(), probe, 100*time.Millisecond); ok || echo != "" {
		t.Fatalf("waitEcho with no echo = %q, %v", echo, ok)
	}
	if time.Since(start) < 100*time.Millisecond {
		t.Fatal("gave up before the timeout")
	}

	// Only part arrives: returned at the timeout, for classifyEcho to call incomplete.
	w3, scr3, _ := newTestWatcher(t, ptr(darkBlack))
	scr3.show(half)
	echo, ok = w3.waitEcho(context.Background(), probe, 100*time.Millisecond)
	if r, _ := classifyEcho(probe, echo); !ok || r != echoIncomplete {
		t.Fatalf("partial echo = %q, %v (%v)", echo, ok, r)
	}
}
