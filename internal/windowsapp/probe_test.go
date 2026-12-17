//go:build windows

package windowsapp

import (
	"fmt"
	"os"
	"testing"

	"goui/internal/uia"
	"goui/internal/w32"
)

// TestProbe dumps the live Windows App UIA tree for adapter development.
// It is skipped unless GOUIWINAPP_PROBE=1 and writes to GOUIWINAPP_OUT (or
// windowsapp_probe.txt). It is read-only.
func TestProbe(t *testing.T) {
	if os.Getenv("GOUIWINAPP_PROBE") == "" {
		t.Skip("set GOUIWINAPP_PROBE=1 to dump the live Windows App UIA tree")
	}
	hwnd, err := FindWindow(0)
	if v := os.Getenv("GOUIWINAPP_PROBE_HWND"); v != "" {
		var h uint64
		if _, scanErr := fmt.Sscanf(v, "%d", &h); scanErr == nil && h != 0 {
			hwnd, err = uintptr(h), nil
		}
	}
	if err != nil {
		t.Skip(err)
	}
	c := uia.NewClient()
	defer c.Close()
	snap, err := c.Snapshot(hwnd)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	out := os.Getenv("GOUIWINAPP_OUT")
	if out == "" {
		out = "windowsapp_probe.txt"
	}
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fmt.Fprintf(f, "hwnd=%#x title=%q elements=%d\n", hwnd, w32.WindowCaption(hwnd), len(snap.Elements))
	for i, e := range snap.Elements {
		fmt.Fprintf(f, "%4d type=%-12s name=%q class=%q aid=%q rect=%d,%d %dx%d offscreen=%v disabled=%v\n",
			i, e.Type, e.Name, e.ClassName, e.AutomationID,
			e.Rect.X, e.Rect.Y, e.Rect.Width, e.Rect.Height, e.Offscreen, e.Disabled)
	}
	if os.Getenv("GOUIWINAPP_PROBE_PATTERNS") != "" {
		fmt.Fprintln(f, "---- patterns ----")
		for i, e := range snap.Elements {
			switch e.Type {
			case "button", "group", "edit", "text", "listitem":
			default:
				continue
			}
			if e.Offscreen && e.Type != "edit" {
				continue
			}
			inv := c.HasPattern(snap.Token, i, uia.PatternInvoke)
			selItem := c.HasPattern(snap.Token, i, uia.PatternSelectionItem)
			exp := c.HasPattern(snap.Token, i, uia.PatternExpandCollapse)
			val := c.HasPattern(snap.Token, i, uia.PatternValue)
			scr := c.HasPattern(snap.Token, i, uia.PatternScrollItem)
			if !inv && !selItem && !exp && !val && !scr {
				continue
			}
			fmt.Fprintf(f, "%4d %-10s %q invoke=%v selitem=%v expand=%v value=%v scrollitem=%v\n",
				i, e.Type, e.Name, inv, selItem, exp, val, scr)
		}
	}
	t.Logf("wrote %d elements to %s", len(snap.Elements), out)
}
