package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goui/internal/jobs"
	"goui/internal/jobstore"
	"goui/internal/plugin"
	"goui/internal/portal"
	"goui/internal/rdpbridge"
)

func TestPortalAlerts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "metrics")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	store := jobstore.New(filepath.Join(home, "jobs"))
	if as := portalAlerts(store, dir, "hub running"); len(as) != 0 {
		t.Fatalf("alerts = %+v", as)
	}

	// A failed job from the last few minutes is an error.
	if err := store.Append(jobstore.Record{ID: 4, Name: "slack read", State: jobs.Failed, Error: "window not found", Finished: time.Now()}); err != nil {
		t.Fatal(err)
	}
	as := portalAlerts(store, dir, "hub running")
	if len(as) != 1 || as[0].Level != "error" || !strings.Contains(as[0].Text, "window not found") {
		t.Fatalf("alerts = %+v", as)
	}

	// An old failure is not worth a banner any more.
	old := jobstore.New(filepath.Join(home, "old"))
	if err := old.Append(jobstore.Record{ID: 5, Name: "old", State: jobs.Failed, Error: "x", Finished: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if as := portalAlerts(old, dir, "hub running"); len(as) != 0 {
		t.Fatalf("old failure alerts = %+v", as)
	}

	// A hub that is not running is a warning.
	if as := portalAlerts(old, dir, "hub not running"); len(as) != 1 || as[0].Level != "warn" {
		t.Fatalf("hub alerts = %+v", as)
	}

	// A metrics record that stopped updating is a warning.
	rec := filepath.Join(dir, "host.jsonl")
	if err := os.WriteFile(rec, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(rec, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	as = portalAlerts(old, dir, "hub running")
	if len(as) != 1 || as[0].Level != "warn" || !strings.Contains(as[0].Text, "host metrics") {
		t.Fatalf("stale alerts = %+v", as)
	}
}

// The disk view reads the collector's folder: with nothing received it reports
// no error and an empty list.
func TestPortalDiskEmpty(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("LOCALAPPDATA", home)
	t.Setenv("GOUI_DISK_DIR", "")
	t.Setenv("GOUI_LINK_KEY", strings.Repeat("ab", 32))
	d := portalDisk()
	if d.Error != "" {
		t.Fatalf("disk: %s", d.Error)
	}
	if d.Items == nil || len(d.Items) != 0 {
		t.Fatalf("items = %+v", d.Items)
	}
}

// The portal's plugin views read the registry and the blocklist: a hub-less
// plugin is never reported as a running hub, and a toggle persists.
func TestPortalPluginViews(t *testing.T) {
	t.Setenv("GOUI_PLUGIN_BLOCKLIST", filepath.Join(t.TempDir(), "disabled.json"))
	ps := portalPlugins()
	if len(ps) == 0 {
		t.Fatal("no plugins loaded")
	}
	for _, p := range ps {
		if p.Disabled {
			t.Fatalf("%s is disabled before any toggle", p.Name)
		}
	}
	var found bool
	for _, c := range portalPluginChecks() {
		if c.Name == "godisktalk" {
			found = true
			if c.HubRunning {
				t.Fatalf("godisktalk has no hub but reports one: %+v", c)
			}
		}
	}
	if !found {
		t.Fatal("godisktalk missing from the checks")
	}
	if err := portalPluginSet("edge", false); err != nil {
		t.Fatal(err)
	}
	if disabled, _ := plugin.LoadBlocklist(); !disabled["edge"] {
		t.Fatal("edge was not added to the blocklist")
	}
	if err := portalPluginSet("edge", true); err != nil {
		t.Fatal(err)
	}
	if disabled, _ := plugin.LoadBlocklist(); disabled["edge"] {
		t.Fatal("edge is still disabled")
	}
	if err := portalPluginSet("nope", false); !errors.Is(err, portal.ErrNotFound) {
		t.Fatalf("unknown plugin = %v", err)
	}
}

// A side's record (log lines and metrics) is written under the home folder and
// read back by the dashboard, with the latest snapshot and the logs.
func TestDashboardReadsRecord(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	rdpbridge.Stats.Reset()

	oldLogf := rdpbridge.Logf
	defer func() { rdpbridge.Logf = oldLogf }()
	rdpbridge.Logf = func(string, ...any) {}

	rec, err := rdpbridge.StartRecorder("host")
	if err != nil {
		t.Fatal(err)
	}
	rdpbridge.Stats.Add("call.send", 1200*time.Millisecond)
	// Large enough that typing dominates the run even on a slow machine (the
	// hint needs type.send over 35% of the elapsed time).
	rdpbridge.Stats.Add("type.send", 30*time.Second)
	rdpbridge.Stats.Inc("type.chars", 100)
	rdpbridge.Logf("host: hello %d", 1)
	// The hint needs a non-zero elapsed time, and Windows' clock can read 0
	// for a run this fast.
	time.Sleep(20 * time.Millisecond)
	rec.Stop()

	srcs := dashState(rdpbridge.MetricsDir())
	if len(srcs) != 1 || srcs[0].Name != "host" {
		t.Fatalf("sources = %+v", srcs)
	}
	s := srcs[0]
	if s.Snapshot == nil || s.Snapshot.Phases["call.send"].N != 1 || s.Snapshot.Counts["type.chars"] != 100 {
		t.Fatalf("snapshot = %+v", s.Snapshot)
	}
	if len(s.Logs) != 1 || s.Logs[0].Msg != "host: hello 1" {
		t.Fatalf("logs = %+v", s.Logs)
	}
	if len(s.Snapshot.Hints) == 0 {
		t.Fatal("expected a hint: typing input is most of the send time")
	}
}
