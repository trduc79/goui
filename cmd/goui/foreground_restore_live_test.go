//go:build windows

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"goui/internal/w32"
)

// TestLiveForegroundGivenBack checks that commands whose UI Automation calls
// activate the app give the user's window back: right away, not after an idle
// wait (B1), and also when the app was not minimized (B2, B3). See
// docs/plan-native-stealth.md, sections 6.1 and 9.1.
//
// Opt-in, on a live desktop with VS Code open and bin\goui.exe built:
//
//	GOUI_LIVE_FOREGROUND=1
//	GOUI_LIVE_TEAMS_CHAT=<a chat that is not the open one>   (teams open; the previous chat is restored)
//	GOUI_LIVE_EXCEL_SHEET=<a sheet that is not the active one> (excel open; the active sheet is restored)
//	GOUI_LIVE_EXCEL_CELL=<a cell to select, e.g. B3>          (excel select changes the selection)
//
// slack channels runs whenever Slack is open. Each case is skipped when its
// app or variable is missing.
func TestLiveForegroundGivenBack(t *testing.T) {
	if os.Getenv("GOUI_LIVE_FOREGROUND") == "" {
		t.Skip("set GOUI_LIVE_FOREGROUND=1")
	}
	exe, _ := os.Getwd()
	exe += `\..\..\bin\goui.exe`
	if _, err := os.Stat(exe); err != nil {
		t.Skip("bin\\goui.exe not built")
	}
	var user uintptr
	w32.EnumTopLevel(func(h uintptr) bool {
		if w32.IsWindowVisible(h) && strings.Contains(w32.WindowCaption(h), "Visual Studio Code") {
			user = h
			return false
		}
		return true
	})
	if user == 0 {
		t.Skip("no VS Code window to stand in for the user's window")
	}
	defer func() { _ = w32.EnsureForeground(user, 3*time.Second) }()

	// The longest the app may stay in front: the UI Automation call and its
	// check, never the 10 s idle wait.
	const limit = 4 * time.Second
	run := func(name, app string, args ...string) {
		h, err := remoteApps[app](0)
		if err != nil || h == 0 {
			t.Logf("%s: skipped (%s not open)", name, app)
			return
		}
		root := w32.RootWindow(h)
		if err := w32.EnsureForeground(user, 3*time.Second); err != nil {
			t.Fatalf("put VS Code in front: %v", err)
		}
		time.Sleep(600 * time.Millisecond)
		var inFront atomic.Int64 // nanoseconds with the app in front
		stop, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			last := time.Now()
			for {
				select {
				case <-stop:
					return
				case <-time.After(10 * time.Millisecond):
				}
				now := time.Now()
				if w32.RootWindow(w32.GetForegroundWindow()) == root {
					inFront.Add(int64(now.Sub(last)))
				}
				last = now
			}
		}()
		out, err := exec.Command(exe, append([]string{app}, args...)...).CombinedOutput()
		time.Sleep(300 * time.Millisecond)
		close(stop)
		<-done
		if err != nil {
			t.Errorf("%s: %v: %s", name, err, strings.TrimSpace(string(out)))
			return
		}
		front := time.Duration(inFront.Load()).Round(10 * time.Millisecond)
		t.Logf("%s: app in front for %v", name, front)
		if w32.RootWindow(w32.GetForegroundWindow()) == root {
			t.Errorf("%s: the app is still in front after the command", name)
		}
		if front > limit {
			t.Errorf("%s: the app was in front for %v (limit %v)", name, front, limit)
		}
	}

	if chat := os.Getenv("GOUI_LIVE_TEAMS_CHAT"); chat != "" {
		run("teams open", "teams", "open", "-chat", chat, "-limit", "1")
	}
	run("slack channels", "slack", "channels")

	sheet, cell := os.Getenv("GOUI_LIVE_EXCEL_SHEET"), os.Getenv("GOUI_LIVE_EXCEL_CELL")
	if sheet == "" && cell == "" {
		return
	}
	var before struct {
		ActiveSheet string `json:"active_sheet"`
	}
	if out, err := exec.Command(exe, "excel", "status").Output(); err == nil {
		_ = json.Unmarshal(out, &before)
	}
	if sheet != "" {
		run("excel open", "excel", "open", "-sheet", sheet)
	}
	if cell != "" {
		run("excel select", "excel", "select", "-cell", cell)
	}
	if before.ActiveSheet != "" && !strings.EqualFold(before.ActiveSheet, sheet) {
		run("excel open (back)", "excel", "open", "-sheet", before.ActiveSheet)
	}
}
