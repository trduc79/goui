package rdpbridge

import (
	"bufio"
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

// An unchanged record is still rewritten now and then, so a reader can tell a
// running but idle side from one that stopped.
func TestRecorderHeartbeat(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)

	oldLogf := Logf
	defer func() { Logf = oldLogf }()
	Logf = func(string, ...any) {}

	oldTick, oldBeat := recordTick, heartbeatEvery
	recordTick, heartbeatEvery = 5*time.Millisecond, 15*time.Millisecond
	defer func() { recordTick, heartbeatEvery = oldTick, oldBeat }()

	Stats.Reset()
	rec, err := StartRecorder("heartbeat")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	rec.Stop()

	f, err := os.Open(filepath.Join(MetricsDir(), "heartbeat.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	n := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if strings.Contains(sc.Text(), `"k":"metrics"`) {
			n++
		}
	}
	if n < 2 {
		t.Fatalf("metrics events = %d, want the heartbeat to rewrite the record", n)
	}
}
