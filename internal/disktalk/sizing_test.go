package disktalk

import (
	"testing"
	"time"
)

func TestChunkSize(t *testing.T) {
	s := DefaultSizing()
	cases := []struct {
		rate        float64
		fixed       time.Duration
		slow, first bool
		min, max    int
	}{
		{12.5 * 1024, 5 * time.Second, false, false, 256 << 10, 384 << 10}, // clamped to the minimum
		{62.5 * 1024, 5 * time.Second, false, false, 1<<20 + 700<<10, 1<<20 + 900<<10},
		{250 * 1024, 5 * time.Second, false, false, 7 << 20, 8 << 20},
		{625 * 1024, 5 * time.Second, false, false, 16 << 20, 16 << 20},  // the cap
		{250 * 1024, 5 * time.Second, false, true, 256 << 10, 256 << 10}, // the first chunk
	}
	for _, c := range cases {
		got := s.ChunkSize(c.rate, c.fixed, c.slow, c.first)
		if got < c.min || got > c.max || got%(64<<10) != 0 {
			t.Errorf("rate %.0f: %d not in %d..%d (or not a multiple of 64 KB)", c.rate, got, c.min, c.max)
		}
	}
	base := s.ChunkSize(100<<10, 5*time.Second, false, false)
	if long := s.ChunkSize(100<<10, 30*time.Second, false, false); long <= base {
		t.Errorf("a high fixed cost must raise the target: %d vs %d", long, base)
	}
	if slow := s.ChunkSize(100<<10, 5*time.Second, true, false); slow >= base {
		t.Errorf("slow must halve the target: %d vs %d", slow, base)
	}
}
