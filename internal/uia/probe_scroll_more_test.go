//go:build windows

package uia

import (
	"strings"
	"testing"
	"time"
)

func firstThreadReply(snap Snapshot) (int, Element) {
	for _, i := range threadItems(snap) {
		e := snap.Elements[i]
		if !strings.HasSuffix(e.AutomationID, "Thread_input") {
			return i, e
		}
	}
	return -1, Element{}
}

func TestProbeScrollUpMore(t *testing.T) {
	c := NewClient()
	prevAid := ""
	for iter := 0; iter < 10; iter++ {
		snap, err := c.Snapshot(398726)
		if err != nil {
			t.Fatal(err)
		}
		idx, first := firstThreadReply(snap)
		if idx < 0 {
			t.Fatal("no first reply")
		}
		t.Logf("iter %d: first #%d aid=%q rect=%+v off=%v", iter, idx, first.AutomationID, first.Rect, first.Offscreen)
		if prevAid != "" && first.AutomationID == prevAid {
			t.Logf("first item unchanged after scroll; waiting for load")
			time.Sleep(1500 * time.Millisecond)
			snap2, _ := c.Snapshot(398726)
			_, first2 := firstThreadReply(snap2)
			t.Logf("  after wait first aid=%q", first2.AutomationID)
			if first2.AutomationID == prevAid {
				break
			}
		}
		prevAid = first.AutomationID
		start := time.Now()
		if err := c.ScrollIntoView(snap.Token, idx); err != nil {
			t.Fatal(err)
		}
		t.Logf("  ScrollIntoView took %v", time.Since(start))
		time.Sleep(900 * time.Millisecond)
	}
	snap, _ := c.Snapshot(398726)
	idx, first := firstThreadReply(snap)
	t.Logf("final first #%d aid=%q name=%q", idx, first.AutomationID, truncate(first.Name, 200))
	_ = first
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
