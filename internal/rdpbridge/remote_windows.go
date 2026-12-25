//go:build windows

package rdpbridge

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"goui/internal/visualcode"
	"goui/internal/w32"
)

// Windows wiring for the remote link. The helper runs inside the remote desktop
// session and shows a billboard; the host runs on the local PC, screenshots the
// session window and types into its input window. Both sides speak the same
// encrypted, acknowledged link over that screen channel.
//
// Keys: AES-256-GCM. The link key is a 32-byte pre-shared key generated once
// with `goui remote keygen` and given to both ends. Each connection derives its
// own key from it (see SessionKey), and the host starts every connection with a
// knock, so the helper never reuses a key and nonce pair across connections.

// opticalTagSize is the GCM tag length: 12 bytes, the smallest GCM allows,
// trimmed to save bandwidth on the optical carrier.
const opticalTagSize = 12

// ErrBadKey is returned for a link key that is not 32 bytes of hex.
var ErrBadKey = errors.New("rdpbridge: link key must be 64 hex characters (32 bytes)")

// ParseLinkKey decodes a 64-character hex link key.
func ParseLinkKey(hexKey string) ([]byte, error) {
	key, err := hex.DecodeString(hexKey)
	if err != nil || len(key) != 32 {
		return nil, ErrBadKey
	}
	return key, nil
}

// FindInputWindow returns the input-capture child (IHWindowClass) of a remote
// desktop session window, or 0 when it is not present.
func FindInputWindow(session uintptr) uintptr {
	var found uintptr
	w32.EnumChildren(session, func(h uintptr) bool {
		if w32.ClassName(h) == "IHWindowClass" {
			found = h
			return false
		}
		return true
	})
	return found
}

// ConnectHost starts a connection to the helper and returns a session ready for
// calls. It types a knock with a new connection ID into the billboard, so an
// idle helper, or one still in an older session, starts over with this
// connection's key, then waits for the helper's hello. sessionHWND is
// screenshotted for the helper's frames; inputHWND receives the host's typed
// lines. ctx bounds the whole attempt.
//
// o.Input decides how the lines are typed, once, here (plan 13.2). Background
// runs the connect steps of connectStepAction before and after its knock and
// fails at the first that does not pass. Auto does the same, but where a step
// fails it connects again in the foreground, with a new connection ID: no
// command exists yet, so the fallback costs time, never a second execution.
func ConnectHost(ctx context.Context, sessionHWND, inputHWND uintptr, key []byte, p visualcode.Params, o HostOptions) (*HostSession, error) {
	return retryWhileInUse(ctx, o.SkipIfInUse, sleepFor, func() (*HostSession, error) {
		return connectHost(ctx, sessionHWND, inputHWND, key, p, o)
	})
}

// connectHost is one round of ConnectHost: background, and for auto the
// foreground after it.
func connectHost(ctx context.Context, sessionHWND, inputHWND uintptr, key []byte, p visualcode.Params, o HostOptions) (*HostSession, error) {
	if sessionHWND == 0 || inputHWND == 0 {
		return nil, errors.New("rdpbridge: session and input window handles are required")
	}
	ct0 := time.Now()
	defer func() { Stats.Since("connect", ct0) }()
	// A background or auto connect restores a minimized session behind the
	// user's windows (R3); the foreground brings it forward anyway.
	restore := o.Input != InputForeground
	typer := newLineTyper(sessionHWND, inputHWND, WindowCapturer{HWND: sessionHWND, RestoreMinimized: restore}, p, o.Technique)
	if o.Input == InputForeground {
		sess, _, err := connectOnce(ctx, typer, sessionHWND, inputHWND, key, p, false, 0, o.SkipIfInUse)
		if err != nil {
			return nil, err
		}
		sess.setInput(InputForeground, "", typer.bg.technique())
		return sess, nil
	}
	sess, step, err := connectOnce(ctx, typer, sessionHWND, inputHWND, key, p, true, o.HelloWait, o.SkipIfInUse)
	if err == nil {
		sess.setInput(InputBackground, "", typer.bg.technique())
		return sess, nil
	}
	// A busy helper (yellow) is not fixed by the foreground either: it would
	// only take the user's window to wait on the same task.
	if connectStepAction(o.Input, step, false) != stepFallBack || errors.Is(err, ErrBillboardBusy) || errors.Is(err, ErrSessionInUse) || ctx.Err() != nil {
		return nil, err
	}
	Stats.Inc("type.mode.fallback", 1)
	Stats.Inc("type.mode.fallback."+step.String(), 1)
	Logf("host: background input failed at the %s step (%v); connecting in the foreground", step, err)
	sess, _, err = connectOnce(ctx, typer, sessionHWND, inputHWND, key, p, false, 0, o.SkipIfInUse)
	if err != nil {
		return nil, err
	}
	sess.setInput(InputForeground, step.String(), typer.bg.technique())
	return sess, nil
}

