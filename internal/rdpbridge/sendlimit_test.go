package rdpbridge

import (
	"testing"
	"time"
)

// A large command takes longer to type than the limit meant to spot a dead
// session, and must not be abandoned for it.
func TestSendLimitGrowsWithTheCommand(t *testing.T) {
	if got := sendLimit(8*time.Second, 0); got != 8*time.Second {
		t.Errorf("empty command: %v", got)
	}
	if got := sendLimit(8*time.Second, 1000); got < 30*time.Second {
		t.Errorf("1000-byte command: %v, too short to type it", got)
	}
}
