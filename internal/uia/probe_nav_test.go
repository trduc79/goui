//go:build windows

package uia

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"goui/internal/w32"
)

func dumpSnapshot(c *Client, snap Snapshot, path string) {
	var dump strings.Builder
	fmt.Fprintf(&dump, "token=%d count=%d\n", snap.Token, len(snap.Elements))
	for i, e := range snap.Elements {
		pat := ""
		if c.HasPattern(snap.Token, i, PatternInvoke) {
			pat += "I"
		}
		if c.HasPattern(snap.Token, i, PatternSelectionItem) {
			pat += "S"
		}
		if c.HasPattern(snap.Token, i, PatternScroll) {
			pat += "C"
		}
		if c.HasPattern(snap.Token, i, PatternScrollItem) {
			pat += "v"
		}
		if c.HasPattern(snap.Token, i, PatternValue) {
			pat += "V"
		}
		if c.HasPattern(snap.Token, i, PatternText) {
			pat += "T"
		}
		if c.HasPattern(snap.Token, i, PatternExpandCollapse) {
			pat += "E"
		}
		if c.HasPattern(snap.Token, i, PatternToggle) {
			pat += "G"
		}
		fmt.Fprintf(&dump, "%d|%s|%s|%s|%s|%s|%dx%d+%d+%d|off=%v|%s\n",
			i, e.Type, strings.ReplaceAll(e.Name, "\n", "\\n"), e.ClassName, e.AutomationID,
			pat, e.Rect.X, e.Rect.Y, e.Rect.Width, e.Rect.Height, e.Offscreen, e.HelpText)
	}
	_ = os.WriteFile(path, []byte(dump.String()), 0644)
}

func TestProbeNavigate(t *testing.T) {
	c := NewClient()
	snap, err := c.Snapshot(398726)
	if err != nil {
		t.Fatal(err)
	}
	fgBefore := w32.GetForegroundWindow()
	t.Logf("foreground before: %#x", fgBefore)
	target := -1
	for i, e := range snap.Elements {
		if e.AutomationID == "C0AUM2PRLA3" { // data-incidents (read channel)
			target = i
			break
		}
	}
	if target < 0 {
		t.Fatal("channel not found in sidebar")
	}
	// The row TreeItem lacks Invoke; its child group has Invoke.
	invoke := -1
	for i := target + 1; i < len(snap.Elements) && i < target+6; i++ {
		if snap.Elements[i].Type == "group" && strings.Contains(snap.Elements[i].ClassName, "p-channel_sidebar__channel") {
			invoke = i
			break
		}
	}
	t.Logf("target=%d invoke=%d", target, invoke)
	start := time.Now()
	if invoke >= 0 {
		if err := c.Invoke(snap.Token, invoke); err != nil {
			t.Fatalf("invoke: %v", err)
		}
	} else {
		if err := c.Select(snap.Token, target); err != nil {
			t.Fatalf("select: %v", err)
		}
	}
	t.Logf("action returned after %v", time.Since(start))
	time.Sleep(1200 * time.Millisecond)
	fgAfter := w32.GetForegroundWindow()
	t.Logf("foreground after: %#x (same=%v)", fgAfter, fgAfter == fgBefore)
	snap2, err := c.Snapshot(398726)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("after select: %d elements", len(snap2.Elements))
	out := os.Getenv("TEMP") + "\\goui_uia_channel_dump.txt"
	dumpSnapshot(c, snap2, out)
	t.Logf("dump written to %s", out)
	// Summary of important elements.
	for i, e := range snap2.Elements {
		switch e.Type {
		case "list", "tree", "edit", "tabitem":
			t.Logf("#%d %s name=%q aid=%q class=%q rect=%+v", i, e.Type, e.Name, e.AutomationID, e.ClassName, e.Rect)
		case "button":
			if e.Name == "Search" || strings.Contains(e.Name, "reply") || strings.Contains(e.Name, "Reply") || strings.Contains(e.Name, "channel") || strings.Contains(e.Name, "Channel") {
				t.Logf("#%d button name=%q rect=%+v", i, e.Name, e.Rect)
			}
		}
		if e.Type == "text" && (strings.Contains(e.ClassName, "channel") || strings.Contains(e.ClassName, "header")) {
			t.Logf("#%d text name=%q class=%q rect=%+v", i, e.Name, e.ClassName, e.Rect)
		}
	}
}
