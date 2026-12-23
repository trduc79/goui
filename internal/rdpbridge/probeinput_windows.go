//go:build windows

package rdpbridge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"goui/internal/visualcode"
	"goui/internal/w32"
)

// ProbeInputOptions are the settings of ProbeInput.
type ProbeInputOptions struct {
	Rows []ProbeRow // default ProbeRows
	// Techniques are measured by rows #10 and #12, each that delivers a clean
	// probe line first. Default: the ladder's, focus, attach and sendtimeout.
	Techniques []InputTechnique
}

// ProbeInputReport is what ProbeInput found.
type ProbeInputReport struct {
	Client   string   `json:"client"`    // the remote desktop client and its version
	CapsLock bool     `json:"caps_lock"` // Caps Lock was on (row #10 reads case)
	Delivers []string `json:"delivers"`  // techniques whose clean probe line came back whole
	// TakesForeground are techniques whose baseline brought the session to the
	// front by itself: not usable in the background, so not measured.
	TakesForeground []string       `json:"takes_foreground,omitempty"`
	Outcomes        []ProbeOutcome `json:"outcomes"`
}

const (
	// probeQuiet is how long the local keyboard and mouse must have been idle
	// before a row starts: the user's own keys would blur the measurement.
	probeQuiet     = time.Second
	probeQuietWait = 10 * time.Second
	// probeSettle is how long the echo is watched after the probe line is
	// whole, for real keys that arrive after it.
	probeSettle = 400 * time.Millisecond
)

// The real keys the rows type: plain letters and digits, no modifier.
const (
	probeDecoyKeys   = "abc123" // #12, into the decoy
	probeSessionKeys = "decoy"  // #11, into the session (the helper's billboard)
)

// probeShift is set while row #10 holds Shift down.
var probeShift atomic.Bool

// ReleaseProbeKeys lets go of a key a decoy probe holds down. An emergency
// stop calls it before the process exits, so Shift never stays down.
func ReleaseProbeKeys() {
	if probeShift.Swap(false) {
		_ = w32.KeyEvent(w32.VK_SHIFT, false, true)
	}
}

