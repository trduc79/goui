package radar

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadSchedule(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "radar.json")
	good := `{"factories":[{"sub":"s","rg":"rg-data","df":"adf-prod"}],
	 "every":{"failures":"10m","peak":{"from":"04:00","to":"10:00","every":"5m"},"runs":"1h"},
	 "followups":{"per_failure":20,"per_hour":200},"while_locked":"pause"}`
	if err := os.WriteFile(path, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := LoadSchedule(path)
	if err != nil {
		t.Fatal(err)
	}
	loc := time.UTC
	if d := s.Interval(JobFailures, time.Date(2026, 12, 21, 3, 0, 0, 0, loc), loc); d != 10*time.Minute {
		t.Errorf("outside the peak = %v", d)
	}
	if d := s.Interval(JobFailures, time.Date(2026, 12, 21, 5, 0, 0, 0, loc), loc); d != 5*time.Minute {
		t.Errorf("in the peak = %v", d)
	}
	if d := s.Interval(JobDbx, time.Now(), loc); d != 15*time.Minute {
		t.Errorf("default = %v", d)
	}
	if d := s.Interval(JobMap, time.Now(), loc); d != 24*time.Hour {
		t.Errorf("map = %v", d)
	}
	for _, bad := range []string{
		`{"every":{"failures":"soon"}}`,
		`{"every":{"peak":{"from":"4:00","to":"10:00","every":"5m"}}}`,
		`{"while_locked":"maybe"}`,
		`{"factories":[{"rg":"rg"}]}`,
	} {
		os.WriteFile(path, []byte(bad), 0o600)
		if _, err := LoadSchedule(path); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestWindowWrapsMidnight(t *testing.T) {
	w := &Window{From: "22:00", To: "02:00", Every: "5m"}
	loc := time.UTC
	if !inWindow(time.Date(2026, 12, 21, 23, 0, 0, 0, loc), w) {
		t.Error("23:00 is not in 22:00-02:00")
	}
	if !inWindow(time.Date(2026, 12, 21, 1, 0, 0, 0, loc), w) {
		t.Error("01:00 is not in 22:00-02:00")
	}
	if inWindow(time.Date(2026, 12, 21, 12, 0, 0, 0, loc), w) {
		t.Error("12:00 is in 22:00-02:00")
	}
}

func TestWatchTickPauseNow(t *testing.T) {
	loc := time.UTC
	s := &Schedule{Every: Every{Failures: "10m"}}
	t0 := time.Date(2026, 12, 21, 5, 0, 0, 0, loc)
	w := NewWatch(s, t0, loc)
	if due := w.Tick(t0); len(due) != 5 {
		t.Errorf("the first tick = %v", due)
	}
	if due := w.Tick(t0.Add(time.Minute)); len(due) != 0 {
		t.Errorf("too early = %v", due)
	}
	if due := w.Tick(t0.Add(10 * time.Minute)); len(due) != 1 || due[0] != JobFailures {
		t.Errorf("after 10m = %v", due)
	}
	w.Pause()
	if due := w.Tick(t0.Add(time.Hour)); len(due) != 0 {
		t.Errorf("paused = %v", due)
	}
	w.Resume(t0.Add(time.Hour))
	if due := w.Tick(t0.Add(time.Hour)); len(due) != 4 { // map is not due until tomorrow
		t.Errorf("resumed = %v", due)
	}
	if due := w.Now(t0.Add(2 * time.Hour)); len(due) != 5 {
		t.Errorf("now = %v", due)
	}
	if due := w.Tick(t0.Add(2 * time.Hour)); len(due) != 0 {
		t.Errorf("now repeated = %v", due)
	}
	ev := w.Event(t0, "failure", "#a1", "copy failed")
	if ev.Seq != 1 || ev.Kind != "failure" || ev.Ref != "#a1" {
		t.Errorf("event = %+v", ev)
	}
}
