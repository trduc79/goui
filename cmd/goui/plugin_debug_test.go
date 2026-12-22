//go:build windows

package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"goui/internal/plugin"
	"goui/internal/rdpbridge"
)

func TestStartPluginDebugLogsInventoryAndCalls(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	prev := rdpbridge.Logf
	rdpbridge.Logf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, fmt.Sprintf(format, args...))
	}
	plugin.Stats.Reset()
	t.Cleanup(func() { rdpbridge.Logf = prev; plugin.Stats.OnCall = nil; plugin.Stats.Reset() })
	logged := func() string { mu.Lock(); defer mu.Unlock(); return strings.Join(lines, "\n") }

	ctx, cancel := context.WithCancel(context.Background())
	startPluginDebug(ctx)

	// One inventory line per loaded plugin (the built-in ones at least).
	if got := logged(); !strings.Contains(got, "plugin edge: ") {
		t.Errorf("no inventory line for edge in:\n%s", got)
	}

	plugin.Stats.Record(plugin.CallStat{Plugin: "edge", Command: "status", Duration: 120 * time.Millisecond, OutBytes: 300})
	if got := logged(); !strings.Contains(got, "plugin edge status: ok 120ms") || !strings.Contains(got, "plugin totals - edge: 1 calls") {
		t.Errorf("no per-call line in:\n%s", got)
	}

	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if plugin.Stats.OnCall == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if plugin.Stats.OnCall != nil {
		t.Error("the per-call hook is still set after the context ended")
	}
}

func TestPluginInventoryNamesFileOnly(t *testing.T) {
	for _, l := range pluginInventory() {
		if strings.Contains(l, `\`) || strings.Contains(l, ":/") {
			t.Errorf("inventory line shows a path: %q", l)
		}
	}
}
