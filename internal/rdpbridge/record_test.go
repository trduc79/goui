package rdpbridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The recorder writes only when the state changed: a disk-only change is
// written, and a map's changing order is not mistaken for a change.
func TestRecorderDedupe(t *testing.T) {
	m := NewMetrics()
	p := filepath.Join(t.TempDir(), "rec.jsonl")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r := &Recorder{f: f}
	lines := func() int {
		b, _ := os.ReadFile(p)
		return strings.Count(string(b), "\n")
	}
	r.snapshotOf(m, false)
	first := lines()
	if first != 1 {
		t.Fatalf("the first snapshot wrote %d lines", first)
	}
	for i := 0; i < 30; i++ {
		r.snapshotOf(m, false)
	}
	if n := lines(); n != first {
		t.Errorf("an unchanged state was written %d more times", n-first)
	}
	// Several phases: ranging over their map gives a new order each time.
	m.Add("a", time.Second)
	m.Add("b", time.Second)
	m.Add("c", time.Second)
	for i := 0; i < 30; i++ {
		r.snapshotOf(m, false)
	}
	if n := lines(); n != first+1 {
		t.Errorf("the phase change wrote %d lines, want 1", n-first)
	}
	// A change only in the disk state is written once.
	m.SetDisk(DiskInfo{State: "slow"})
	for i := 0; i < 30; i++ {
		r.snapshotOf(m, false)
	}
	if n := lines(); n != first+2 {
		t.Errorf("the disk change wrote %d lines, want 1", n-first-1)
	}
}
