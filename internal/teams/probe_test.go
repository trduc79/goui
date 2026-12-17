//go:build windows

package teams

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"goui/internal/uia"
	"goui/internal/w32"
)

// TestProbe dumps the live Microsoft Teams UIA tree for adapter development.
// It is skipped unless GOUITEAMS_PROBE=1 and writes to GOUITEAMS_OUT (or
// teams_probe.txt). It never takes the foreground: a minimized Teams window is
// briefly shown with SW_SHOWNOACTIVATE and minimized again afterwards.
func TestProbe(t *testing.T) {
	if os.Getenv("GOUITEAMS_PROBE") == "" {
		t.Skip("set GOUITEAMS_PROBE=1 to dump the live Teams UIA tree")
	}
	var hwnd uintptr
	w32.EnumTopLevel(func(h uintptr) bool {
		if strings.EqualFold(w32.ProcessName(w32.WindowPID(h)), "ms-teams.exe") && w32.IsWindowVisible(h) {
			hwnd = w32.RootWindow(h)
			return false
		}
		return true
	})
	if hwnd == 0 {
		t.Skip("Microsoft Teams window not found")
	}
	restore := func() {}
	if w32.IsIconic(hwnd) {
		fg := w32.RootWindow(w32.GetForegroundWindow())
		w32.ShowWindow(hwnd, w32.SW_SHOWNOACTIVATE)
		time.Sleep(700 * time.Millisecond)
		restore = func() {
			w32.ShowWindow(hwnd, w32.SW_SHOWMIN)
			if fg != 0 && w32.RootWindow(w32.GetForegroundWindow()) == w32.RootWindow(hwnd) {
				_ = w32.EnsureForeground(fg, time.Second)
			}
		}
	}
	defer restore()

	c := uia.NewClient()
	defer c.Close()
	snap, err := c.Snapshot(hwnd)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	out := os.Getenv("GOUITEAMS_OUT")
	if out == "" {
		out = "teams_probe.txt"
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
	if os.Getenv("GOUITEAMS_PROBE_PATTERNS") != "" {
		fmt.Fprintln(f, "---- patterns ----")
		for i, e := range snap.Elements {
			switch e.Type {
			case "treeitem", "edit", "combobox", "button", "listitem", "tabitem":
			default:
				continue
			}
			if e.Offscreen && e.Type != "edit" && e.Type != "combobox" {
				continue
			}
			inv := c.HasPattern(snap.Token, i, uia.PatternInvoke)
			selItem := c.HasPattern(snap.Token, i, uia.PatternSelectionItem)
			exp := c.HasPattern(snap.Token, i, uia.PatternExpandCollapse)
			val := c.HasPattern(snap.Token, i, uia.PatternValue)
			tog := c.HasPattern(snap.Token, i, uia.PatternToggle)
			selected := ""
			if selItem {
				selected = fmt.Sprintf(" selected=%v", c.IsSelected(snap.Token, i))
			}
			value := ""
			if val {
				if v, err := c.Value(snap.Token, i); err == nil {
					value = fmt.Sprintf(" value=%q", v)
				}
			}
			fmt.Fprintf(f, "%4d %-10s %q invoke=%v selitem=%v%s expand=%v value=%v%s toggle=%v\n",
				i, e.Type, e.Name, inv, selItem, selected, exp, val, value, tog)
		}
	}
	if action := os.Getenv("GOUITEAMS_PROBE_ACTION"); action != "" {
		fmt.Fprintln(f, "---- action ----")
		headerName := func(s uia.Snapshot) string {
			for i, e := range s.Elements {
				if e.Type == "group" && strings.HasPrefix(e.AutomationID, "chat-header-") {
					for j := i + 1; j < len(s.Elements) && j < i+8; j++ {
						if s.Elements[j].Type == "text" && strings.TrimSpace(s.Elements[j].Name) != "" {
							return s.Elements[j].Name
						}
					}
				}
			}
			return ""
		}
		before := headerName(snap)
		fmt.Fprintf(f, "header before: %q\n", before)
		want := before
		if strings.HasPrefix(action, "select:") {
			want = strings.TrimPrefix(action, "select:")
		}
		target := -1
		for i, e := range snap.Elements {
			if e.Type == "treeitem" && strings.Contains(e.Name, want) {
				target = i
				break
			}
		}
		fmt.Fprintf(f, "target for %q: %d\n", want, target)
		if target >= 0 {
			fmt.Fprintf(f, "select err: %v\n", c.Select(snap.Token, target))
			time.Sleep(1200 * time.Millisecond)
			if snap2, serr := c.Snapshot(hwnd); serr == nil {
				fmt.Fprintf(f, "header after: %q\n", headerName(snap2))
			}
		}
	}
	t.Logf("wrote %d elements to %s", len(snap.Elements), out)
}
