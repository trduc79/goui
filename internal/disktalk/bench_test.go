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

// p95 is the nearest-rank value, not the maximum.
func TestBenchPercentiles(t *testing.T) {
	var ds []time.Duration
	for i := 1; i <= 20; i++ {
		ds = append(ds, time.Duration(i))
	}
	if _, p95, _ := percentiles(ds); p95 != 19 {
		t.Errorf("p95 of 1..20 = %v, want 19", p95)
	}
	var ds100 []time.Duration
	for i := 1; i <= 100; i++ {
		ds100 = append(ds100, time.Duration(i))
	}
	if _, p95, _ := percentiles(ds100); p95 != 95 {
		t.Errorf("p95 of 1..100 = %v, want 95", p95)
	}
	if _, p95, _ := percentiles(nil); p95 != 0 {
		t.Errorf("p95 of nothing = %v", p95)
	}
	if med, p95, max := percentiles([]time.Duration{5}); med != 5 || p95 != 5 || max != 5 {
		t.Errorf("one value: %v %v %v", med, p95, max)
	}
}

// hangCreateFS blocks in Create for the listing folder, like a redirector that
// never answers.
type hangCreateFS struct {
	OSFS
	block chan struct{}
}

func (f hangCreateFS) Create(p string) (File, error) {
	if strings.Contains(p, "list") {
		<-f.block
	}
	return f.OSFS.Create(p)
}

// A blocked create must not hang the bench: it runs on the drive worker, with
// a deadline.
func TestBenchDoesNotHangOnABlockedCreate(t *testing.T) {
	dir := t.TempDir()
	done := make(chan BenchReport, 1)
	go func() {
		rep, _ := RunBench(BenchConfig{Dir: dir, Size: 64 << 10, Tries: 1, Streams: []int{1},
			FS: hangCreateFS{block: make(chan struct{})}, OpTimeout: 50 * time.Millisecond, Grace: 50 * time.Millisecond})
		done <- rep
	}()
	var rep BenchReport
	select {
	case rep = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("the bench hung on a blocked create")
	}
	defer os.RemoveAll(rep.Root)
	if !strings.Contains(strings.Join(rep.Notes, " "), "left behind") {
		t.Errorf("no note about the folder left behind: %v", rep.Notes)
	}
}

// An unreachable shared folder is an error, not an empty report.
func TestBenchUnreachable(t *testing.T) {
	if _, err := RunBench(BenchConfig{Dir: t.TempDir() + `\missing`, Tries: 1, Streams: []int{1}}); err == nil {
		t.Fatal("a missing folder was accepted")
	}
}
