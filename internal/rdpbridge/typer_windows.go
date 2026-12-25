//go:build windows

package rdpbridge

import (
	"context"
	"errors"
	"image"
	"sync"
	"sync/atomic"
	"time"

	"goui/internal/visualcode"
	"goui/internal/w32"
)

// lineDelivery is how the keys of a typed line reach the session: real input
// with the session in front (foregroundDelivery), or key and mouse messages
// posted to its input window (postedDelivery). The line algorithm in lineTyper
// is the same for both; only these steps differ.
type lineDelivery interface {
	// posted reports background (posted) input. It selects the posted variants
	// of the pure policies in strict.go.
	posted() bool
	// bring prepares the session before a line: the foreground brings it to the
	// front; background input leaves it where it is.
	bring() error
	// focus gives the billboard keyboard focus before a line. start is when the
	// line's focus step began: only sightings taken after it count.
	focus(ctx context.Context, start time.Time) error
	// refocus waits for focus again after it was lost part-way through a line.
	// It is only called when retryWaitsForFocus(posted()) allows it.
	refocus(ctx context.Context) error
	// beforePiece runs the delivery's own gates before every piece (background:
	// no held modifier, and local input idle while the session is in front).
	beforePiece(ctx context.Context) error
	// send types one piece of a line.
	send(piece string, delay time.Duration) error
	// sessionForeground reports whether the session owns the foreground; the
	// strict guard reads it before Enter.
	sessionForeground() bool
}

// lineTyper types host->remote lines into the helper's billboard. It checks the
// billboard's code before every piece of a line (codeWatcher) and sends the keys
// with the delivery the input mode selects. The session must be the foreground
// window for the remote client to forward real keystrokes; background input posts
// them instead (see posted_windows.go).
//
// The host brings the session forward (foreground input) before it starts
// listening for the helper, so the helper's billboard is on screen, and before
// each typed line. Restore gives the user's window back when the connection ends
// or fails.
type lineTyper struct {
	w  *codeWatcher
	fg *foregroundDelivery
	bg *postedDelivery

	// requested is the technique asked for background input; each connect
	// attempt sets the one bg posts with from it (sessionTechnique).
	requested InputTechnique
	// posted selects background (posted) input. ConnectHost sets it once, at
	// connect; it changes only when auto falls back to the foreground there,
	// before any command exists.
	posted atomic.Bool
	// closing is set just before the goodbye, for a helper that decodes
	// lower-case lines: from then on a foreground session posts its lines while
	// it is behind (postLine), so closing it never brings it forward.
	closing atomic.Bool
	// mu keeps wake keys (sendWake) out of the middle of a typed line.
	mu sync.Mutex
	// submitted is set while this typer knows the billboard holds nothing of a
	// line: the last thing it typed there was the Enter that ends one. Until the
	// first such Enter, anything may be left there.
	submitted bool
}

// newLineTyper returns a typer for the session window and its input window
// (IHWindowClass); capture and p let it look at the session itself. tech is
// the technique asked for background input.
func newLineTyper(session, input uintptr, capture ScreenReader, p visualcode.Params, tech InputTechnique) *lineTyper {
	w := &codeWatcher{capture: capture, params: p}
	bg := &postedDelivery{session: session, input: input, w: w}
	bg.setTechnique(tech)
	return &lineTyper{
		w:         w,
		fg:        &foregroundDelivery{session: session, w: w},
		bg:        bg,
		requested: tech,
	}
}

// setMode fixes how this connection attempt types: posted (background) or
// real (foreground) input, and the technique posted keys use.
func (t *lineTyper) setMode(posted bool) {
	t.posted.Store(posted)
	t.bg.setTechnique(sessionTechnique(posted, t.requested))
}

// delivery picks how this line's keys are sent: the connection's input mode,
// except the goodbye of a foreground session that is behind (postLine).
func (t *lineTyper) delivery() lineDelivery {
	background, closing := t.posted.Load(), t.closing.Load()
	if postLine(background, closing, t.fg.sessionForeground()) {
		if !background {
			Logf("host: the session is behind; typing the goodbye with posted input, so it stays there")
		}
		return t.bg
	}
	return t.fg
}

// SetCode and SetTint are the OnFound and OnTint hooks of the host's optical
// transport.
func (t *lineTyper) SetCode(box image.Rectangle)  { t.w.SetCode(box) }
func (t *lineTyper) SetTint(tint visualcode.Tint) { t.w.SetTint(tint) }

// Restore gives focus back to the window that was active before the host took
// the session forward. It is safe to call more than once and when nothing was
// taken.
func (t *lineTyper) Restore() { t.fg.Restore() }

// typeDelay is the pause after each typed character, in nanoseconds. The remote
// desktop client can drop keys that arrive too fast, so the default is
// conservative; SetTypeDelay lets a user trade safety for speed.
var typeDelay atomic.Int64

func init() { typeDelay.Store(int64(8 * time.Millisecond)) }