// ErrSessionMinimized is returned when background input finds the session
// minimized and cannot restore it: nothing is drawn, so its code cannot be
// read.
var ErrSessionMinimized = errors.New("rdpbridge: the session is minimized and could not be restored; background input needs it visible")

// connectOnce makes one connection attempt with a new connection ID, typing
// with posted (background) or real (foreground) input. A background attempt
// reports the connect step that failed; a foreground failure, or one outside
// the steps, reports step 0.
func connectOnce(ctx context.Context, typer *lineTyper, session, input uintptr, key []byte, p visualcode.Params, posted bool, helloWait time.Duration, skipInUse bool) (*HostSession, connectStep, error) {
	typer.setMode(posted)
	// A locked local workstation (R5) shows nothing and takes no input: wait
	// until it is unlocked, as for the Scroll Lock pause, instead of failing
	// at the code step. The command's own timeout still applies.
	if err := waitWhilePaused(ctx); err != nil {
		return nil, 0, err
	}
	bt := time.Now()
	if posted {
		// Step 1, preflight. The handles first: a stale one may name another
		// app's window now. Then a minimized session, which draws nothing (R3):
		// restore it behind the user's windows, without activating it, and
		// leave it so.
		if !validInputTarget(session, input) {
			return nil, stepPreflight, fmt.Errorf("rdpbridge: window %#x is not the input window of session %#x", input, session)
		}
		if w32.IsIconic(session) && !restoreSessionBehind(session) {
			return nil, stepPreflight, ErrSessionMinimized
		}
	} else {
		// Bring the session forward before listening: the remote client only
		// forwards real keystrokes while its window is active, and the knock is
		// typed into the billboard. The user's window is restored when the
		// session closes. Background input leaves the session where it is: the
		// capture works while it is behind.
		if err := typer.fg.Bring(); err != nil {
			typer.Restore()
			return nil, 0, fmt.Errorf("bring session to foreground: %w", err)
		}
	}
	Stats.Since("connect.bring", bt)
	connID, err := NewConnID()
	if err != nil {
		return nil, 0, err
	}
	sealer, err := NewAESGCM(SessionKey(key, connID), 0, 1, opticalTagSize)
	if err != nil {
		return nil, 0, err
	}
	transport := NewHostTransport(typer, WindowCapturer{HWND: session, RestoreMinimized: posted}, OpticalOptions{Params: p, OnFound: typer.SetCode, OnTint: typer.SetTint})
	link := NewLink(transport, LinkOptions{Sealer: sealer})
	pipe := NewMessagePipe(link, OpticalMaxChunk(p, sealer))
	fail := func(step connectStep, err error) (*HostSession, connectStep, error) {
		link.Close()
		typer.Restore()
		return nil, step, err
	}
	Logf("host: link key fingerprint %s, connection %x, %s input", keyFingerprint(key), connID[:4], inputModeName(posted))
	Logf("host: session %#x, input %#x: knocking, then waiting for the helper's hello", session, input)
	// A docking helper's billboard may be hidden: wake it first, while nothing
	// has been typed.
	woke, err := typer.wake(ctx, posted, skipInUse)
	if err != nil {
		Logf("host: %v", err)
		step := stepFocus // auto may still wake it with a real click
		if !posted {
			step = 0
		}
		return fail(step, err)
	}
	codeWait, focusWait := 8*time.Second, 12*time.Second
	if woke {
		codeWait, focusWait = wakeCodeWait, wakeCodeWait
		if helloWait <= 0 {
			helloWait = wakeHelloWait
		}
	}
	// Step 2. Never type before the billboard code has been seen. If the remote
	// is on its lock screen or sign-in page, the keystrokes would go into the
	// password box and count as failed sign-ins.
	wt := time.Now()
	found := typer.w.waitCode(ctx, codeWait)
	Stats.Since("connect.code", wt)
	if !found {
		Logf("host: %v", ErrBillboardNotVisible)
		return fail(stepCode, ErrBillboardNotVisible)
	}
	helperIdle := false
	if posted {
		// Step 3: the code black, so the knock is not posted into a red code
		// (13.3). A yellow one is waited out up to busyWait.
		ft := time.Now()
		err := typer.w.waitBlack(ctx, time.Now(), focusWait, nil)
		Stats.Since("connect.focus", ft)
		if err != nil {
			Logf("host: %v", err)
			return fail(stepFocus, err)
		}
		helperIdle = typer.w.helperIdle()
		// Step 4: a helper that echoes gets probe lines, which pick the
		// technique and check the layout (13.4, 13.5). With one that does not,
		// the knock is posted with the technique asked for, or the remembered
		// one, and step 5 decides.
		client := remoteClient(input)
		remembered, have := rememberedTechniques.recall(client)
		typer.bg.setTechnique(startTechnique(typer.requested, remembered, have))
		if helperIdle && typer.w.helperEchoes() {
			et := time.Now()
			res, err := runLadder(ctx, ladderRungs(typer.requested, remembered, have), newProbeLine, typer.probe)
			Stats.Since("connect.echo", et)
			if err != nil {
				Logf("host: %v", err)
				return fail(stepEcho, err)
			}
			typer.bg.setTechnique(res.Technique)
			if res.Measured && typer.requested == InputTechniqueAuto {
				rememberedTechniques.remember(client, res.Technique)
			}
			Logf("host: %s posts with %s (%s)", clientLabel(client), res.Technique, res.Result)
		}
	}
	// Step 5: the knock, and the hello in time.
	kt := time.Now()
	kerr := typer.TypeLine(ctx, EncodeKnock(connID))
	Stats.Since("connect.knock", kt)
	if kerr != nil {
		step := stepHello
		if errors.Is(kerr, ErrBillboardNotVisible) {
			step = stepCode
		}
		return fail(step, fmt.Errorf("knock: %w", kerr))
	}
	hctx := ctx
	var wait time.Duration
	if posted {
		// A knock that goes nowhere must not wait for the whole command.
		wait = helloWait
		if wait <= 0 {
			wait = helloWaitFor(helperIdle)
		}
		var cancel context.CancelFunc
		hctx, cancel = context.WithTimeout(ctx, wait)
		defer cancel()
	}
	ht := time.Now()
	sess, err := HostConnect(hctx, pipe, nil)
	Stats.Since("connect.hello", ht)
	if err != nil {
		Logf("host: no helper answer: %v", err)
		if posted && ctx.Err() == nil && hctx.Err() != nil {
			err = fmt.Errorf("no hello within %v (background input): %w", wait, err)
		}
		return fail(stepHello, fmt.Errorf("connect to helper: %w", err))
	}
	Logf("host: helper connected (session %s)", sess.SID())
	// Step 6. Posted keys cannot send Shift, so the helper must decode
	// lower-case lines. (Only Caps Lock gets an upper-case knock this far.)
	if posted && !sess.HelperSupportsLowerLines() {
		sess.Close()
		return fail(stepCaps, errors.New("the helper does not accept posted (lower-case) lines: deploy the current helper first"))
	}
	if sess.HelperSupportsLowerLines() {
		// The goodbye is typed while no command runs: through the hub, -reuse
		// after the user got their window back. Post it while the session is
		// behind instead of bringing the session forward for it.
		sess.OnBeforeBye(func() { typer.closing.Store(true) })
	}
	// Closing the session must also stop its link: left running it keeps reading
	// the screen and typing acknowledgements, which interleave with the next
	// session's lines in the billboard and corrupt them.
	sess.OnClose(func() { link.Close() })
	sess.OnClose(typer.Restore)
	sess.SetRelease(typer.Restore)
	sess.prepare = typer.prepare
	sess.wake = func(ctx context.Context, keys []uint16, tech InputTechnique) (InputTechnique, error) {
		return typer.sendWake(ctx, keys, tech, typer.seeBoard)
	}
	return sess, 0, nil
}

