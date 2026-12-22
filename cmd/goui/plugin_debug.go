//go:build windows

package main

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"goui/internal/plugin"
	"goui/internal/rdpbridge"
)

// pluginDebugEvery is how often the helper repeats the plugin totals in the log
// while plugin calls are happening.
const pluginDebugEvery = time.Minute

// startPluginDebug makes `goui helper serve -debug` report plugin metrics: what
// each plugin is (program found, hub up) when the helper starts, a line after
// every plugin call followed by that plugin's totals, and the totals of every
// plugin once a minute while calls are happening.
// It writes through rdpbridge.Logf, so the lines also reach the billboard's
// debug area, and it stops when ctx ends. Only plugin and command names are
// logged, never arguments or error text.
func startPluginDebug(ctx context.Context) {
	for _, line := range pluginInventory() {
		rdpbridge.Logf("%s", line)
	}
	plugin.Stats.SetOnCall(func(c plugin.CallStat, total plugin.PluginStat) {
		rdpbridge.Logf("%s", plugin.FormatCall(c))
		rdpbridge.Logf("plugin totals - %s", plugin.FormatTotal(total))
	})
	go func() {
		t := time.NewTicker(pluginDebugEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				plugin.Stats.SetOnCall(nil)
				return
			case <-t.C:
				if stats, ok := plugin.Stats.TakeChanged(); ok {
					for _, p := range stats {
						rdpbridge.Logf("plugin totals - %s", plugin.FormatTotal(p))
					}
				}
			}
		}
	}()
}

// pluginInventory is one line per plugin: whether its program is found on this
// machine and whether its hub is running. Only the program's file name is shown.
func pluginInventory() []string {
	reg := registry()
	var lines []string
	for _, name := range reg.Names() {
		m, err := reg.Get(name)
		if err != nil {
			continue
		}
		line := fmt.Sprintf("plugin %s: ", name)
		exe, err := m.FindExe(pluginExe[name])
		if err != nil {
			lines = append(lines, line+"program not found")
			continue
		}
		line += filepath.Base(exe) + " found"
		if m.Hub != nil {
			if port, ok := m.Alive(); ok {
				line += fmt.Sprintf(", hub up on port %d", port)
			} else {
				line += ", hub not running"
			}
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		lines = append(lines, "plugin: none loaded")
	}
	return lines
}
