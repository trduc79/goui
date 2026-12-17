//go:build windows

package uia

import (
	"os"
	"strings"
	"testing"
)

func TestProbeCurrentDump(t *testing.T) {
	c := NewClient()
	snap, err := c.Snapshot(398726)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i, e := range snap.Elements {
		if e.Type == "list" || e.Type == "listitem" || e.Type == "combobox" || e.Type == "edit" || e.Type == "button" || e.Type == "window" || e.Type == "tree" || e.Type == "treeitem" {
			name := strings.ReplaceAll(e.Name, "\n", "\\n")
			if len(name) > 120 {
				name = name[:120] + "..."
			}
			b.WriteString(itoa(i) + "|" + e.Type + "|" + name + "|" + e.ClassName + "|" + e.AutomationID + "|" + rectStr(e.Rect) + "\n")
		}
	}
	os.WriteFile(os.Getenv("TEMP")+"\\goui_current_dump.txt", []byte(b.String()), 0644)
	t.Logf("elements=%d bytes=%d", len(snap.Elements), b.Len())
}
