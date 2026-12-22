package mcp

import (
	"strings"
	"testing"
)

// TestRemoteUpdateToolRefusesBeforeRunning: a wrong action or target is
// refused without starting goui.
func TestRemoteUpdateToolRefusesBeforeRunning(t *testing.T) {
	tl := remoteUpdateTool()
	for _, c := range []struct {
		a    args
		want string
	}{
		{args{"action": "bogus"}, "unknown action"},
		{args{"action": "install", "target": "bogus"}, "target"},
	} {
		if _, err := tl.run(c.a); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.a, err, c.want)
		}
	}
}

// TestRemoteUpdateToolSaysWhenToUseIt: the description is how a model finds
// the tool, so it names the situations and the user's OK.
func TestRemoteUpdateToolSaysWhenToUseIt(t *testing.T) {
	d := remoteUpdateTool().Description
	for _, want := range []string{"older goui build", "after asking the user", "-disk-update", "check", "install"} {
		if !strings.Contains(d, want) {
			t.Errorf("the description does not say %q", want)
		}
	}
}