// SetTypeDelay sets the pause after each character the host types into the
// session. Zero types as fast as the input queue accepts.
func SetTypeDelay(d time.Duration) {
	if d < 0 {
		d = 0
	}
	typeDelay.Store(int64(d))
}

// typeChunk is how many characters are typed between focus checks. A smaller
// chunk limits what could land in the wrong window if focus moves mid-line.
const typeChunk = 24

// TypeLine brings the session forward if needed, gives the remote billboard
// focus, waits until the code shows it has, then types line plus Enter in small
// pieces, checking focus before each piece and before Enter. If focus is lost
// part-way, the half-typed line is ended with Enter once the billboard has focus
// again (the helper discards it) and the line is retyped.
func (t *lineTyper) TypeLine(ctx context.Context, line string) error {
	// A person at work in the session, or a board that docked during a task, is
	// dealt with first. A helper that left the session is for the link to find.
	if err := t.prepare(ctx); err != nil && !errors.Is(err, ErrHelperLeft) {
		if refusedForNow(err) || errors.Is(err, ErrWakeFailed) {
			return MarkRetryable(err)
		}
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	Stats.Inc("type.lines", 1)
	d := t.delivery()
	err := t.typeLine(ctx, d, line)
	if err == nil {
		// Which input mode actually delivered the line (dashboard counter).
		Stats.Inc("type.lines."+inputModeName(d.posted()), 1)
		countTypedLine(d.posted())
	}
	if refusedForNow(err) {
		Stats.Inc("type.refused", 1)
		// Refused for now, nothing wrong with the link: the Link sends the frame
		// again instead of failing the session.
		return MarkRetryable(err)
	}
	return err
}

// probe is the ladder's probeAttempt (plan 13.5): it posts one probe line with
// tech, as typeProbe does, and returns what the helper's idle code echoed
// within probeEchoWait. The technique stays set for the lines that follow.
// When the session was behind and the line brought it forward, the user's
// window is given back at once and the answer is errTookFront.
func (t *lineTyper) probe(ctx context.Context, tech InputTechnique, line string) (echo string, inFront bool, err error) {
	t.bg.setTechnique(tech)
	inFront = t.bg.sessionForeground()
	user := w32.GetForegroundWindow() // the user's window, while the session is behind
	err = t.typeProbe(ctx, line)
	if !inFront && t.bg.sessionForeground() {
		giveForegroundBack(user)
		return "", false, errTookFront
	}
	if err != nil {
		return "", inFront, err
	}
	inFront = inFront || t.bg.sessionForeground()
	echo, _ = t.w.waitEcho(ctx, line, probeEchoWait)
	return echo, inFront, nil
}

// typeProbe posts a probe line the way a background line is typed, with its
// gates and a fresh black sighting before every piece and its leading Enter,
// but without the Enter that would submit it: the helper's idle code echoes
// the line typed so far, and the knock's leading Enter ends it later.
func (t *lineTyper) typeProbe(ctx context.Context, line string) error {
	Stats.Inc("type.probes", 1)
	d := t.bg
	if err := t.w.codeVisible(ctx, 10*time.Second); err != nil {
		return err
	}
	if err := d.focus(ctx, time.Now()); err != nil {
		return err
	}
	ok, err := t.typeChunks(ctx, d, line, false)
	if err != nil {
		return err
	}
	if !ok {
		return ErrBillboardNotFocused
	}
	return nil
}

func (t *lineTyper) typeLine(ctx context.Context, d lineDelivery, line string) error {
	for attempt := 0; attempt < 4; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := waitWhilePaused(ctx); err != nil {
			return err
		}
		pre := time.Now()
		if err := d.bring(); err != nil {
			return err
		}
		if err := t.w.codeVisible(ctx, 10*time.Second); err != nil {
			Logf("host: %v", err)
			return err
		}
		// Give the billboard focus before every line, even when it already looks
		// focused (see foregroundDelivery.focus for why the foreground clicks).
		if err := d.focus(ctx, time.Now()); err != nil {
			return err
		}
		Stats.Since("type.prelude", pre)
		ok, err := t.typeChunks(ctx, d, line, true)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		Stats.Inc("type.retypes", 1)
		Logf("host: the billboard lost focus while typing; ending the partial line and typing it again")
		if !retryWaitsForFocus(d.posted()) {
			// Never fall back to the real click (and the real mouse) in
			// background mode: let the link retry the frame instead.
			return ErrBillboardNotFocused
		}
		if err := d.refocus(ctx); err != nil {
			return err
		}
		if _, err := t.typeChunks(ctx, d, "", true); err != nil { // Enter only: ends the partial line
			return err
		}
	}
	return ErrBillboardNotFocused
}

