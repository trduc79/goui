//go:build windows

package rdpbridge

import (
	"context"
	"errors"
	"fmt"
	"time"

	"goui/internal/w32"
)

const (
	// wakeKeyDelay is the pause after each posted wake key.
	wakeKeyDelay = 50 * time.Millisecond
	// wakeSeenWithin is how long sendWake waits for a fresh sighting of the
	// helper's code before it gives up without sending.
	wakeSeenWithin = 3 * time.Second
)

// ErrWakeTookFront reports that the technique brought a session that was
// behind to the front; the user's window was given back.
var ErrWakeTookFront = errors.New("rdpbridge: posting the wake keys brought the session to the front")

// wakeMessage is one posted key message of a wake sequence.
type wakeMessage struct {
	msg    uint32
	vk     uint16
	lparam uintptr
}

// wakeMessages is the down and up message of every key in order. Only F13 to
// F24 are accepted, so nothing else can be posted this way.
func wakeMessages(keys []uint16) ([]wakeMessage, error) {
	if len(keys) == 0 {
		return nil, errors.New("rdpbridge: no wake keys")
	}
	var out []wakeMessage
	for _, vk := range keys {
		if !IsWakeKey(vk) {
			return nil, fmt.Errorf("rdpbridge: %s is not a wake key", WakeKeyName(vk))
		}
		down, up := keyMessages(vk)
		out = append(out, wakeMessage{w32.WM_KEYDOWN, vk, down}, wakeMessage{w32.WM_KEYUP, vk, up})
	}
	return out, nil
}

// EffectiveWakeTechnique is how a wake sequence asked for with t is really
// posted: with the session in front, focus and attach become plain posting.
func EffectiveWakeTechnique(t InputTechnique, sessionInFront bool) InputTechnique {
	return postedTechniqueFor(t, sessionInFront)
}

// postWakeMessages posts msgs to hwnd with tech. A modifier held on the local
// keyboard stops it before the next key down; a key that went down is always
// let up.
func postWakeMessages(hwnd uintptr, msgs []wakeMessage, tech InputTechnique) error {
	if tech == InputChar {
		return errors.New("rdpbridge: char cannot post function keys")
	}
	cleanup, err := focusForPost(tech, hwnd)
	if err != nil {
		return err
	}
	defer cleanup()
	for _, m := range msgs {
		if m.msg == w32.WM_KEYDOWN && w32.AnyModifierHeld() {
			return ErrModifierHeld
		}
		if !deliverKeyMessage(tech, hwnd, m.msg, m.vk, m.lparam) {
			return fmt.Errorf("PostMessage %#x failed for window %#x", m.msg, hwnd)
		}
		if m.msg == w32.WM_KEYUP {
			time.Sleep(wakeKeyDelay)
		}
	}
	return nil
}

// sendWake posts the wake sequence to the session's input window, behind the
// same gates as other posted input (modifiers up; local input idle when the
// session is in front), and only right after seen found the helper on screen
// (its code, or a docked helper's tab). It
// does not interleave with a line being typed. It returns the technique the
// keys were really posted with.
func (t *lineTyper) sendWake(ctx context.Context, keys []uint16, tech InputTechnique, seen func(context.Context) error) (InputTechnique, error) {
	msgs, err := wakeMessages(keys)
	if err != nil {
		return tech, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	d := t.bg
	if err := waitWhilePaused(ctx); err != nil {
		return tech, err
	}
	if err := d.beforePiece(ctx); err != nil {
		return tech, err
	}
	if err := seen(ctx); err != nil {
		return tech, err
	}
	if !validInputTarget(d.session, d.input) {
		return tech, fmt.Errorf("refusing to post keys: window %#x is not the input window of session %#x (stale handle?)", d.input, d.session)
	}
	inFront := d.sessionForeground()
	used := postedTechniqueFor(tech, inFront)
	user := w32.GetForegroundWindow()
	Logf("host: posting %d wake keys with %s", len(keys), used)
	err = postWakeMessages(d.input, msgs, used)
	if !inFront && d.sessionForeground() {
		giveForegroundBack(user)
		return used, ErrWakeTookFront
	}
	return used, err
}

// seeBoard is the wake gate of a connected session: the helper's code must be
// on screen.
func (t *lineTyper) seeBoard(ctx context.Context) error {
	return t.w.seenSince(ctx, time.Now(), wakeSeenWithin)
}

// PostWakeKeys posts the wake sequence into the session of this connection
// (see sendWake).
func (s *HostSession) PostWakeKeys(ctx context.Context, keys []uint16, tech InputTechnique) (InputTechnique, error) {
	if s.wake == nil {
		return tech, errors.New("rdpbridge: this session has no window to post to")
	}
	return s.wake(ctx, keys, tech)
}
