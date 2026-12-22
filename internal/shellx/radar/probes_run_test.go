package radar

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakeProber stands in for a kind the helper cannot read in a test.
type fakeProber struct {
	calls int
	obs   []Observation
}

func (f *fakeProber) Probe(ctx context.Context, p Probe, t Target, period string) ([]Observation, error) {
	f.calls++
	return f.obs, nil
}

func TestFsProbeAndRun(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "drops")
	if err := os.MkdirAll(filepath.Join(root, "orders"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2026, 12, 20, 5, 0, 0, 0, time.UTC)
	for name, size := range map[string]int{"orders_20261220_1.csv": 10, "orders_20261220_2.csv": 20, "notes.txt": 5} {
		p := filepath.Join(root, "orders", name)
		if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	marker := filepath.Join(root, "orders", "orders_20261220_2.csv.done")
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	pf := &ProbeFile{Probes: []Probe{{
		ID: "orders", DS: "blob:lake/raw/orders/", Kind: "fs", Target: "drops-orders",
		Prefix: "orders", Match: "orders_{yyyy}{MM}{dd}_{n}.csv", Time: "fs.arrived",
		Complete: Complete{Marker: "{name}.done"},
	}}}
	targets := Targets{"drops-orders": {Alias: "drops-orders", Kind: "fs", Root: root}}
	obs, err := RunProbes(context.Background(), pf, "blob:lake/raw/orders/", targets, map[string]Prober{"fs": FsProbe{}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(obs) != 2 {
		t.Fatalf("observations = %+v", obs)
	}
	// The arrival time is max(creation, write): a file whose write time was
	// set back still arrived now (Windows), and is never earlier than old.
	if obs[0].T.Before(old) {
		t.Errorf("first = %+v (time is before the write time)", obs[0])
	}
	// Only the file with the marker is complete.
	complete := make(map[string]bool, len(obs))
	for _, o := range obs {
		complete[o.Key] = o.Complete
	}
	if complete["orders/orders_20261220_1.csv"] || !complete["orders/orders_20261220_2.csv"] {
		t.Errorf("completeness: %+v", obs)
	}

	// A target that is not allowed is refused before any prober runs.
	fake := &fakeProber{obs: []Observation{{Key: "x"}}}
	if _, err := RunProbes(context.Background(), pf, "blob:lake/raw/orders/", Targets{}, map[string]Prober{"fs": fake}, ""); err == nil || fake.calls != 0 {
		t.Errorf("not refused: %v, calls %d", err, fake.calls)
	}
	// A configured kind with no prober cannot quietly produce no evidence.
	if _, err := RunProbes(context.Background(), pf, "blob:lake/raw/orders/", targets, map[string]Prober{}, ""); err == nil {
		t.Error("missing prober was ignored")
	}
}
