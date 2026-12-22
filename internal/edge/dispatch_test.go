//go:build windows

package edge

import (
	"strings"
	"testing"
)

func TestRoute(t *testing.T) {
	tests := []struct {
		action   Action
		edgeai   bool
		want     Path
		contains string
	}{
		{ActionEvalJS, true, PathEdgeAI, "CDP"},
		{ActionEvalJS, false, PathNative, "not available"},
		{ActionClickWeb, true, PathEdgeAI, "CDP"},
		{ActionClickWeb, false, PathNative, "UI Automation"},
		{ActionReadPage, true, PathEdgeAI, "CDP"},
		{ActionReadPage, false, PathNative, "UIA document"},
		// Browser chrome and dialogs are always native, even with edgeai.
		{ActionBrowserUI, true, PathNative, "chrome"},
		{ActionBrowserUI, false, PathNative, "chrome"},
		{ActionDialog, true, PathNative, "browser UI"},
		{ActionDialog, false, PathNative, "browser UI"},
		{ActionNetworkAuth, true, PathNative, "browser UI"},
		{ActionNetworkAuth, false, PathNative, "browser UI"},
		{Action("mystery"), true, PathNative, "default"},
	}
	for _, tt := range tests {
		got, why := Route(tt.action, tt.edgeai)
		if got != tt.want || !strings.Contains(why, tt.contains) {
			t.Errorf("Route(%q, edgeai=%v) = %q, %q; want %q with %q",
				tt.action, tt.edgeai, got, why, tt.want, tt.contains)
		}
	}
}

func TestRouteNeverLosesNativeForDialogs(t *testing.T) {
	// A dialog can appear in the middle of any CDP task; the native path must
	// stay the answer for it.
	for _, edgeai := range []bool{false, true} {
		for _, a := range []Action{ActionDialog, ActionNetworkAuth} {
			if p, _ := Route(a, edgeai); p != PathNative {
				t.Fatalf("Route(%q, %v) = %q, want native", a, edgeai, p)
			}
		}
	}
}
