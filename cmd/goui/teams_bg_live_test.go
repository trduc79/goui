//go:build windows

package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"goui/internal/appsnap"
	"goui/internal/teams"
	"goui/internal/w32"
)

// TestLiveTeamsBackgroundSearch runs search and clear-search with -search-mode
// background while another window (Visual Studio Code, if open) is in front, and
// checks that Teams never came to the front and that the message box (a draft,
// if the user has one) is untouched. Run once on a page with a message box (Chat)
// and once on one without (Calendar). Results are not printed, only sizes.
//
// GOUI_LIVE_TEAMS_BG=1 go test -count=1 -p 1 -v -run TestLiveTeamsBackgroundSearch ./cmd/goui/
func TestLiveTeamsBackgroundSearch(t *testing.T) {
	if os.Getenv("GOUI_LIVE_TEAMS_BG") == "" {
		t.Skip("set GOUI_LIVE_TEAMS_BG=1 (drives the open Teams window; needs the goui.exe built in bin)")
	}
	exe, _ := os.Getwd()
	exe = exe + `\..\..\bin\goui.exe`
	c, err := teams.New(0)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	draft := func() int {
		s, err := c.UIA.Snapshot(c.HWND)
		if err != nil {
			return -1
		}
		n := 0
		for i, e := range s.Elements {
			if e.Type == "edit" && strings.HasPrefix(e.AutomationID, "new-message") {
				v, _ := c.UIA.Value(s.Token, i)
				n += len(v)
			}
		}
		return n
	}
	teamsFront := func() bool { return w32.RootWindow(w32.GetForegroundWindow()) == w32.RootWindow(c.HWND) }
	var other uintptr
	w32.EnumTopLevel(func(h uintptr) bool {
		if w32.IsWindowVisible(h) && strings.Contains(w32.WindowCaption(h), "Visual Studio Code") {
			other = h
			return false
		}
		return true
	})
	if other == 0 {
		t.Skip("needs another visible window (Visual Studio Code) to put in front")
	}
	run := func(args ...string) (int, error) {
		out, err := exec.Command(exe, append([]string{"teams"}, args...)...).CombinedOutput()
		if err != nil {
			t.Logf("error text: %.160s", strings.TrimSpace(string(out)))
		}
		return len(out), err
	}
	for _, page := range []string{"Calendar", "Chat"} {
		appsnap.Act(remoteApps["teams"], appsnap.ActRequest{Action: "click", Name: page, Type: "Button"})
		time.Sleep(1500 * time.Millisecond)
		_ = w32.EnsureForeground(other, 3*time.Second)
		time.Sleep(500 * time.Millisecond)
		before := draft()
		t0 := time.Now()
		n, err := run("search", "-query", "the", "-search-mode", "background", "-limit", "3")
		front1 := teamsFront()
		draft1 := draft()
		d1 := time.Since(t0).Round(time.Millisecond)
		t0 = time.Now()
		_, cerr := run("clear-search", "-search-mode", "background")
		front2 := teamsFront()
		d2 := time.Since(t0).Round(time.Millisecond)
		after := draft()
		t.Logf("%s page: search %v (%d bytes, err=%v), clear-search %v (err=%v), draft chars %d -> %d -> %d, Teams forward after search: %v, after clear: %v", page, d1, n, err != nil, d2, cerr != nil, before, draft1, after, front1, front2)
		if err != nil || cerr != nil {
			t.Errorf("%s: background search/clear failed", page)
		}
		if front1 || front2 {
			t.Errorf("%s: Teams came to the front", page)
		}
		if before != after {
			t.Errorf("%s: the message box changed (%d -> %d chars)", page, before, after)
		}
	}
	appsnap.Act(remoteApps["teams"], appsnap.ActRequest{Action: "click", Name: "Chat", Type: "Button"})
}