// HelperDwell is how long the helper keeps each code on screen before drawing the
// next one of a burst. The host must capture and decode it within this time.
var HelperDwell = 150 * time.Millisecond

// ServeHelper runs the helper side. It waits for a host knock, announces itself
// with a hello under that connection's key, and serves only the operations
// registered on exec. When a new knock arrives, even mid-session, it drops the
// old session and starts over. It returns when ctx is cancelled.
func ServeHelper(ctx context.Context, bb *Billboard, key []byte, info Hello, exec *Executor, p visualcode.Params, idle time.Duration) error {
	if side := CodeSide(p); side > bb.w || side > bb.h {
		return fmt.Errorf("rdpbridge: %dpx code does not fit the %dx%d billboard", side, bb.w, bb.h)
	}
	base := NewWindowsHelperTransport(bb, OpticalOptions{Params: p, Dwell: HelperDwell})
	act := &activityTransport{Transport: base, exec: exec}
	var link0 Transport = act
	if bb.dock != nil {
		// Whatever is drawn for the host brings a docked board back first.
		link0 = &gatedTransport{Transport: act, gate: bb.dock}
		exec.beforeReply = bb.dock.holdReply
	}
	Logf("helper: link key fingerprint %s", keyFingerprint(key))
	Logf("helper: billboard %dx%d, %dpx code, waiting for a host knock", bb.w, bb.h, CodeSide(p))
	var pending *KnockError
	for {
		knock := pending
		pending = nil
		if knock == nil {
			// Show a code while waiting, so the host can find the billboard and click
			// it before it knocks. A blank billboard gives the host nothing to click.
			// The idle code echoes probe lines (13.4) until the knock arrives.
			stopEcho, err := echoIdle(ctx, bb, p)
			if err != nil {
				return err
			}
			knock, err = waitKnock(ctx, base)
			stopEcho()
			if err != nil {
				return err
			}
		}
		Stats.Reset() // the dashboard shows the current or last session
		Logf("helper: host knock (connection %x), announcing", knock.ConnID[:4])
		sealer, err := NewAESGCM(SessionKey(key, knock.ConnID), 1, 0, opticalTagSize)
		if err != nil {
			return err
		}
		sess, stop := context.WithCancel(ctx)
		act.touch()
		bb.dock.sessionStarted() // a docking helper stays shown while it lasts
		go watchIdle(sess, act, exec, idle, stop)
		link := NewLink(link0, LinkOptions{Sealer: sealer})
		pipe := NewMessagePipe(link, OpticalMaxChunk(p, sealer))
		ack, err := helperHandshake(sess, pipe, info)
		sid := ack.Token
		if err == nil {
			bb.dock.hostCanWake(ack.Nonce&helloAckCanWake != 0)
			Logf("helper: host connected (session %s), serving commands", sid)
			err = HelperServe(sess, pipe, exec)
			if errors.Is(err, ErrSessionBye) {
				// Give the link time to draw its acknowledgement of the goodbye, so the
				// host knows the helper has it and does not send it again.
				time.Sleep(400 * time.Millisecond)
			}
		}
		link.Close()
		stop()
		bb.dock.sessionEnded()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if k, ok := asKnock(err); ok {
			// A new knock ended this session: start over with it at once.
			Logf("helper: new host knock (connection %x), leaving the previous session", k.ConnID[:4])
			pending = k
			continue
		}
		if k := act.takePending(); k != nil {
			// A knock was held while the session was busy or recently active.
			Logf("helper: taking the held host knock (connection %x)", k.ConnID[:4])
			pending = k
			continue
		}
		Logf("helper: session ended: %v; waiting for a host knock", err)
	}
}

