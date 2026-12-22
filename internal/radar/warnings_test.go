package radar

import (
	"testing"
	"time"
)

func TestWarnings(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Twelve daily periods of about 100 rows, the newest with 0.
	for i := 11; i >= 0; i-- {
		at := now.AddDate(0, 0, -i)
		rows := int64(100 + i%3)
		if i == 0 {
			rows = 0
		}
		if _, err := s.Append("updates", at, Event{DS: "sql:x", T: at, Period: at.Format("2006-01-02"), Rows: rows}); err != nil {
			t.Fatal(err)
		}
	}
	// Eleven 10-minute runs of a node, then one of 40 (the newest).
	for i := 11; i >= 0; i-- {
		start := now.Add(-time.Duration(i+1) * time.Hour)
		d := 10 * time.Minute
		if i == 0 {
			d = 40 * time.Minute
		}
		if _, err := s.Append("runs", start, Run{Node: "n", Start: start, End: start.Add(d), Status: "Succeeded", Rows: 1000}); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()

	sess, err := OpenSession(dir)
	if err != nil {
		t.Fatal(err)
	}
	vol, err := sess.VolumeWarnings()
	if err != nil || len(vol) != 1 || vol[0].Kind != "empty" || vol[0].Node != "sql:x" {
		t.Errorf("volume = %v, %v", vol, err)
	}
	rt := sess.RuntimeWarnings(now)
	if len(rt) != 1 || rt[0].Node != "n" || rt[0].Kind != "slower than usual" {
		t.Errorf("runtime = %v", rt)
	}
}
