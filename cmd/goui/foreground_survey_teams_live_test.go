//go:build windows

package main

import (
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"goui/internal/appsnap"
	"goui/internal/teams"
	"goui/internal/w32"
)

// TestLiveForegroundSurveyTeams samples the foreground window every 10 ms while each
// Teams command, snapshot and act click runs with another window in front, and logs
// how many samples had Teams in front (0 = it stayed in the background). Only sizes
// and counts are logged. Needs Teams, Slack and OneNote open and Visual Studio Code
// visible. GOUI_LIVE_FOREGROUND=1 go test -count=1 -p 1 -v -run TestLiveForegroundSurvey ./cmd/goui/
func TestLiveForegroundSurveyTeams(t *testing.T) {
	if os.Getenv("GOUI_LIVE_FOREGROUND") == "" {
		t.Skip()
	}
	exe, _ := os.Getwd()
	exe += `\..\..\bin\goui.exe`
	var other uintptr
	w32.EnumTopLevel(func(h uintptr) bool {
		if w32.IsWindowVisible(h) && strings.Contains(w32.WindowCaption(h), "Visual Studio Code") {
			other = h
			return false
		}
		return true
	})
	if other == 0 {
		t.Skip("no other window")
	}
	c, err := teams.New(0)
	if err != nil {
		t.Fatal(err)
	}
	root := w32.RootWindow(c.HWND)
	c.Close()
	measure := func(name string, fn func() string) {
		_ = w32.EnsureForeground(other, 3*time.Second)
		time.Sleep(600 * time.Millisecond)
		var seen atomic.Int32
		stop := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-stop:
					return
				default:
				}
				if w32.RootWindow(w32.GetForegroundWindow()) == root {
					seen.Add(1)
				}
				time.Sleep(10 * time.Millisecond)
			}
		}()
		t0 := time.Now()
		res := fn()
		close(stop)
		<-done
		t.Logf("%-28s %6v  teams was foreground in %3d samples  %s", name, time.Since(t0).Round(10*time.Millisecond), seen.Load(), res)
	}
	cli := func(args ...string) func() string {
		return func() string {
			out, err := exec.Command(exe, append([]string{"teams"}, args...)...).CombinedOutput()
			if err != nil {
				return "ERR " + strings.TrimSpace(string(out))[:min(80, len(strings.TrimSpace(string(out))))]
			}
			return ""
		}
	}
	act := func(action, name string) func() string {
		return func() string {
			_, err := appsnap.Act(remoteApps["teams"], appsnap.ActRequest{Action: action, Name: name, Type: "Button"})
			if err != nil {
				return "ERR " + err.Error()
			}
			return ""
		}
	}
	snap := func(app string) func() string {
		return func() string {
			_, err := appsnap.Take(remoteApps[app], 0, 20000)
			if err != nil {
				return "ERR " + err.Error()
			}
			return ""
		}
	}
	measure("teams status", cli("status"))
	measure("teams chats", cli("chats"))
	measure("teams read", cli("read", "-limit", "3"))
	measure("teams scroll up", cli("scroll", "-direction", "up", "-steps", "1", "-limit", "3"))
	measure("teams scroll down", cli("scroll", "-direction", "down", "-steps", "1", "-limit", "3"))
	measure("teams search (background)", cli("search", "-query", "the", "-limit", "1", "-search-mode", "background"))
	measure("teams clear-search (bg)", cli("clear-search", "-search-mode", "background"))
	measure("snapshot teams", snap("teams"))
	measure("snapshot slack", snap("slack"))
	measure("snapshot onenote", snap("onenote"))
	appOf := func() string {
		out, _ := exec.Command(exe, "teams", "status").CombinedOutput()
		for _, l := range strings.Split(string(out), "\n") {
			if strings.Contains(l, "\"app\"") {
				return strings.TrimSpace(l)
			}
		}
		return "?"
	}
	for _, name := range []string{"Activity", "Calendar", "Chat"} {
		measure("act click "+name, act("click", name))
		time.Sleep(1200 * time.Millisecond)
		t.Logf("   -> %s", appOf())
	}
}
