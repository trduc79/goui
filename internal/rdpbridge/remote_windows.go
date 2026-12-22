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
func ConnectHost(ctx context.Context, sessionHWND, inputHWND uintptr, key []byte, p visualcode.Params) (*HostSession, error) {
	if sessionHWND == 0 || inputHWND == 0 {
		return nil, errors.New("rdpbridge: session and input window handles are required")
	}
	ct0 := time.Now()
	defer func() { Stats.Since("connect", ct0) }()
	connID, err := NewConnID()
	if err != nil {
		return nil, err
	}
	sealer, err := NewAESGCM(SessionKey(key, connID), 0, 1, opticalTagSize)
	if err != nil {
		return nil, err
	}
	// The session is brought to the front before each typed line, because the
	// remote client only forwards keystrokes while its window is active. The
	// user's window is restored when the session closes.
	typer := newLineTyper(sessionHWND, inputHWND, WindowCapturer{HWND: sessionHWND}, p)
	// Bring the session forward before listening: the helper's billboard must be
	// on screen to be read, and the knock is typed into it. Background mode
	// skips the activation: the capture also works while the session is behind.
	bt := time.Now()
	if PostedInput() && w32.IsIconic(sessionHWND) {
		return nil, errors.New("rdpbridge: the session is minimized; background input needs it visible (restore it without activating first)")
	}
	if !PostedInput() {
		if err := typer.fg.Bring(); err != nil {
			typer.Restore()
			return nil, fmt.Errorf("bring session to foreground: %w", err)
		}
	}
	Stats.Since("connect.bring", bt)
	transport := NewHostTransport(typer, WindowCapturer{HWND: sessionHWND}, OpticalOptions{Params: p, OnFound: typer.SetCode, OnTint: typer.SetTint})
	link := NewLink(transport, LinkOptions{Sealer: sealer})
	pipe := NewMessagePipe(link, OpticalMaxChunk(p, sealer))
	Logf("host: link key fingerprint %s, connection %x", keyFingerprint(key), connID[:4])
	Logf("host: session %#x, input %#x: knocking, then waiting for the helper's hello", sessionHWND, inputHWND)
	// Never type before the billboard code has been seen. If the remote is on
	// its lock screen or sign-in page, the keystrokes would go into the password
	// box and count as failed sign-ins.
	wt := time.Now()
	found := typer.w.waitCode(ctx, 8*time.Second)
	Stats.Since("connect.code", wt)
	if !found {
		link.Close()
		typer.Restore()
		Logf("host: %v", ErrBillboardNotVisible)
		return nil, ErrBillboardNotVisible
	}
	kt := time.Now()
	kerr := typer.TypeLine(ctx, EncodeKnock(connID))
	Stats.Since("connect.knock", kt)
	if err := kerr; err != nil {
		link.Close()
		typer.Restore()
		return nil, fmt.Errorf("knock: %w", err)
	}
	ht := time.Now()
	sess, err := HostConnect(ctx, pipe, nil)
	Stats.Since("connect.hello", ht)
	if err != nil {
		link.Close()
		typer.Restore()
		Logf("host: no helper answer: %v", err)
		return nil, fmt.Errorf("connect to helper: %w", err)
	}
	Logf("host: helper connected (session %s)", sess.SID())
	if PostedInput() && !sess.HelperSupportsLowerLines() {
		sess.Close()
		return nil, fmt.Errorf("the helper does not accept posted (lower-case) lines: deploy the current helper first")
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
	return sess, nil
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
	Logf("helper: link key fingerprint %s", keyFingerprint(key))
	Logf("helper: billboard %dx%d, %dpx code, waiting for a host knock", bb.w, bb.h, CodeSide(p))
	var pending *KnockError
	for {
		knock := pending
		pending = nil
		if knock == nil {
			// Show a code while waiting, so the host can find the billboard and click
			// it before it knocks. A blank billboard gives the host nothing to click.
			if err := showIdle(bb, p); err != nil {
				return err
			}
			var err error
			knock, err = waitKnock(ctx, base)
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
		go watchIdle(sess, act, exec, idle, stop)
		link := NewLink(act, LinkOptions{Sealer: sealer})
		pipe := NewMessagePipe(link, OpticalMaxChunk(p, sealer))
		sid, err := HelperHandshake(sess, pipe, info)
		if err == nil {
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

// idlePayload is what the helper shows while it waits for a host knock. The
// host cannot read it as a link frame, so it is dropped there, but the host
// can see the code and find where to click.
var idlePayload = []byte("idle")

// showIdle draws the idle code on the billboard.
func showIdle(bb *Billboard, p visualcode.Params) error {
	img, err := p.Encode(visualcode.Header{Ver: 1, Seq: 0, Total: 1}, idlePayload)
	if err != nil {
		return err
	}
	return bb.Render(img)
}

// pendingKnock reports whether a knock is being held.
func (a *activityTransport) pendingKnock() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pending != nil
}