// waitKnock reads the billboard until a knock arrives. Frames from earlier
// sessions are ignored: they cannot be read under a new key anyway.
func waitKnock(ctx context.Context, transport Transport) (*KnockError, error) {
	for {
		_, err := transport.ReadFrame(ctx)
		if err == nil {
			continue
		}
		if k, ok := asKnock(err); ok {
			return k, nil
		}
		return nil, err
	}
}

// activityTransport records when frames move, so an idle session can be ended.
type activityTransport struct {
	Transport
	exec *Executor
	last atomic.Int64 // unix nanoseconds of the last frame in either direction

	mu      sync.Mutex
	pending *KnockError // a knock held while the session was busy or recently active
}

// knockIdleAfter is how long a session must be quiet before it gives way to a
// new knock. A knock that arrives sooner is held and taken at that point.
const knockIdleAfter = 10 * time.Second

// touch marks the start of a session. Link traffic (acks, retransmits) does not
// count as activity: the idle time runs from the end of the last job.
func (a *activityTransport) touch() { a.last.Store(time.Now().UnixNano()) }

// idleSince is when the session last had work: its start, or the end of the
// last job if that came later.
func (a *activityTransport) idleSince() time.Time {
	t := time.Unix(0, a.last.Load())
	if a.exec != nil {
		if d := a.exec.LastFinished(); d.After(t) {
			t = d
		}
	}
	return t
}

