package rdpbridge

import (
	"strings"
	"testing"
	"time"
)

func TestParseInputMode(t *testing.T) {
	for in, want := range map[string]InputMode{
		"": InputBackground, "foreground": InputForeground, " Background ": InputBackground, "AUTO": InputAuto,
	} {
		got, err := ParseInputMode(in)
		if err != nil || got != want {
			t.Errorf("ParseInputMode(%q) = %v, %v; want %v", in, got, err, want)
		}
		if again, err := ParseInputMode(got.String()); err != nil || again != got {
			t.Errorf("%v does not round-trip through its name: %v, %v", got, again, err)
		}
	}
	if _, err := ParseInputMode("sideways"); err == nil {
		t.Error("an unknown mode was accepted")
	}
}

// A HostOptions left at its zero value types in the foreground and, in
// background, lets the connect pick the technique. The default of a command
// that names no mode is DefaultInputMode (ParseInputMode), not this.
func TestHostOptionsZeroValue(t *testing.T) {
	var o HostOptions
	if o.Input != InputForeground {
		t.Errorf("zero input mode = %v, want foreground", o.Input)
	}
	if o.Technique != InputTechniqueAuto {
		t.Errorf("zero technique = %v, want auto", o.Technique)
	}
}

// The table of plan 13.2.
func TestConnectStepAction(t *testing.T) {
	steps := []connectStep{stepPreflight, stepCode, stepFocus, stepEcho, stepHello, stepCaps}
	for _, step := range steps {
		for _, mode := range []InputMode{InputForeground, InputBackground, InputAuto} {
			if got := connectStepAction(mode, step, true); got != stepContinue {
				t.Errorf("%v, %v passed: %v, want continue", mode, step, got)
			}
		}
		if got := connectStepAction(InputBackground, step, false); got != stepFail {
			t.Errorf("background, %v failed: %v, want fail", step, got)
		}
		want := stepFallBack
		if step == stepCode {
			// Locked, signed out or no helper: the foreground cannot fix it and
			// would only take the user's window.
			want = stepFail
		}
		if got := connectStepAction(InputAuto, step, false); got != want {
			t.Errorf("auto, %v failed: %v, want %v", step, got, want)
		}
	}
	// An error outside the steps (step 0) never falls back.
	if got := connectStepAction(InputAuto, 0, false); got != stepFail {
		t.Errorf("auto, no step: %v, want fail", got)
	}
	names := map[string]bool{}
	for _, step := range steps {
		n := step.String()
		if strings.HasPrefix(n, "step") || names[n] {
			t.Errorf("step %d has no name of its own: %q", int(step), n)
		}
		names[n] = true
	}
}

func TestHelloWaitFor(t *testing.T) {
	if got := helloWaitFor(true); got != 8*time.Second {
		t.Errorf("idle helper: %v, want 8s", got)
	}
	// A helper in another session holds the knock for knockIdleAfter.
	if got := helloWaitFor(false); got <= knockIdleAfter {
		t.Errorf("busy helper: %v, want more than knockIdleAfter (%v)", got, knockIdleAfter)
	}
}
