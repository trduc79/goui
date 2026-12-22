package rdpbridge

import "sync/atomic"

// The strict input guard (GOUI_STRICT or -strict): before the Enter that ends
// a typed line, verify that the remote screen was just seen and that the
// session owns the foreground. Otherwise no Enter is sent and the text that
// went to whatever app is in front is undone with Ctrl+Z.
var strictMode atomic.Bool

// postedInput selects background input: key and mouse messages are posted to
// the session input window instead of using SendInput.
var postedInput atomic.Bool

// SetPostedInput controls background input mode.
func SetPostedInput(on bool) { postedInput.Store(on) }

// PostedInput reports whether background input mode is on.
func PostedInput() bool { return postedInput.Load() }

// SetStrict turns the strict input guard on or off.
func SetStrict(on bool) { strictMode.Store(on) }

// StrictEnabled reports whether the strict input guard is on.
func StrictEnabled() bool { return strictMode.Load() }

// postedFirstPieceGate reports whether the piece at index needs a fresh black
// sighting before it is sent. In posted mode the leading Enter of the first
// piece must never go out blind; in foreground mode the existing focus checks
// already cover it.
func postedFirstPieceGate(index int, posted bool) bool {
	return posted && index == 0
}

// postLine reports whether a line is sent with posted input. Background mode
// always posts. A foreground session posts only its goodbye (closing), and only
// while the session is behind: the goodbye is typed while no command runs, with
// -reuse long after the user got their window back, so it must not bring the
// session forward. With the session in front the goodbye is typed as before,
// because the focus messages posted around the keys would tell a client that
// really has focus that it lost it.
func postLine(background, closing, sessionInFront bool) bool {
	return background || (closing && !sessionInFront)
}

// inputModeName labels the input mode for metrics.
func inputModeName(posted bool) string {
	if posted {
		return "background"
	}
	return "foreground"
}

// retryWaitsForFocus reports whether a focus loss in the middle of a line may
// use the foreground wait (and its real click). In posted mode it must not:
// the line is given up and the link retries it.
func retryWaitsForFocus(posted bool) bool { return !posted }

// strictEnterActionFor is strictEnterAction including the input mode. In
// posted (background) mode nothing is ever typed into another app, so the
// automatic Ctrl+Z revert does not apply (the plan withdraws it): only a fresh
// sighting of the code gates Enter.
func strictEnterActionFor(strict, posted, sessionForeground, codeVisible bool) (send, revert bool) {
	if !strict {
		return true, false
	}
	if posted {
		return codeVisible, false
	}
	return strictEnterAction(true, sessionForeground, codeVisible)
}

// strictEnterAction decides what to do with the final Enter of a line: send
// it, or refuse it and revert the stray input. It is pure so the policy is
// testable without a remote desktop.
//
//   - Not strict: send it as before.
//   - Session not in front: the text went to another app, so undo it there.
//   - Session in front but the code was not just seen (lock screen, wrong
//     screen): send nothing at all - Enter and Ctrl+Z alike would be typed
//     into an unverified remote screen.
func strictEnterAction(strict, sessionForeground, codeVisible bool) (send, revert bool) {
	if !strict {
		return true, false
	}
	if !sessionForeground {
		return false, true
	}
	if !codeVisible {
		return false, false
	}
	return true, false
}
