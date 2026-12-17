//go:build windows

package uia

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestProbeGoHome(t *testing.T) {
	c := NewClient()
	snap, err := c.Snapshot(398726)
	if err != nil {
		t.Fatal(err)
	}
	idx := -1
	for i, e := range snap.Elements {
		if e.AutomationID == "home" {
			idx = i
			t.Logf("#%d %s %q class=%q", i, e.Type, e.Name, e.ClassName)
			break
		}
	}
	if idx < 0 {
		t.Fatal("home not found")
	}
	if err := c.Select(snap.Token, idx); err != nil {
		t.Logf("select err=%v", err)
	}
	time.Sleep(1200 * time.Millisecond)
	snap2, _ := c.Snapshot(398726)
	t.Logf("after select: count=%d title-ish/buttons:", len(snap2.Elements))
	for i, e := range snap2.Elements {
		if i == 0 || e.AutomationID == "home" || e.Type == "tree" || (e.Type == "button" && e.Name == "Back in history") {
			t.Logf("  #%d %s %q aid=%q", i, e.Type, e.Name, e.AutomationID)
		}
	}
	// If still search, try invoke instead.
	stillSearch := strings.HasPrefix(snap2.Elements[0].Name, "Search")
	if stillSearch {
		idx2 := -1
		for i, e := range snap2.Elements {
			if e.AutomationID == "home" {
				idx2 = i
				break
			}
		}
		if idx2 >= 0 {
			if err := c.Invoke(snap2.Token, idx2); err != nil {
				t.Logf("invoke err=%v", err)
			}
			time.Sleep(1200 * time.Millisecond)
			snap2, _ = c.Snapshot(398726)
			t.Logf("after invoke: count=%d first=%q", len(snap2.Elements), snap2.Elements[0].Name)
		}
	}
	// Now dump raw sidebar if present
	var b strings.Builder
	for i, e := range snap2.Elements {
		if e.Type == "treeitem" {
			names := []string{}
			raw, _ := c.RawDescendants(snap2.Token, i, 30)
			for _, r := range raw {
				if r.Name != "" || r.ClassName != "" || r.AutomationID != "" {
					names = append(names, r.Type+"|"+strings.ReplaceAll(r.Name, "\n", "\\n")+"|"+r.ClassName+"|"+r.AutomationID)
				}
			}
			b.WriteString("#" + itoa(i) + " aid=" + e.AutomationID + " name=" + e.Name + " class=" + e.ClassName + " rect=" + rectStr(e.Rect) + "\n")
			for _, n := range names {
				b.WriteString("    raw: " + n + "\n")
			}
		}
	}
	os.WriteFile(os.Getenv("TEMP")+"\\goui_raw_sidebar.txt", []byte(b.String()), 0644)
	t.Logf("wrote %d bytes", b.Len())
}
