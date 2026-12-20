//go:build windows

package main

import (
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"goui/internal/appwin"
	"goui/internal/w32"
)

func TestLiveForegroundSurveyApps(t *testing.T) {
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
	apps := map[string]uintptr{}
	if h, err := remoteApps["slack"](0); err == nil && h != 0 {
		apps["slack"] = w32.RootWindow(h)
	}
	if h, err := remoteApps["onenote"](0); err == nil && h != 0 {
		apps["onenote"] = w32.RootWindow(h)
	}
	_ = appwin.Match{}
	measure := func(app string, args ...string) {
		root := apps[app]
		if root == 0 {
			t.Logf("%-10s %-28s skipped (not open)", app, strings.Join(args, " "))
			return
		}
		_ = w32.EnsureForeground(other, 3*time.Second)
		time.Sleep(600 * time.Millisecond)
		var seen atomic.Int32
		stop, done := make(chan struct{}), make(chan struct{})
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
		out, err := exec.Command(exe, append([]string{app}, args...)...).CombinedOutput()
		close(stop)
		<-done
		msg := ""
		if err != nil {
			s := strings.TrimSpace(string(out))
			msg = "ERR " + s[:min(90, len(s))]
		}
		t.Logf("%-10s %-28s %6v  foreground samples %3d  %s", app, strings.Join(args, " "), time.Since(t0).Round(10*time.Millisecond), seen.Load(), msg)
	}
	measure("slack", "status")
	measure("slack", "channels")
	measure("slack", "threads")
	measure("slack", "search", "-query", "the")
	measure("slack", "clear-search")
	measure("onenote", "status")
	measure("onenote", "read")
}