// typeChunks types s in small pieces while the watcher keeps capturing the
// session in parallel, so checking focus costs no waiting between pieces. A
// piece is typed only when a sighting taken since the previous piece began shows
// the billboard focused and none since the line began showed it red or yellow.
// The final Enter is its own piece and needs a sighting taken after the last
// character, so a line is never submitted into another window. Without enter
// (a probe line) the line is left unsubmitted. It reports false when focus was
// lost part-way.
func (t *lineTyper) typeChunks(ctx context.Context, d lineDelivery, s string, enter bool) (bool, error) {
	runes := []rune(s)
	var pieces []string
	for len(runes) > 0 {
		n := min(typeChunk, len(runes))
		pieces = append(pieces, string(runes[:n]))
		runes = runes[n:]
	}
	if len(pieces) > 0 && !t.submitted {
		// Start with Enter: anything left half-typed in the billboard from an earlier
		// aborted line is ended there and discarded by the helper, instead of being
		// glued to the front of this line. Empty lines are ignored by the helper.
		// Only then: should the keys miss the billboard, a needless Enter would
		// submit whatever a person had typed in the window that got them.
		pieces[0] = "\n" + pieces[0]
	}
	if enter {
		pieces = append(pieces, "\n") // Enter, as its own checked piece
	}
	last := len(pieces) - 1
	isEnter := func(i int) bool { return enter && i == last }

	// The watcher looks at the session until the line is done.
	stop := t.w.watch(ctx)
	defer stop()

	lineStart := time.Now()
	var waited time.Duration
	pieceStart, pieceEnd := lineStart, lineStart
	for i, piece := range pieces {
		// A pause (Scroll Lock, a locked workstation) and the delivery's gates
		// come before the focus checks, and count as one wait: after it, only a
		// sighting taken since counts.
		g0 := time.Now()
		if i > 0 {
			if err := waitWhilePaused(ctx); err != nil {
				return false, err
			}
		}
		if err := d.beforePiece(ctx); err != nil {
			return false, err
		}
		if t.w.personActive() {
			// They started working while the line was being typed: stop here. The
			// line is typed again once the session is quiet (prepare).
			return false, ErrSessionInUse
		}
		gateEnd := time.Now()
		waited += gateEnd.Sub(g0)
		Stats.Add("type.gate", gateEnd.Sub(g0))
		if i > 0 {
			// Enter must follow a sighting taken after the last character; other
			// pieces only need one taken since the previous piece began. After a
			// gate that waited, only a sighting taken since counts.
			since := pieceStart
			if isEnter(i) {
				since = pieceEnd
			}
			if gateEnd.Sub(g0) > 20*time.Millisecond && gateEnd.After(since) {
				since = gateEnd
			}
			w0 := time.Now()
			ok, err := t.w.clearSince(ctx, since, lineStart, 3*time.Second)
			waited += time.Since(w0)
			Stats.Add("type.check", time.Since(w0))
			if err != nil {
				return false, err
			}
			if !ok {
				return false, nil
			}
		}
		if postedFirstPieceGate(i, d.posted()) {
			// Never post the leading Enter blind: require a fresh black
			// sighting before the first piece too.
			w0 := time.Now()
			ok, err := t.w.clearSince(ctx, time.Now(), lineStart, 3*time.Second)
			waited += time.Since(w0)
			if err != nil {
				return false, err
			}
			if !ok {
				return false, nil
			}
		}
		if isEnter(i) && StrictEnabled() {
			// Strict: the Enter that ends the line is only sent when the remote
			// screen was just seen and the session owns the foreground.
			visible := true
			if err := t.w.codeVisible(ctx, 2*time.Second); err != nil {
				visible = false
			}
			send, revert := strictEnterActionFor(true, d.posted(), d.sessionForeground(), visible)
			if !send {
				Logf("host: strict: the remote screen was not verified before Enter; not pressing it")
				if revert {
					revertStrayInput()
				}
				return false, ErrBillboardNotFocused
			}
		}
		pieceStart = time.Now()
		t.submitted = false
		if err := d.send(piece, time.Duration(typeDelay.Load())); err != nil {
			return false, err
		}
		t.submitted = isEnter(i)
		pieceEnd = time.Now()
		Stats.Add("type.send", pieceEnd.Sub(pieceStart))
	}
	Stats.Inc("type.chars", int64(len(s)))
	Logf("host: typed %d chars in %v (%v of it waiting for focus checks)", len(s), time.Since(lineStart).Round(10*time.Millisecond), waited.Round(10*time.Millisecond))
	return true, nil
}

// revertStrayInput presses Ctrl+Z in the window that actually has the
// foreground, undoing text that went to the wrong app (Word, Excel, an editor)
// instead of the remote session. Used by the strict input guard.
func revertStrayInput() {
	chord, err := w32.ParseChord("Ctrl+Z")
	if err != nil {
		return
	}
	if err := w32.SendChord(chord); err != nil {
		Logf("host: strict: could not revert the stray input: %v", err)
		return
	}
	Logf("host: strict: reverted the stray input with Ctrl+Z")
}
