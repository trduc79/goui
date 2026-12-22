package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"goui/internal/shellx"
)

func TestRunRadarWatchStartsAndStops(t *testing.T) {
	dir := t.TempDir()
	radarJSON := filepath.Join(dir, "radar.json")
	if err := os.WriteFile(radarJSON, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := shellx.New(shellx.Config{Families: []string{"az"}, Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	// An already-cancelled context: the watch is built, then the loop stops.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := runRadarWatch(ctx, s, radarJSON, filepath.Join(dir, "events.jsonl"), time.Hour, make(chan shellx.RadarControl)); err != nil {
		t.Errorf("runRadarWatch = %v", err)
	}
	// A bad schedule is an error, not a silent watch.
	if err := os.WriteFile(radarJSON, []byte(`{"while_locked":"maybe"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runRadarWatch(context.Background(), s, radarJSON, filepath.Join(dir, "e2.jsonl"), time.Hour, nil); err == nil {
		t.Error("a bad radar.json was accepted")
	}
}
