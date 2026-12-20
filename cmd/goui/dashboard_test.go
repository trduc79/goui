package main

import (
	"testing"
	"time"

	"goui/internal/rdpbridge"
)

// A side's record (log lines and metrics) is written under the home folder and
// read back by the dashboard, with the latest snapshot and the logs.
func TestDashboardReadsRecord(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	rdpbridge.Stats.Reset()

	oldLogf := rdpbridge.Logf
	defer func() { rdpbridge.Logf = oldLogf }()
	rdpbridge.Logf = func(string, ...any) {}

	rec, err := rdpbridge.StartRecorder("host")
	if err != nil {
		t.Fatal(err)
	}
	rdpbridge.Stats.Add("call.send", 1200*time.Millisecond)
	rdpbridge.Stats.Add("type.send", 900*time.Millisecond)
	rdpbridge.Stats.Inc("type.chars", 100)
	rdpbridge.Logf("host: hello %d", 1)
	rec.Stop()

	srcs := dashState(rdpbridge.MetricsDir())
	if len(srcs) != 1 || srcs[0].Name != "host" {
		t.Fatalf("sources = %+v", srcs)
	}
	s := srcs[0]
	if s.Snapshot == nil || s.Snapshot.Phases["call.send"].N != 1 || s.Snapshot.Counts["type.chars"] != 100 {
		t.Fatalf("snapshot = %+v", s.Snapshot)
	}
	if len(s.Logs) != 1 || s.Logs[0].Msg != "host: hello 1" {
		t.Fatalf("logs = %+v", s.Logs)
	}
	if len(s.Snapshot.Hints) == 0 {
		t.Fatal("expected a hint: typing input is most of the send time")
	}
}
