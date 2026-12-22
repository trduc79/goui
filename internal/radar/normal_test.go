package radar

import (
	"testing"
	"time"
)

func TestVolumeBaseline(t *testing.T) {
	var counts []float64
	for i := 0; i < 12; i++ {
		counts = append(counts, 100+float64(i))
	}
	b := NewVolumeBaseline(counts)
	if b.N != 12 || b.Median < 105 || b.Median > 106 || b.Min != 100 || b.Max != 111 {
		t.Fatalf("baseline = %+v", b)
	}
	for rows, want := range map[int64]string{105: "", 0: "empty", 10: "drop", 1000: "spike"} {
		if got := b.VolumeWarning(rows); got != want {
			t.Errorf("%d rows = %q, want %q", rows, got, want)
		}
	}
	// Cold start: no warning before ten periods.
	if NewVolumeBaseline([]float64{1, 2, 3}).VolumeWarning(0) != "" {
		t.Error("a warning with too little history")
	}
	if !SameAsLast(10, 10, "h", "h") || SameAsLast(10, 10, "", "") || SameAsLast(10, 11, "h", "h") {
		t.Error("SameAsLast is wrong")
	}
}

func TestRuntimeWarning(t *testing.T) {
	base := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	st := Stats{N: 20, P50: 600, P90: 900, Queue: 30}
	run := func(dur, queue, rrows int64, status string) Run {
		return Run{Node: "n", Start: base, End: base.Add(time.Duration(dur) * time.Second), Status: status, Queue: queue, Rows: rrows}
	}
	// Twice the p90 with normal rows per second: slower than usual.
	if got := RuntimeWarning(st, run(1800, 0, 1500, "Succeeded"), base, 1000); got != "slower than usual" {
		t.Errorf("slow = %q", got)
	}
	// Twice the p90 but many more rows: volume, not a regression.
	if got := RuntimeWarning(st, run(1800, 0, 9000, "Succeeded"), base, 1000); got != "slow because of volume" {
		t.Errorf("volume = %q", got)
	}
	// A queue far over its usual: the IR or cluster, not the pipeline.
	if got := RuntimeWarning(st, run(700, 900, 1000, "Succeeded"), base, 1000); got != "long queue" {
		t.Errorf("queue = %q", got)
	}
	// Running far past p90: running long.
	r := Run{Node: "n", Start: base, Status: "Running"}
	if got := RuntimeWarning(st, r, base.Add(40*time.Minute), 1000); got != "running long" {
		t.Errorf("running = %q", got)
	}
	if got := RuntimeWarning(st, r, base.Add(5*time.Minute), 1000); got != "" {
		t.Errorf("early running = %q", got)
	}
}
