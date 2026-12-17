//go:build windows

package uia

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestProbeSearchSubmit(t *testing.T) {
	c := NewClient()
	snap, err := c.Snapshot(398726)
	if err != nil {
		t.Fatal(err)
	}
	idx := -1
	for i, e := range snap.Elements {
		if e.Type == "listitem" && strings.HasPrefix(e.Name, "Search for: ") && strings.HasPrefix(e.AutomationID, "c-search_autocomplete__suggestion_") {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatal("search suggestion not found")
	}
	if err := c.Invoke(snap.Token, idx); err != nil {
		t.Fatalf("invoke suggestion: %v", err)
	}
	time.Sleep(1800 * time.Millisecond)
	snap2, err := c.Snapshot(398726)
	if err != nil {
		t.Fatal(err)
	}
	out := os.Getenv("TEMP") + "\\goui_uia_search_results_dump.txt"
	dumpSnapshot(c, snap2, out)
	t.Logf("after search submit: count=%d dump=%s", len(snap2.Elements), out)
	for i, e := range snap2.Elements {
		switch e.Type {
		case "edit", "combobox", "list", "listitem", "window", "tabitem":
			name := strings.ReplaceAll(e.Name, "\n", "\\n")
			if len(name) > 140 {
				name = name[:140] + "..."
			}
			t.Logf("#%d %s name=%q class=%q aid=%q rect=%+v", i, e.Type, name, e.ClassName, e.AutomationID, e.Rect)
		case "button":
			if e.Name != "" && len(e.Name) < 40 && (strings.Contains(strings.ToLower(e.Name), "close") || strings.Contains(strings.ToLower(e.Name), "search") || strings.Contains(strings.ToLower(e.Name), "back") || strings.Contains(strings.ToLower(e.Name), "clear")) {
				t.Logf("#%d button name=%q class=%q rect=%+v", i, e.Name, e.ClassName, e.Rect)
			}
		}
	}
}
