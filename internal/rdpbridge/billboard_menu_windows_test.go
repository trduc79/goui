//go:build windows

package rdpbridge

import (
	"sync/atomic"
	"testing"
	"time"
)

// TestBillboardMenu drives the menu button through click(): the first click opens
// the row, an item runs and closes it, and a click elsewhere closes it.
func TestBillboardMenu(t *testing.T) {
	if testing.Short() {
		t.Skip("needs a desktop")
	}
	w, h := BoardSize(216, 0)
	bb, err := NewBillboard("goui-menu-test", 40, 40, w, h+ButtonBarHeight)
	if err != nil {
		t.Skipf("no desktop: %v", err)
	}
	defer bb.Close()
	var all, one atomic.Int32
	bb.SetButtons(func() {}, func() {})
	bb.SetMenuButton("Restart plugins", []MenuItem{
		{Label: "All", Run: func() { all.Add(1) }},
		{Label: "edge", Run: func() { one.Add(1) }},
	})
	center := func(r rectStruct) (int32, int32) { return (r.left + r.right) / 2, (r.top + r.bottom) / 2 }
	isOpen := func() bool { bb.mu.Lock(); defer bb.mu.Unlock(); return bb.menuOpen }

	x, y := center(bb.menuButtonRect())
	bb.click(x, y)
	if !isOpen() {
		t.Fatal("menu did not open")
	}
	x, y = center(bb.menuItemRect(1))
	bb.click(x, y)
	if isOpen() {
		t.Error("menu stayed open after choosing an item")
	}
	for i := 0; i < 20 && one.Load() == 0; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if one.Load() != 1 || all.Load() != 0 {
		t.Errorf("wrong item ran: edge=%d all=%d", one.Load(), all.Load())
	}
	x, y = center(bb.menuButtonRect())
	bb.click(x, y)     // open again
	bb.click(100, 100) // somewhere else
	if isOpen() {
		t.Error("menu stayed open after a click elsewhere")
	}
}
