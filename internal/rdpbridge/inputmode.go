package rdpbridge

import (
	"fmt"
	"strings"
	"time"
)

// InputMode is how the host's typed lines reach the session: real input with
// the session in front, key messages posted while it stays where it is, or
// posted first and real input when that fails at connect. A session's mode is
// decided once, in ConnectHost, before any command exists (plan 13.2).
type InputMode int

const (
	InputForeground InputMode = iota // SendInput, the session brought to the front (the zero value)
	InputBackground                  // posted key messages; the session stays where it is
	InputAuto                        // background, or foreground when background fails at connect
)

// String names the mode as the -input flag spells it.
func (m InputMode) String() string {
	switch m {
	case InputBackground:
		return "background"
	case InputAuto:
		return "auto"
	}
	return "foreground"
}

// ParseInputMode reads an -input value; empty means foreground.
func ParseInputMode(s string) (InputMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "foreground":
		return InputForeground, nil
	case "background":
		return InputBackground, nil
	case "auto":
		return InputAuto, nil
	}
	return InputForeground, fmt.Errorf("unknown input mode %q (foreground, background, auto)", s)
}

// InputTechnique is how posted key messages are delivered (probe rows #4-#6).
type InputTechnique int

const (
	// InputFocusMessages posts WM_SETFOCUS before the keys and WM_KILLFOCUS
	// after. It is the zero value: the default, measured to work while the
	// session is behind (plain posting does not).
	InputFocusMessages InputTechnique = iota
	InputPost                         // plain PostMessage
	InputAttachFocus                  // AttachThreadInput + SetFocus around the post
	InputSendTimeout                  // synchronous SendMessageTimeout
	InputChar                         // WM_CHAR per rune (known not to reach RDP; regression row)
)

// String names the technique.
func (t InputTechnique) String() string {
	switch t {
	case InputPost:
		return "post"
	case InputAttachFocus:
		return "attach"
	case InputSendTimeout:
		return "sendtimeout"
	case InputChar:
		return "char"
	}
	return "focus"
}

// ParseInputTechnique reads a technique name (post, focus, attach, sendtimeout,
// char); empty means the default, focus.
func ParseInputTechnique(s string) (InputTechnique, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "focus":
		return InputFocusMessages, nil
	case "post":
		return InputPost, nil
	case "attach":
		return InputAttachFocus, nil
	case "sendtimeout":
		return InputSendTimeout, nil
	case "char":
		return InputChar, nil
	}
	return InputFocusMessages, fmt.Errorf("unknown input technique %q (post, focus, attach, sendtimeout, char)", s)
}

// connectStep is one check ConnectHost runs before it types a background
// knock. Each passes or decides the outcome (connectStepAction).
type connectStep int

const (
	stepPreflight connectStep = iota + 1 // session not minimized, input window valid
	stepCode                             // the billboard code seen
	stepFocus                            // the code black: focused and idle
	stepEcho                             // the idle code echoes a probe line (13.4; not built yet)
	stepHello                            // the knock answered by a hello in time
	stepCaps                             // the helper decodes lower-case lines
)

// String names the step; fallback counters and messages use it.
func (s connectStep) String() string {
	switch s {
	case stepPreflight:
		return "preflight"
	case stepCode:
		return "code"
	case stepFocus:
		return "focus"
	case stepEcho:
		return "echo"
	case stepHello:
		return "hello"
	case stepCaps:
		return "caps"
	}
	return fmt.Sprintf("step%d", int(s))
}

// connectAction is what a connect step's result means.
type connectAction int

const (
	stepContinue connectAction = iota // go on to the next step
	stepFail                          // give up: return the error
	stepFallBack                      // connect again in the foreground
)

// connectStepAction is the table of plan 13.2. A step that passes goes on. A
// step that fails ends a background connect with its error, and makes auto
// connect in the foreground instead, except when the billboard code is not
// seen at all: then the remote is locked, signed out or has no helper, and
// the foreground cannot fix that; it would only take the user's window. The
// foreground runs none of these steps, so a failure there is just an error, as
// is one outside the steps (step 0: a key or crypto error, say).
func connectStepAction(mode InputMode, step connectStep, ok bool) connectAction {
	if ok {
		return stepContinue
	}
	if mode == InputAuto {
		switch step {
		case stepPreflight, stepFocus, stepEcho, stepHello, stepCaps:
			return stepFallBack
		}
	}
	return stepFail
}

// helloWaitFor is how long a background knock waits for the helper's hello.
// The connect measured about 3 s from an idle helper. A helper still showing
// another session's frames holds a knock until that session has been quiet for
// knockIdleAfter (10 s), so it gets longer.
func helloWaitFor(helperIdle bool) time.Duration {
	if helperIdle {
		return 8 * time.Second
	}
	return 15 * time.Second
}

// HostOptions are the input settings of one connection.
type HostOptions struct {
	Input InputMode
	// Technique delivers background (posted) keys. Its zero value is
	// InputFocusMessages, the default measured to work behind the session.
	Technique InputTechnique
	// HelloWait, when set, replaces helloWaitFor for the background knock.
	HelloWait time.Duration
}
