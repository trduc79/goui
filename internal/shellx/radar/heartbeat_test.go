package radar

import (
	"testing"
	"time"
)

func TestHeartbeatScheduleIsOptInAndOneMinute(t *testing.T) {
	at := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	if !NewWatch(&Schedule{}, at, time.UTC).NextRun(JobHeartbeat).IsZero() {
		t.Fatal("heartbeat enabled without operator configuration")
	}
	w := NewWatch(&Schedule{Heartbeat: true}, at, time.UTC)
	if w.NextRun(JobHeartbeat).IsZero() {
		t.Fatal("configured heartbeat was not scheduled")
	}
	w.Tick(at)
	if next := w.NextRun(JobHeartbeat); !next.Equal(at.Add(time.Minute)) {
		t.Fatalf("heartbeat next scheduled at %s", next)
	}
}
