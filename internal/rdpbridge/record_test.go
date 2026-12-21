package rdpbridge

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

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