func (a *activityTransport) ReadFrame(ctx context.Context) ([]byte, error) {
	for {
		f, err := a.Transport.ReadFrame(ctx)
		if err == nil {
			return f, nil
		}
		k, ok := asKnock(err)
		if !ok {
			return nil, err
		}
		if a.readyForKnock() {
			return nil, k
		}
		a.mu.Lock()
		a.pending = k
		a.mu.Unlock()
		Logf("helper: host knock (connection %x) held until the session is quiet for %v", k.ConnID[:4], knockIdleAfter)
	}
}

// readyForKnock reports whether a new knock may end the current session: no
// command is running and nothing has moved for knockIdleAfter.
func (a *activityTransport) readyForKnock() bool {
	if a.exec != nil && a.exec.Busy() {
		return false
	}
	return time.Since(a.idleSince()) >= knockIdleAfter
}

// takePending returns and clears a held knock.
func (a *activityTransport) takePending() *KnockError {
	a.mu.Lock()
	defer a.mu.Unlock()
	k := a.pending
	a.pending = nil
	return k
}

// watchIdle ends the session when no frame has moved for idle. A zero idle
// disables the timeout. It returns when the session ends for any reason.
func watchIdle(sess context.Context, act *activityTransport, exec *Executor, idle time.Duration, stop context.CancelFunc) {
	if idle <= 0 {
		return
	}
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-sess.Done():
			return
		case <-t.C:
			if exec.Busy() {
				continue // a command is running: the timeout counts from when it finishes
			}
			if act.pendingKnock() && act.readyForKnock() {
				Logf("helper: session quiet for %v, taking the held host knock", knockIdleAfter)
				stop()
				return
			}
			quiet := time.Since(act.idleSince())
			if quiet > idle {
				Logf("helper: no traffic for %v, leaving the session", idle.Round(time.Second))
				stop()
				return
			}
		}
	}
}

// echoRedraw is the shortest time between two redraws of the idle code's echo.
const echoRedraw = 50 * time.Millisecond

// echoIdle draws the idle code, then redraws it whenever the probe line typed
// into the billboard changes, at most every echoRedraw, until stop is called.
// stop returns once nothing more will be drawn, so the session's frames that
// follow are never overwritten.
func echoIdle(ctx context.Context, bb *Billboard, p visualcode.Params) (stop func(), err error) {
	max := p.CapacityBytes() - len(idlePayload) - 1
	draw := func(echo string) error {
		echo = cutBytes(echo, max) // a code smaller than the default; echoMax fits the default
		img, err := p.Encode(visualcode.Header{Ver: 1, Seq: 0, Total: 1}, idleCodePayload(echo))
		if err != nil {
			return err
		}
		return bb.Render(img)
	}
	shown := idleEcho(bb.Partial())
	if err := draw(shown); err != nil {
		return nil, err
	}
	ectx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ectx.Done():
				return
			case <-bb.PartialChanged():
			}
			// Let a burst of keys settle into one redraw.
			select {
			case <-ectx.Done():
				return
			case <-time.After(echoRedraw):
			}
			if e := idleEcho(bb.Partial()); e != shown {
				if err := draw(e); err != nil {
					Logf("helper: idle echo: %v", err)
					continue
				}
				shown = e
			}
		}
	}()
	return func() { cancel(); <-done }, nil
}

// pendingKnock reports whether a knock is being held.
func (a *activityTransport) pendingKnock() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pending != nil
}
