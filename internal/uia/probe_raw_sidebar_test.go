//go:build windows

package uia

import (
	"os"
	"strings"
	"testing"
	"time"
)

func rectStr(r Rect) string {
	return strings.Join([]string{itoa(int(r.X)), itoa(int(r.Y)), itoa(int(r.Width)), itoa(int(r.Height))}, ",")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func TestProbeClearSearchRawSidebar(t *testing.T) {
	c := NewClient()
	snap, err := c.Snapshot(398726)
	if err != nil {
		t.Fatal(err)
	}
	idx := -1
	for i, e := range snap.Elements {
		if e.Type == "button" && e.Name == "Clear search" {
			idx = i
			t.Logf("found button #%d %q class=%q", i, e.Name, e.ClassName)
			break
		}
	}
	if idx >= 0 {
		if err := c.Invoke(snap.Token, idx); err != nil {
			t.Logf("invoke err: %v", err)
		}
		time.Sleep(1500 * time.Millisecond)
	}
	snap2, err := c.Snapshot(398726)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("count=%d first=%q", len(snap2.Elements), snap2.Elements[0].Name)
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
