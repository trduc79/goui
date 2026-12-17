//go:build windows

package storageexplorer

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"goui/internal/uia"
	"goui/internal/w32"
)

// TestProbe dumps the live Azure Storage Explorer UIA tree for adapter
// development. It is skipped unless GOUIASE_PROBE=1 and writes to GOUIASE_OUT
// (or storageexplorer_probe.txt). It is read-only.
func TestProbe(t *testing.T) {
	if os.Getenv("GOUIASE_PROBE") == "" {
		t.Skip("set GOUIASE_PROBE=1 to dump the live Azure Storage Explorer UIA tree")
	}
	hwnd, err := FindWindow(0)
	if err != nil {
		t.Skip(err)
	}
	c := uia.NewClient()
	defer c.Close()
	snap, err := c.Snapshot(hwnd)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	out := os.Getenv("GOUIASE_OUT")
	if out == "" {
		out = "storageexplorer_probe.txt"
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
	if os.Getenv("GOUIASE_PROBE_PATTERNS") != "" {
		fmt.Fprintln(f, "---- patterns ----")
		for i, e := range snap.Elements {
			switch e.Type {
			case "treeitem", "group", "button", "edit", "combobox", "tabitem", dataItemType:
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
			if !inv && !selItem && !exp && !val {
				continue
			}
			selected := ""
			if selItem {
				selected = fmt.Sprintf(" selected=%v", c.IsSelected(snap.Token, i))
			}
			value := ""
			if val && (e.Type == "edit" || strings.HasPrefix(e.AutomationID, "property-label-")) {
				if v, err := c.Value(snap.Token, i); err == nil {
					if len(v) > 80 {
						v = v[:80] + "..."
					}
					value = fmt.Sprintf(" value=%q", v)
				}
			}
			fmt.Fprintf(f, "%4d %-10s %q aid=%q invoke=%v selitem=%v%s expand=%v value=%v%s\n",
				i, e.Type, e.Name, e.AutomationID, inv, selItem, selected, exp, val, value)
		}
	}
	t.Logf("wrote %d elements to %s", len(snap.Elements), out)
	if v := os.Getenv("GOUIASE_PROBE_INVOKE"); v != "" {
		var idx int
		if _, err := fmt.Sscanf(v, "%d", &idx); err == nil && idx >= 0 && idx < len(snap.Elements) {
			fmt.Fprintf(f, "---- invoke %d: %q ----\n", idx, snap.Elements[idx].Name)
			fmt.Fprintf(f, "invoke err: %v\n", c.Invoke(snap.Token, idx))
			time.Sleep(700 * time.Millisecond)
			if snap2, err := c.Snapshot(hwnd); err == nil {
				fmt.Fprintf(f, "---- after invoke (%d elements) ----\n", len(snap2.Elements))
				for i, e := range snap2.Elements {
					fmt.Fprintf(f, "%4d type=%-12s name=%q class=%q aid=%q rect=%d,%d %dx%d offscreen=%v\n",
						i, e.Type, e.Name, e.ClassName, e.AutomationID,
						e.Rect.X, e.Rect.Y, e.Rect.Width, e.Rect.Height, e.Offscreen)
				}
			}
		}
	}
	if v := os.Getenv("GOUIASE_PROBE_SCROLL"); v != "" {
		var idx int
		if _, err := fmt.Sscanf(v, "%d", &idx); err == nil && idx >= 0 && idx < len(snap.Elements) {
			fmt.Fprintf(f, "---- scroll %d: %q ----\n", idx, snap.Elements[idx].Name)
			fmt.Fprintf(f, "scroll err: %v\n", c.ScrollIntoView(snap.Token, idx))
			time.Sleep(700 * time.Millisecond)
			if snap2, err := c.Snapshot(hwnd); err == nil {
				fmt.Fprintf(f, "---- after scroll (%d elements) ----\n", len(snap2.Elements))
				for i, e := range snap2.Elements {
					if e.Offscreen {
						continue
					}
					fmt.Fprintf(f, "%4d type=%-12s name=%q class=%q aid=%q rect=%d,%d %dx%d\n",
						i, e.Type, e.Name, e.ClassName, e.AutomationID,
						e.Rect.X, e.Rect.Y, e.Rect.Width, e.Rect.Height)
				}
			}
		}
	}
	if v := os.Getenv("GOUIASE_PROBE_SELECT"); v != "" {
		var idx int
		if _, err := fmt.Sscanf(v, "%d", &idx); err == nil && idx >= 0 && idx < len(snap.Elements) {
			fmt.Fprintf(f, "---- select %d: %q ----\n", idx, snap.Elements[idx].Name)
			fmt.Fprintf(f, "select err: %v\n", c.Select(snap.Token, idx))
			time.Sleep(900 * time.Millisecond)
			if snap2, err := c.Snapshot(hwnd); err == nil {
				fmt.Fprintf(f, "---- after select (%d elements) ----\n", len(snap2.Elements))
				for i, e := range snap2.Elements {
					if e.Offscreen {
						continue
					}
					fmt.Fprintf(f, "%4d type=%-12s name=%q class=%q aid=%q rect=%d,%d %dx%d\n",
						i, e.Type, e.Name, e.ClassName, e.AutomationID,
						e.Rect.X, e.Rect.Y, e.Rect.Width, e.Rect.Height)
				}
			}
		}
	}
}
