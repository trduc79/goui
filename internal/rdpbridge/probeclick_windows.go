//go:build windows

package rdpbridge

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"goui/internal/visualcode"
	"goui/internal/w32"
)

// Probe 7b's timings (plan 13.3).
const (
	probeFocusHoldSecs = 15                      // how long the helper keeps its code red
	probeRedWait       = 6 * time.Second         // for the code to turn red after probe-focus
	probeRedDwell      = 1500 * time.Millisecond // red this long before the click, as the background wait would
	probeBlackWithin   = 2 * time.Second         // pass: black this soon after the click
	probeSettleBack    = 30 * time.Second        // for the helper to take focus back afterwards
)

// ProbeClickWhileRed runs probe 7b (plan 13.3) on sess, a background session
// to the helper in session. The helper makes its code red on purpose
// (ExecProbeFocus: it holds its focus retake back and focuses a small window
// of its own); once the code has been red for 1.5 s, one click is posted on it
// with tech's focus wrap (postClickCode). It works if the code turns black
// within 2 s with the session still behind; it fails if the code stays red, or
// if the session came forward (the user's window is then given back). It then
// waits for the helper to take focus back, so the session's goodbye can be
// typed.
func ProbeClickWhileRed(ctx context.Context, sess *HostSession, session, input uintptr, p visualcode.Params, tech InputTechnique) ProbeOutcome {
	out := ProbeOutcome{Row: ProbePostedClick, Technique: tech.String()}
	end := func(v ProbeVerdict, detail string) ProbeOutcome {
		out.Verdict, out.Detail = v, detail
		return out
	}
	if w32.IsForegroundWindow(session) {
		return end(ProbeSkipped, "the session is in front: leave it behind your windows and run this again")
	}
	user := w32.GetForegroundWindow()
	res, err := sess.Call(ctx, ExecProbeFocus, strconv.Itoa(probeFocusHoldSecs))
	if err != nil {
		return end(ProbeSkipped, "probe-focus: "+err.Error())
	}
	if !res.OK {
		return end(ProbeSkipped, fmt.Sprintf("the helper refused probe-focus (%s): an older helper; update it with goui remote update", res.Data))
	}

	typer := newLineTyper(session, input, WindowCapturer{HWND: session, RestoreMinimized: true}, p, tech)
	typer.setMode(true)
	w, d := typer.w, typer.bg
	// Let the helper take focus back whatever happened, before the goodbye.
	defer func() {
		if err := w.waitBlack(ctx, time.Now(), probeSettleBack, nil); err != nil {
			Logf("host: probe 7b: the helper's code is not black again yet (%v)", err)
		}
	}()

	sighting := func() (visualcode.Tint, time.Time) {
		w.look()
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.tint, w.seen
	}
	pause := func() bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(50 * time.Millisecond):
			return true
		}
	}

	// Red, and red for a while, as the background wait would see it.
	var redSince time.Time
	for deadline := time.Now().Add(probeRedWait); ; {
		look := time.Now()
		tint, seen := sighting()
		if seen.After(look) && tint == visualcode.TintRed {
			if redSince.IsZero() {
				redSince = seen
			}
			if time.Since(redSince) >= probeRedDwell {
				break
			}
		} else if seen.After(look) {
			redSince = time.Time{}
		}
		if time.Now().After(deadline) {
			return end(ProbeInconclusive, "the helper's code did not stay red after probe-focus")
		}
		if !pause() {
			return end(ProbeSkipped, ctx.Err().Error())
		}
	}

	t0 := time.Now()
	if err := d.postClickCode(); err != nil {
		return end(ProbeInconclusive, "the posted click: "+err.Error())
	}
	for time.Since(t0) < probeBlackWithin {
		if w32.IsForegroundWindow(session) {
			if user != 0 && w32.IsWindow(user) {
				w32.ActivateWithoutKeys(user)
			}
			return end(ProbeFails, "the posted click brought the session to the front; the user's window was given back")
		}
		tint, seen := sighting()
		if seen.After(t0) && tint == visualcode.TintBlack {
			return end(ProbeWorks, fmt.Sprintf("the code turned black %v after the posted click, with the session behind", seen.Sub(t0).Round(10*time.Millisecond)))
		}
		if !pause() {
			return end(ProbeSkipped, ctx.Err().Error())
		}
	}
	return end(ProbeFails, fmt.Sprintf("the code stayed red for %v after the posted click", probeBlackWithin))
}
