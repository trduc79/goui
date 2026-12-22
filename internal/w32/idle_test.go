//go:build windows

package w32

import (
	"testing"
	"time"
)

func TestIdleTimeIsReadable(t *testing.T) {
	d := IdleTime()
	if d < 0 || d > 30*24*time.Hour {
		t.Errorf("IdleTime = %v", d)
	}
}
