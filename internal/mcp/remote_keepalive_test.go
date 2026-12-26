package mcp

import (
	"strings"
	"testing"
)

// TestRemoteKeepAliveToolRefusesBeforeRunning: a wrong action or duration is
// refused without starting goui.
func TestRemoteKeepAliveToolRefusesBeforeRunning(t *testing.T) {
	tl := remoteKeepAliveTool()
	for _, c := range []struct {
		a    args
		want string
	}{
		{args{"action": "bogus"}, "unknown action"},
		{args{"action": "on", "every": "four minutes"}, "every"},
		{args{"action": "on", "for": "all day"}, "for"},
	} {
		if _, err := tl.run(c.a); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.a, err, c.want)
		}
	}
}

// TestRemoteKeepAliveToolSaysWhatItDoes: the description is how a model finds
// the tool and knows it starts automatically after a successful connection.
func TestRemoteKeepAliveToolSaysWhatItDoes(t *testing.T) {
	d := remoteKeepAliveTool().Description
	for _, want := range []string{"idle", "background input", "Automatic keep-alive", "5m", "locked"} {
		if !strings.Contains(d, want) {
			t.Errorf("the description does not say %q", want)
		}
	}
}
