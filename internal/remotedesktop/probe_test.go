//go:build windows

package remotedesktop

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"goui/internal/uia"
	"goui/internal/w32"
)

// TestProbe dumps every top-level window owned by mstsc.exe with its class,
// title and UI Automation tree. Read-only; skipped unless
// GOUIRDP_PROBE=1. Output goes to GOUIRDP_OUT (default rdp_probe.txt).
func TestProbe(t *testing.T) {
	if os.Getenv("GOUIRDP_PROBE") == "" {
		t.Skip("set GOUIRDP_PROBE=1 to dump live mstsc.exe UIA trees")
	}
	out := os.Getenv("GOUIRDP_OUT")
	if out == "" {
		out = "rdp_probe.txt"
	}
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	c := uia.NewClient()
	defer c.Close()
	w32.EnumTopLevel(func(h uintptr) bool {
		exe := strings.ToLower(w32.ProcessName(w32.WindowPID(h)))
		if exe != "mstsc.exe" && exe != "msrdc.exe" {
			return true
		}
		fmt.Fprintf(f, "==== hwnd=%#x exe=%s class=%q title=%q visible=%v\n",
			h, exe, w32.ClassName(h), w32.WindowCaption(h), w32.IsWindowVisible(h))
		snap, err := c.Snapshot(h)
		if err != nil {
			fmt.Fprintf(f, "snapshot error: %v\n", err)
			return true
		}
		for i, e := range snap.Elements {
			fmt.Fprintf(f, "%4d type=%-12s name=%q class=%q aid=%q offscreen=%v disabled=%v\n",
				i, e.Type, e.Name, e.ClassName, e.AutomationID, e.Offscreen, e.Disabled)
		}
		if strings.HasPrefix(w32.ClassName(h), "#32770") {
			w32.EnumChildren(h, func(ch uintptr) bool {
				par := w32.ParentWindow(ch)
				fmt.Fprintf(f, "     child hwnd=%#x id=%d class=%q text=%q visible=%v parent=%#x parentIsMain=%v parentClass=%q\n",
					ch, w32.ControlID(ch), w32.ClassName(ch), w32.TextMessage(ch, 200), w32.IsWindowVisible(ch),
					par, par == h, w32.ClassName(par))
				return true
			})
		}
		return true
	})
}
