//go:build windows

package automation

import (
	"testing"
	"time"
)

func TestPinDeadline(t *testing.T) {
	since := time.Date(2026, time.December, 25, 10, 0, 0, 0, time.UTC)
	if got := pinDeadline(since, DefaultPinTimeout); !got.Equal(since.Add(5 * time.Minute)) {
		t.Fatalf("default deadline = %v, want %v", got, since.Add(5*time.Minute))
	}
	for _, timeout := range []time.Duration{0, -time.Second} {
		if got := pinDeadline(since, timeout); !got.IsZero() {
			t.Fatalf("deadline for %v = %v, want zero", timeout, got)
		}
	}
}
