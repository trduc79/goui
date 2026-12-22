package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeCleanFile(t *testing.T, path string, age time.Duration, now time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	mt := now.Add(-age)
	if err := os.Chtimes(path, mt, mt); err != nil {
		t.Fatal(err)
	}
}

func TestCleanRulesAndSafety(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	base := t.TempDir()
	roots := cleanRoots{
		GouiHome:  filepath.Join(base, "goui-home"),
		GouiLocal: filepath.Join(base, "goui-local"),
		EdgeHome:  filepath.Join(base, "edge-home"),
		EdgeLocal: filepath.Join(base, "edge-local"),
	}
	old, fresh := 30*24*time.Hour, time.Hour
	writeCleanFile(t, filepath.Join(roots.GouiHome, "hub.log"), old, now)
	writeCleanFile(t, filepath.Join(roots.GouiHome, "hub.log.1"), old, now)
	writeCleanFile(t, filepath.Join(roots.GouiHome, "audit.jsonl"), old, now)
	writeCleanFile(t, filepath.Join(roots.GouiHome, ".env"), old, now)
	writeCleanFile(t, filepath.Join(roots.GouiLocal, "teams-snapshot.json"), old, now)
	writeCleanFile(t, filepath.Join(roots.GouiLocal, "fresh.json"), fresh, now)
	writeCleanFile(t, filepath.Join(roots.GouiLocal, "disk", "recv", "a.bin"), old, now)
	writeCleanFile(t, filepath.Join(roots.GouiLocal, "metrics", "m.json"), old, now)
	writeCleanFile(t, filepath.Join(roots.EdgeHome, "orchestrator.log"), old, now)
	writeCleanFile(t, filepath.Join(roots.EdgeHome, "cache", "c1"), old, now)
	writeCleanFile(t, filepath.Join(roots.EdgeHome, "leases", "l1"), old, now)
	writeCleanFile(t, filepath.Join(roots.EdgeHome, "profiles", "p", "Cookies"), old, now)
	writeCleanFile(t, filepath.Join(roots.EdgeHome, "profiles.json"), old, now)
	writeCleanFile(t, filepath.Join(roots.EdgeHome, "orchestrator.json"), old, now)
	writeCleanFile(t, filepath.Join(roots.EdgeLocal, "session-1.log"), old, now)
	writeCleanFile(t, filepath.Join(roots.EdgeLocal, "keepalive.log"), old, now)
	writeCleanFile(t, filepath.Join(roots.EdgeLocal, "com.edgeai.host.json"), old, now)

	// Dry run: lists but removes nothing.
	rep, err := runClean(cleanOptions{Now: now, OlderThan: 7 * 24 * time.Hour, Roots: roots})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Removed != 0 {
		t.Fatalf("dry run removed %d", rep.Removed)
	}
	if _, err := os.Stat(filepath.Join(roots.GouiHome, "hub.log")); err != nil {
		t.Fatal("dry run deleted a file")
	}

	// Apply: exactly the stale disposable files.
	rep, err = runClean(cleanOptions{Apply: true, Now: now, OlderThan: 7 * 24 * time.Hour, Roots: roots})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join(roots.GouiHome, "hub.log"),
		filepath.Join(roots.GouiHome, "hub.log.1"),
		filepath.Join(roots.GouiLocal, "teams-snapshot.json"),
		filepath.Join(roots.GouiLocal, "disk", "recv", "a.bin"),
		filepath.Join(roots.GouiLocal, "metrics", "m.json"),
		filepath.Join(roots.EdgeHome, "orchestrator.log"),
		filepath.Join(roots.EdgeHome, "cache", "c1"),
		filepath.Join(roots.EdgeHome, "leases", "l1"),
		filepath.Join(roots.EdgeLocal, "session-1.log"),
		filepath.Join(roots.EdgeLocal, "keepalive.log"),
	}
	if rep.Removed != len(want) {
		t.Fatalf("removed %d, want %d: %+v", rep.Removed, len(want), rep.Items)
	}
	for _, p := range want {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s still exists", p)
		}
	}
	keep := []string{
		filepath.Join(roots.GouiHome, "audit.jsonl"),
		filepath.Join(roots.GouiHome, ".env"),
		filepath.Join(roots.GouiLocal, "fresh.json"),
		filepath.Join(roots.EdgeHome, "profiles", "p", "Cookies"),
		filepath.Join(roots.EdgeHome, "profiles.json"),
		filepath.Join(roots.EdgeHome, "orchestrator.json"),
		filepath.Join(roots.EdgeLocal, "com.edgeai.host.json"),
	}
	for _, p := range keep {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was deleted", p)
		}
	}
}

func TestCleanWhatFilter(t *testing.T) {
	now := time.Now()
	base := t.TempDir()
	roots := cleanRoots{
		GouiHome: filepath.Join(base, "goui-home"),
		EdgeHome: filepath.Join(base, "edge-home"),
	}
	gouiLog := filepath.Join(roots.GouiHome, "hub.log")
	edgeLog := filepath.Join(roots.EdgeHome, "orchestrator.log")
	writeCleanFile(t, gouiLog, 30*24*time.Hour, now)
	writeCleanFile(t, edgeLog, 30*24*time.Hour, now)

	rep, err := runClean(cleanOptions{Apply: true, What: "goui", Now: now, Roots: roots})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Removed != 1 {
		t.Fatalf("removed %d, want 1", rep.Removed)
	}
	if _, err := os.Stat(gouiLog); !os.IsNotExist(err) {
		t.Error("goui log not removed")
	}
	if _, err := os.Stat(edgeLog); err != nil {
		t.Error("edgeai log removed by --what goui")
	}
	if _, err := runClean(cleanOptions{What: "bogus", Now: now, Roots: roots}); err == nil {
		t.Error("invalid --what accepted")
	}
}

func TestWithin(t *testing.T) {
	root := filepath.Join("C:", "data", "goui")
	if !within(root, filepath.Join(root, "a", "b")) {
		t.Error("inside rejected")
	}
	if within(root, root) {
		t.Error("root itself accepted")
	}
	if within(root, filepath.Join("C:", "data", "other")) {
		t.Error("outside accepted")
	}
	if within(root, filepath.Join(root, "..", "other")) {
		t.Error("parent escape accepted")
	}
}
