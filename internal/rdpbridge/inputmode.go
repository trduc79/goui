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

// DefaultInputMode is the mode of a remote command that names none (an empty
// -input and GOUI_REMOTE_INPUT): background, so a command leaves the session
// behind the user's windows. A HostOptions built in code keeps its zero value,
// foreground; only ParseInputMode applies this default.
const DefaultInputMode = InputBackground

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

// ParseInputMode reads an -input value; empty means DefaultInputMode.
func ParseInputMode(s string) (InputMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "":
		return DefaultInputMode, nil
	case "foreground":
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
	// InputTechniqueAuto lets the connect pick the technique (plan 13.5): a
	// helper that echoes gets probe lines, the technique remembered for this
	// client first, then focus, attach and sendtimeout, until one echoes; with
	// one that does not, the remembered technique or focus. It is the zero
	// value and the default. It is a request only: keys are never posted with
	// it (postKeys treats it as focus).
	InputTechniqueAuto InputTechnique = iota
	// InputFocusMessages posts WM_SETFOCUS before the keys and WM_KILLFOCUS
	// after: measured to work while the session is behind (plain posting does
	// not).
	InputFocusMessages
	InputPost        // plain PostMessage
	InputAttachFocus // AttachThreadInput + SetFocus around the post
	InputSendTimeout // synchronous SendMessageTimeout
	InputChar        // WM_CHAR per rune (known not to reach RDP; regression row)
)

// String names the technique.
func (t InputTechnique) String() string {
	switch t {
	case InputTechniqueAuto:
		return "auto"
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

// ParseInputTechnique reads a technique name (auto, post, focus, attach,
// sendtimeout, char); empty means the default, auto.
func ParseInputTechnique(s string) (InputTechnique, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "auto":
		return InputTechniqueAuto, nil
	case "focus":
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
	return InputTechniqueAuto, fmt.Errorf("unknown input technique %q (auto, focus, attach, sendtimeout, post, char)", s)
}

// connectStep is one check ConnectHost runs before it types a background
// knock. Each passes or decides the outcome (connectStepAction).
type connectStep int

const (
	stepPreflight connectStep = iota + 1 // session not minimized, input window valid
	stepCode                             // the billboard code seen
	stepFocus                            // the code black: focused and idle
	stepEcho                             // a probe line echoed: a technique delivers and the layout fits (13.4, 13.5)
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
	// SkipIfInUse fails the connect at once, instead of waiting, while a person
	// is using the remote session (the keep-alive's ping).
	SkipIfInUse bool
	// Technique delivers background (posted) keys. Its zero value,
	// InputTechniqueAuto, lets the connect pick one with probe lines (plan
	// 13.5); any other value is used as given, after one probe line that
	// checks the layout.
	Technique InputTechnique
	// HelloWait, when set, replaces helloWaitFor for the background knock.
	HelloWait time.Duration
}
