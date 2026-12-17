//go:build windows

package uia

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestProbeSlack(t *testing.T) {
	c := NewClient()
	snap, err := c.Snapshot(398726)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	t.Logf("elements: %d", len(snap.Elements))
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
		fmt.Fprintf(&dump, "%d|%s|%s|%s|%s|%s|%dx%d+%d+%d|off=%v|dis=%v|%s\n",
			i, e.Type, strings.ReplaceAll(e.Name, "\n", "\\n"), e.ClassName, e.AutomationID,
			pat, e.Rect.X, e.Rect.Y, e.Rect.Width, e.Rect.Height, e.Offscreen, e.Disabled, e.HelpText)
	}
	out := os.Getenv("TEMP") + "\\goui_uia_go_dump.txt"
	if err := os.WriteFile(out, []byte(dump.String()), 0644); err != nil {
		t.Fatal(err)
	}
	t.Logf("dump written to %s", out)
	// Sidebar tree rows.
	var treeIdx = -1
	for i, e := range snap.Elements {
		if e.Type == "tree" && e.Name == "Channels and direct messages" {
			treeIdx = i
			break
		}
	}
	if treeIdx >= 0 {
		for i := treeIdx + 1; i < len(snap.Elements); i++ {
			e := snap.Elements[i]
			if e.Type != "treeitem" {
				continue
			}
			raw, _ := c.RawDescendants(snap.Token, i, 8)
			names := []string{}
			classes := []string{}
			for _, r := range raw {
				if r.Name != "" {
					names = append(names, r.Name)
				}
				classes = append(classes, r.Type+":"+r.ClassName)
			}
			t.Logf("#%d aid=%q name=%q raw=%v classes=%v", i, e.AutomationID, e.Name, names, classes)
		}
	}
	// Summarize elements supporting Scroll.
	scroll := []string{}
	for i, e := range snap.Elements {
		if c.HasPattern(snap.Token, i, PatternScroll) {
			scroll = append(scroll, fmt.Sprintf("#%d %s %q aid=%q", i, e.Type, e.Name, e.AutomationID))
		}
	}
	t.Logf("scroll-capable elements (%d): %s", len(scroll), strings.Join(scroll, " | "))
}
