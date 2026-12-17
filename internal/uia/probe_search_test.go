//go:build windows

package uia

import (
	"os"
	"strings"
	"testing"
	"time"

	"goui/internal/w32"
)

func TestProbeSearchOpen(t *testing.T) {
	c := NewClient()
	fg := w32.GetForegroundWindow()
	snap, err := c.Snapshot(398726)
	if err != nil {
		t.Fatal(err)
	}
	idx := -1
	for i, e := range snap.Elements {
		if e.Type == "button" && e.Name == "Search" && strings.Contains(e.ClassName, "p-top_nav__search") {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatal("search button not found")
	}
	if err := c.Invoke(snap.Token, idx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(600 * time.Millisecond)
	snap2, err := c.Snapshot(398726)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("after opening search: count=%d fgSame=%v", len(snap2.Elements), w32.GetForegroundWindow() == fg)
	out := os.Getenv("TEMP") + "\\goui_uia_search_open_dump.txt"
	dumpSnapshot(c, snap2, out)
	for i, e := range snap2.Elements {
		switch e.Type {
		case "edit", "list", "listitem":
			name := strings.ReplaceAll(e.Name, "\n", "\\n")
			if len(name) > 100 {
				name = name[:100] + "..."
			}
			val := ""
			if e.Type == "edit" {
				val, _ = c.Value(snap2.Token, i)
			}
			t.Logf("#%d %s name=%q value=%q class=%q aid=%q rect=%+v", i, e.Type, name, val, e.ClassName, e.AutomationID, e.Rect)
		case "button":
			if e.Name != "" && !strings.Contains(e.ClassName, "ql") && len(e.Name) < 40 {
				t.Logf("#%d button name=%q class=%q rect=%+v", i, e.Name, e.ClassName, e.Rect)
			}
		}
	}
}
