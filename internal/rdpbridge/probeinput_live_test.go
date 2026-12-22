//go:build windows

package rdpbridge

import (
	"context"
	"os"
	"testing"
	"time"

	"goui/internal/visualcode"
	"goui/internal/w32"
)

// TestLiveDecoyRows runs the decoy rows against goui's own windows: a local
// billboard with the helper's echoing idle code stands in for the session,
// and a second one is the decoy. It checks the mechanics (the decoy comes
// forward without a key, Shift is released, the real keys land in the decoy,
// the echo is read), not a remote desktop client's habits. It takes the
// foreground for a few seconds, presses Shift and types into those windows,
// so it runs only when GOUI_PROBE_LIVE=1.
func TestLiveDecoyRows(t *testing.T) {
	if os.Getenv("GOUI_PROBE_LIVE") == "" {
		t.Skip("set GOUI_PROBE_LIVE=1 to run (takes the foreground for a few seconds and presses keys into goui's own windows)")
	}
	p := visualcode.Default()
	helper, err := NewBillboard("goui probe test - helper", 120, 120, 600, 600)
	if err != nil {
		t.Fatal(err)
	}
	defer helper.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	stop, err := echoIdle(ctx, helper, p)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	w := &codeWatcher{capture: WindowCapturer{HWND: helper.HWND()}, params: p}
	for deadline := time.Now().Add(5 * time.Second); !w.helperEchoes(); {
		if time.Now().After(deadline) {
			t.Fatal("the stand-in helper's idle code was not read as an echoing one")
		}
		w.look()
		time.Sleep(50 * time.Millisecond)
	}
	decoy, err := NewBillboard("goui probe test - decoy", 760, 120, 400, 160)
	if err != nil {
		t.Fatal(err)
	}
	defer decoy.Close()
	user := w32.GetForegroundWindow()
	giveBack := func() {
		if user != 0 && !w32.IsForegroundWindow(user) {
			w32.ActivateWithoutKeys(user)
		}
	}
	defer giveBack()

	e := &probeEnv{
		w:       w,
		session: helper.HWND(),
		decoy:   decoy,
		post: func(text string, tech InputTechnique, checkModifiers bool) error {
			return postKeysChecked(helper.HWND(), text, 8*time.Millisecond, tech, checkModifiers)
		},
	}
	for _, out := range []ProbeOutcome{
		e.bleed(ctx, InputPost),
		e.capture(ctx, InputPost),
		e.interleave(ctx, giveBack),
	} {
		t.Logf("#%s %s: %s: %s (probe %q, echo %q, sent %q, decoy %q)", out.Row, out.Technique, out.Verdict, out.Detail, out.Probe, out.Echo, out.Sent, out.Decoy)
		if out.Verdict == ProbeSkipped || out.Verdict == ProbeInconclusive {
			t.Errorf("#%s did not measure: %s", out.Row, out.Detail)
		}
		if out.Row == ProbeLocalCapture && out.Verdict != ProbeClean {
			// goui's own window takes no keys from another: anything else is
			// the probe's own mistake.
			t.Errorf("#12 against goui's own windows should be clean: %s", out.Detail)
		}
	}
	if w32.KeyHeld(w32.VK_SHIFT) {
		t.Error("Shift is still down after the rows")
	}
}