// ProbeInput runs the decoy probes against the helper's idle echo in session
// (plan 13.7). It needs an idle helper that echoes probe lines; no link key and
// no session are involved. A small goui window (the decoy) takes the local
// foreground for the rows that need it; row #11 brings the session forward.
// Both are activated without any key, and the user's window is given back on
// every way out. Real keys go only to the decoy and to the session's billboard;
// real Ctrl is never pressed.
func ProbeInput(ctx context.Context, session, input uintptr, p visualcode.Params, o ProbeInputOptions) (ProbeInputReport, error) {
	var rep ProbeInputReport
	rows := o.Rows
	if len(rows) == 0 {
		rows = ProbeRows
	}
	techs := o.Techniques
	if len(techs) == 0 {
		techs = ladderOrder
	}
	if !validInputTarget(session, input) {
		return rep, fmt.Errorf("rdpbridge: window %#x is not the input window of session %#x", input, session)
	}
	// The user's window, given back on every way out: the rows move the
	// foreground on purpose, and a technique may move it on its own (attach did
	// in mstsc: its SetFocus activates the session's top-level window).
	user := w32.GetForegroundWindow()
	giveBack := func() {
		if user != 0 && w32.IsWindow(user) && !w32.IsForegroundWindow(user) {
			if !w32.ActivateWithoutKeys(user) {
				Logf("host: probe-input could not give your window %#x the foreground back", user)
			}
		}
	}
	defer giveBack()
	if w32.IsIconic(session) && !restoreSessionBehind(session) {
		return rep, ErrSessionMinimized
	}
	typer := newLineTyper(session, input, WindowCapturer{HWND: session, RestoreMinimized: true}, p, InputFocusMessages)
	typer.setMode(true)
	w := typer.w
	// Look for the code ourselves: no transport runs here to capture the session
	// (waitCode only waits for one that does).
	if err := w.codeVisible(ctx, 8*time.Second); err != nil {
		return rep, err
	}
	// A hub keeps its session open for a while after a command: wait for the
	// helper to be idle again.
	for deadline := time.Now().Add(20 * time.Second); !w.helperIdle(); {
		if time.Now().After(deadline) {
			return rep, errors.New("rdpbridge: the helper is in a session, not idle: wait for remote commands to end (or stop the hub) and run this again")
		}
		select {
		case <-ctx.Done():
			return rep, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
		w.look()
	}
	if !w.helperEchoes() {
		return rep, errors.New("rdpbridge: the helper does not echo probe lines (an older build): update it with goui remote update")
	}
	if err := w.waitBlack(ctx, time.Now(), 12*time.Second, nil); err != nil {
		return rep, err
	}
	rep.Client = clientLabel(remoteClient(input))
	rep.CapsLock = w32.CapsLockOn()

	// Baseline: which techniques deliver a probe line with every gate on and
	// nothing else happening. Only those are measured. One that brings the
	// session forward by itself is not a background technique: it is reported,
	// the user's window is given back, and it is left out.
	var delivers []InputTechnique
	for _, tech := range techs {
		probe, err := newProbeLine()
		if err != nil {
			return rep, err
		}
		if w32.IsForegroundWindow(session) {
			return rep, errors.New("rdpbridge: the session was in front during the baseline; leave it behind your windows and run this again")
		}
		echo, inFront, err := typer.probe(ctx, tech, probe)
		tookFront := errors.Is(err, errTookFront) // the probe gave the user's window back
		if err != nil && !tookFront {
			return rep, err
		}
		if tookFront || inFront {
			Logf("host: probe-input baseline with %s: it brought the session to the front; not a background technique, left out", tech)
			rep.TakesForeground = append(rep.TakesForeground, tech.String())
			giveBack()
			// Let the session settle behind before the next technique.
			if err := w.waitBlack(ctx, time.Now(), 5*time.Second, nil); err != nil {
				return rep, err
			}
			continue
		}
		r, _ := classifyEcho(probe, echo)
		Logf("host: probe-input baseline with %s: %s", tech, r)
		if r == echoDelivered || r == echoCapsLock {
			delivers = append(delivers, tech)
			rep.Delivers = append(rep.Delivers, tech.String())
		}
	}
	if len(delivers) == 0 {
		if len(rep.TakesForeground) > 0 {
			return rep, fmt.Errorf("%w in the background (%s brought the session to the front)", ErrNoTechnique, strings.Join(rep.TakesForeground, ", "))
		}
		return rep, ErrNoTechnique
	}

	e := &probeEnv{
		w:       w,
		session: session,
		delay:   time.Duration(typeDelay.Load()),
		post: func(text string, tech InputTechnique, checkModifiers bool) error {
			if !validInputTarget(session, input) {
				return fmt.Errorf("refusing to post keys: window %#x is not the input window of session %#x (stale handle?)", input, session)
			}
			return postKeysChecked(input, text, time.Duration(typeDelay.Load()), postedTechniqueFor(tech, w32.IsForegroundWindow(session)), checkModifiers)
		},
	}
	if needsDecoy(rows) {
		decoy, err := NewBillboard("goui input probe - keep your hands off the keyboard", 200, 200, 520, 160)
		if err != nil {
			return rep, fmt.Errorf("the decoy window: %w", err)
		}
		e.decoy = decoy
		defer func() {
			giveBack() // before the decoy closes, so Windows does not pick a window
			decoy.Close()
		}()
		for _, tech := range delivers {
			for _, row := range rows {
				var out ProbeOutcome
				switch row {
				case ProbeModifierBleed:
					out = e.bleed(ctx, tech)
				case ProbeLocalCapture:
					out = e.capture(ctx, tech)
				default:
					continue
				}
				Logf("host: probe-input #%s with %s: %s (%s)", out.Row, out.Technique, out.Verdict, out.Detail)
				rep.Outcomes = append(rep.Outcomes, out)
				if ctx.Err() != nil {
					return rep, ctx.Err()
				}
			}
		}
	}
	for _, row := range rows {
		if row == ProbeRemoteInterleave {
			out := e.interleave(ctx, giveBack)
			Logf("host: probe-input #%s: %s (%s)", out.Row, out.Verdict, out.Detail)
			rep.Outcomes = append(rep.Outcomes, out)
		}
	}
	// End the last probe line, so the idle code stops echoing it.
	giveBack()
	_ = e.post("\n", delivers[0], true)
	return rep, nil
}

func needsDecoy(rows []ProbeRow) bool {
	for _, r := range rows {
		if r == ProbeModifierBleed || r == ProbeLocalCapture {
			return true
		}
	}
	return false
}

// probeEnv is what the rows work with.
type probeEnv struct {
	w       *codeWatcher
	session uintptr
	decoy   *Billboard
	delay   time.Duration
	// post posts text to the session's input window with tech (made plain
	// while the session is in front); checkModifiers false posts even while a
	// modifier is held.
	post func(text string, tech InputTechnique, checkModifiers bool) error
}

// ready waits for the hands off the keyboard and mouse, puts front in front
// without a key, and waits for the helper's code to be black. It returns why
// the row cannot run, or "".
func (e *probeEnv) ready(ctx context.Context, front uintptr, name string) string {
	if err := waitLocalQuiet(ctx, w32.IdleTime, probeQuiet, probeQuietWait, 50*time.Millisecond); err != nil {
		return "the keyboard or mouse was in use"
	}
	if !w32.IsForegroundWindow(front) && !w32.ActivateWithoutKeys(front) {
		return "Windows did not let " + name + " come forward without a key press"
	}
	time.Sleep(200 * time.Millisecond)
	if !w32.IsForegroundWindow(front) {
		return name + " did not stay in front"
	}
	if err := e.w.waitBlack(ctx, time.Now(), 3*time.Second, nil); err != nil {
		return "the helper's code is not black: " + err.Error()
	}
	return ""
}

// settledEcho waits for the whole probe line, then a little longer for real
// keys that come after it, and returns the last echo.
func (e *probeEnv) settledEcho(ctx context.Context, probe string) string {
	echo, _ := e.w.waitEcho(ctx, probe, probeEchoWait)
	for end := time.Now().Add(probeSettle); time.Now().Before(end) && ctx.Err() == nil; {
		time.Sleep(40 * time.Millisecond)
		e.w.look()
	}
	e.w.mu.Lock()
	last := e.w.echo
	e.w.mu.Unlock()
	if last != "" {
		echo = last
	}
	return echo
}

// errTargetLeft stops real keys when their window is no longer in front: they
// would go to whatever window is, which may be the user's.
var errTargetLeft = errors.New("the window lost the foreground; no more real keys were sent")

// typeReal types text with real key presses (SendInput) into target, which
// must be in front, after wait, one key every gap. It checks before every key
// that target is still in front. Only letters and digits.
func typeReal(target uintptr, text string, wait, gap time.Duration) error {
	time.Sleep(wait)
	for _, r := range text {
		vk := keyFor(r)
		if vk == 0 || r == ' ' || r == '\n' {
			return fmt.Errorf("typeReal: %q is not a letter or digit", r)
		}
		if !w32.IsForegroundWindow(target) {
			return errTargetLeft
		}
		if err := w32.SendKey(vk, false); err != nil {
			return err
		}
		time.Sleep(gap)
	}
	return nil
}

// bleed is row #10: real Shift held while a probe line is posted, with the
// decoy in front.
func (e *probeEnv) bleed(ctx context.Context, tech InputTechnique) ProbeOutcome {
	out := ProbeOutcome{Row: ProbeModifierBleed, Technique: tech.String()}
	if why := e.ready(ctx, e.decoy.HWND(), "the decoy"); why != "" {
		out.Verdict, out.Detail = ProbeSkipped, why
		return out
	}
	probe, err := newProbeLine()
	if err != nil {
		out.Verdict, out.Detail = ProbeSkipped, err.Error()
		return out
	}
	out.Probe = probe
	caps := w32.CapsLockOn()
	postErr := func() error {
		if !w32.IsForegroundWindow(e.decoy.HWND()) {
			return errTargetLeft
		}
		if err := w32.KeyEvent(w32.VK_SHIFT, false, false); err != nil {
			return err
		}
		probeShift.Store(true)
		// Released whatever happens; the decoy, not the user's app, is in front.
		defer ReleaseProbeKeys()
		time.Sleep(30 * time.Millisecond)
		return e.post("\n"+probe, tech, false)
	}()
	front := w32.IsForegroundWindow(e.decoy.HWND())
	out.Echo = e.settledEcho(ctx, probe)
	switch {
	case postErr != nil:
		out.Verdict, out.Detail = ProbeInconclusive, "posting failed: "+postErr.Error()
	case !front:
		out.Verdict, out.Detail = ProbeInconclusive, "the decoy lost the foreground during the row"
	default:
		out.Verdict, out.Detail = judgeBleed(probe, out.Echo, caps)
	}
	return out
}

// capture is row #12: real keys typed into the decoy (in front) while a
// probe line is posted.
func (e *probeEnv) capture(ctx context.Context, tech InputTechnique) ProbeOutcome {
	out := ProbeOutcome{Row: ProbeLocalCapture, Technique: tech.String(), Sent: probeDecoyKeys}
	if why := e.ready(ctx, e.decoy.HWND(), "the decoy"); why != "" {
		out.Verdict, out.Detail = ProbeSkipped, why
		return out
	}
	probe, err := newProbeLine()
	if err != nil {
		out.Verdict, out.Detail = ProbeSkipped, err.Error()
		return out
	}
	out.Probe = probe
	// Start the decoy's line empty: an Enter to goui's own window.
	_ = postKeys(e.decoy.HWND(), "\n", 0, InputPost)
	time.Sleep(80 * time.Millisecond)
	var typeErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		typeErr = typeReal(e.decoy.HWND(), probeDecoyKeys, 40*time.Millisecond, 35*time.Millisecond)
	}()
	postErr := e.post("\n"+probe, tech, true)
	wg.Wait()
	time.Sleep(250 * time.Millisecond) // the decoy reads its keys
	front := w32.IsForegroundWindow(e.decoy.HWND())
	out.Decoy = e.decoy.Partial()
	out.Echo = e.settledEcho(ctx, probe)
	switch {
	case typeErr != nil:
		out.Verdict, out.Detail = ProbeInconclusive, "typing into the decoy failed: "+typeErr.Error()
	case postErr != nil:
		out.Verdict, out.Detail = ProbeInconclusive, "posting failed: "+postErr.Error()
	case !front:
		out.Verdict, out.Detail = ProbeInconclusive, "the decoy lost the foreground during the row"
	default:
		out.Verdict, out.Detail = judgeCapture(probe, out.Echo, probeDecoyKeys, out.Decoy)
	}
	return out
}

