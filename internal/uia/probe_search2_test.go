//go:build windows

package uia

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestProbeSearchQuery(t *testing.T) {
	c := NewClient()
	snap, err := c.Snapshot(398726)
	if err != nil {
		t.Fatal(err)
	}
	idx := -1
	for i, e := range snap.Elements {
		if (e.Type == "combobox" || e.Type == "edit") && (e.Name == "Query" || e.Name == "Search") {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatal("query box not found")
	}
	if err := c.SetValue(snap.Token, idx, "lakehouse-flow#741"); err != nil {
		t.Fatalf("SetValue: %v", err)
	}
	time.Sleep(1800 * time.Millisecond)
	snap2, err := c.Snapshot(398726)
	if err != nil {
		t.Fatal(err)
	}
	out := os.Getenv("TEMP") + "\\goui_uia_search_query_dump.txt"
	dumpSnapshot(c, snap2, out)
	t.Logf("after query: count=%d dump=%s", len(snap2.Elements), out)
	for i, e := range snap2.Elements {
		if e.Type == "edit" || e.Type == "combobox" || e.Type == "list" || e.Type == "listitem" {
			val, _ := c.Value(snap2.Token, i)
			name := strings.ReplaceAll(e.Name, "\n", "\\n")
			if len(name) > 160 {
				name = name[:160] + "..."
			}
			t.Logf("#%d %s name=%q value=%q class=%q aid=%q rect=%+v", i, e.Type, name, val, e.ClassName, e.AutomationID, e.Rect)
		}
	}
}
