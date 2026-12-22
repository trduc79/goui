package radar

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadProbes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "probes.json")
	good := `{"probes":[
	 {"id":"raw-orders","ds":"blob:lake/raw/orders/","kind":"blob","target":"lake-raw",
	  "prefix":"orders/{yyyy}/{MM}/{dd}/","match":"orders_{yyyy}{MM}{dd}_{n}.json","time":"blob.metrics","fallback":"blob.last_modified",
	  "complete":{"marker":"_SUCCESS"},"period":"path"},
	 {"id":"gold","ds":"delta:main.gold.sales","kind":"delta","target":"prod","table":"main.gold.sales",
	  "time":"delta.commit","cross":"dbx.task.end"}
	]}`
	if err := os.WriteFile(path, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	targets := map[string]bool{"lake-raw": true, "prod": true}
	pf, err := LoadProbes(path, targets)
	if err != nil {
		t.Fatal(err)
	}
	if len(pf.Probes) != 2 || len(pf.For("delta:main.gold.sales")) != 1 {
		t.Errorf("probes = %+v", pf.Probes)
	}
	if p, ok := pf.ByID("raw-orders"); !ok || !p.MatchName("orders_20261221_0500.json") || p.MatchName("notes.txt") {
		t.Errorf("match = %+v, %v", p, ok)
	}
	// Every bad field is refused, and an unknown target or kind is fatal.
	for _, bad := range []string{
		`{"probes":[{"id":"x","ds":"d","kind":"blob","target":"nope","time":"fs.arrived"}]}`,
		`{"probes":[{"id":"x","ds":"d","kind":"magic","target":"prod","time":"fs.arrived"}]}`,
		`{"probes":[{"id":"x","ds":"d","kind":"blob","target":"prod","time":"whenever"}]}`,
		`{"probes":[{"id":"x","ds":"d","kind":"blob","target":"prod","time":"fs.arrived","complete":{"stable":"soon"}}]}`,
		`{"probes":[{"id":"x","ds":"d","kind":"blob","target":"prod","time":"fs.arrived"},{"id":"x","ds":"d","kind":"blob","target":"prod","time":"fs.arrived"}]}`,
	} {
		os.WriteFile(path, []byte(bad), 0o600)
		if _, err := LoadProbes(path, targets); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestFeedsCursors(t *testing.T) {
	f := NewFeeds()
	t0 := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	if !f.Due("adf", 5*time.Minute, t0) {
		t.Error("a new feed is not due")
	}
	f.Advance("adf", "cur1", t0)
	if cur, _, ok := f.Cursor("adf"); !ok || cur != "cur1" {
		t.Errorf("cursor = %q %v", cur, ok)
	}
	if f.Due("adf", 5*time.Minute, t0.Add(time.Minute)) {
		t.Error("due too early")
	}
	// An empty cursor keeps the old one, and an older time cannot rewind.
	f.Advance("adf", "", t0.Add(-time.Hour))
	if cur, at, _ := f.Cursor("adf"); cur != "cur1" || !at.Equal(t0) {
		t.Errorf("after a replayed record = %q %v", cur, at)
	}
	if !f.Due("adf", 5*time.Minute, t0.Add(5*time.Minute)) {
		t.Error("not due after 5m")
	}
}