// interleave is row #11: the session in front, real keys typed into it (the
// helper's billboard has the remote focus) while a probe line is posted.
// giveBack returns the foreground to the user's window afterwards.
func (e *probeEnv) interleave(ctx context.Context, giveBack func()) ProbeOutcome {
	out := ProbeOutcome{Row: ProbeRemoteInterleave, Technique: InputPost.String() + " (session in front)", Sent: probeSessionKeys}
	defer giveBack()
	if why := e.ready(ctx, e.session, "the session"); why != "" {
		out.Verdict, out.Detail = ProbeSkipped, why
		return out
	}
	probe, err := newProbeLine()
	if err != nil {
		out.Verdict, out.Detail = ProbeSkipped, err.Error()
		return out
	}
	out.Probe = probe
	var typeErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		// After the probe's first keys, so the line starts with them and is
		// echoed.
		typeErr = typeReal(e.session, probeSessionKeys, 80*time.Millisecond, 30*time.Millisecond)
	}()
	postErr := e.post("\n"+probe, InputPost, true)
	wg.Wait()
	front := w32.IsForegroundWindow(e.session)
	out.Echo = e.settledEcho(ctx, probe)
	switch {
	case typeErr != nil:
		out.Verdict, out.Detail = ProbeInconclusive, "typing into the session failed: "+typeErr.Error()
	case postErr != nil:
		out.Verdict, out.Detail = ProbeInconclusive, "posting failed: "+postErr.Error()
	case !front:
		out.Verdict, out.Detail = ProbeInconclusive, "the session lost the foreground during the row"
	default:
		out.Verdict, out.Detail = judgeInterleave(probe, out.Echo, probeSessionKeys)
	}
	return out
}
