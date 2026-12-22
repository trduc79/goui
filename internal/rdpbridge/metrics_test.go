package rdpbridge

import (
	"strings"
	"testing"
)

func TestDiskInfoInSnapshot(t *testing.T) {
	m := NewMetrics()
	if s := m.Snapshot(); s.Disk != nil {
		t.Fatalf("disk before it was set: %+v", s.Disk)
	}
	m.SetDisk(DiskInfo{State: "slow", KBs: 41, Xfers: 2, Chunks: 7, Bytes: 3 << 20, Stuck: 1, Err: "ERROR_NETNAME_DELETED"})
	s := m.Snapshot()
	if s.Disk == nil || *s.Disk != (DiskInfo{State: "slow", KBs: 41, Xfers: 2, Chunks: 7, Bytes: 3 << 20, Stuck: 1, Err: "ERROR_NETNAME_DELETED"}) {
		t.Fatalf("snapshot disk = %+v", s.Disk)
	}
	// A later update does not change a snapshot already taken.
	m.SetDisk(DiskInfo{State: "ok"})
	if s.Disk.State != "slow" {
		t.Errorf("an old snapshot changed: %+v", s.Disk)
	}
	// A stalled drive is called out in the hints.
	m.SetDisk(DiskInfo{State: "stalled"})
	said := false
	for _, h := range m.Snapshot().Hints {
		if strings.Contains(h, "stalled") {
			said = true
		}
	}
	if !said {
		t.Errorf("no hint for a stalled drive: %v", m.Snapshot().Hints)
	}
	// The snapshot is a copy: a writer changing the state does not change it.
	m.SetDisk(DiskInfo{State: "ok"})
	snap := m.Snapshot()
	m.mu.Lock()
	m.disk.State = "down"
	m.mu.Unlock()
	if snap.Disk.State != "ok" {
		t.Errorf("the snapshot shares the disk state: %+v", snap.Disk)
	}
	// The disk state is not a link metric: a new connection's Reset keeps it.
	m.Reset()
	if s := m.Snapshot(); s.Disk == nil || s.Disk.State != "down" {
		t.Errorf("disk did not survive Reset: %+v", s.Disk)
	}
}
