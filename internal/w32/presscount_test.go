package w32

import (
	"testing"
	"time"
)

func TestPressCounter(t *testing.T) {
	c := &PressCounter{N: 5, Within: 500 * time.Millisecond}
	t0 := time.Unix(1000, 0)
	for i := 0; i < 4; i++ {
		if c.Press(t0.Add(time.Duration(i) * 100 * time.Millisecond)) {
			t.Fatalf("fired early at press %d", i+1)
		}
	}
	if !c.Press(t0.Add(400 * time.Millisecond)) {
		t.Fatal("fifth quick press should fire")
	}
	// A slow press restarts the count.
	for i := 0; i < 4; i++ {
		c.Press(t0.Add(time.Duration(10+i) * time.Second))
	}
	if c.Press(t0.Add(20 * time.Second)) {
		t.Fatal("press after a long pause must not fire")
	}
}
