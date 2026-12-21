package disktalk

import (
	"os"
	"strings"
	"testing"
	"time"
)

// The bench runs on a plain folder too (the measurements are then just fast):
// every operation works through the drive worker and the folder is cleaned up.
func TestBenchOnALocalFolder(t *testing.T) {
	dir := t.TempDir()
	rep, err := RunBench(BenchConfig{Dir: dir, Size: 256 << 10, Tries: 3, Block: 64 << 10,
		Streams: []int{1, 2}, OpTimeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Stats) == 0 || len(rep.Rates) == 0 {
		t.Fatalf("%d stats, %d rates", len(rep.Stats), len(rep.Rates))
	}
	measured := 0
	for _, s := range rep.Stats {
		if s.Err != "" {
			t.Errorf("%s: %s", s.Name, s.Err)
		}
		if s.N > 0 && s.Median > 0 {
			measured++
		}
	}
	if measured == 0 {
		t.Error("no operation was measured")
	}
	for _, r := range rep.Rates {
		if r.MBps() <= 0 {
			t.Errorf("%s: %v for %d bytes", r.Name, r.Dur, r.Bytes)
		}
	}
	if _, err := os.Stat(rep.Root); !os.IsNotExist(err) {
		t.Errorf("the bench folder was left behind: %v", err)
	}
	var b strings.Builder
	rep.Print(&b)
	for _, want := range []string{"latency", "throughput", "notes"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("the report lacks %q:\n%s", want, b.String())
		}
	}
}

// Keep leaves the folder for a look.
func TestBenchKeep(t *testing.T) {
	dir := t.TempDir()
	rep, err := RunBench(BenchConfig{Dir: dir, Size: 64 << 10, Tries: 1, Streams: []int{1}, Keep: true, OpTimeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(rep.Root)
	if _, err := os.Stat(rep.Root); err != nil {
		t.Errorf("Keep did not keep the folder: %v", err)
	}
}

// An unreachable shared folder is an error, not an empty report.
func TestBenchUnreachable(t *testing.T) {
	if _, err := RunBench(BenchConfig{Dir: t.TempDir() + `\missing`, Tries: 1, Streams: []int{1}}); err == nil {
		t.Fatal("a missing folder was accepted")
	}
}
