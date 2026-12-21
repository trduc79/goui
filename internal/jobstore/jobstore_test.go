package jobstore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goui/internal/jobs"
)

func rec(id uint64, state jobs.State) Record {
	return Record{
		ID:       id,
		Name:     "job",
		State:    state,
		Enqueued: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		Started:  time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC),
		Finished: time.Date(2026, 1, 2, 3, 4, 9, 0, time.UTC),
	}
}

func TestAppendAndHistory(t *testing.T) {
	s := New(t.TempDir())
	for i := uint64(1); i <= 3; i++ {
		if err := s.Append(rec(i, jobs.Done)); err != nil {
			t.Fatal(err)
		}
	}
	all, err := s.History(0)
	if err != nil || len(all) != 3 {
		t.Fatalf("history = %v, %v", all, err)
	}
	last, _ := s.History(2)
	if len(last) != 2 || last[0].ID != 2 || last[1].ID != 3 {
		t.Fatalf("limit 2 = %+v", last)
	}
	if last[1].DurationMs() != 3000 {
		t.Fatalf("duration = %d", last[1].DurationMs())
	}
}

func TestActiveSnapshotRoundTrip(t *testing.T) {
	s := New(t.TempDir())
	if rs, err := s.Active(); err != nil || rs != nil {
		t.Fatalf("missing snapshot = %v, %v", rs, err)
	}
	in := []Record{rec(7, jobs.Running), rec(8, jobs.Queued)}
	if err := s.SaveActive(in); err != nil {
		t.Fatal(err)
	}
	got, err := s.Active()
	if err != nil || len(got) != 2 || got[0].ID != 7 || got[0].State != jobs.Running {
		t.Fatalf("active = %+v, %v", got, err)
	}
	// Replacing the snapshot leaves no stale jobs behind.
	if err := s.SaveActive([]Record{rec(9, jobs.Running)}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Active()
	if len(got) != 1 || got[0].ID != 9 {
		t.Fatalf("replaced = %+v", got)
	}
	// No temp files are left in the folder.
	entries, _ := os.ReadDir(s.Dir())
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "active-") {
			t.Fatalf("leftover temp file %s", e.Name())
		}
	}
}

func TestHistorySkipsDamagedLines(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	if err := s.Append(rec(1, jobs.Done)); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, historyFile), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"id": 2, "state": "do`)
	f.Close()
	if err := s.Append(rec(3, jobs.Failed)); err != nil {
		t.Fatal(err)
	}
	rs, err := s.History(0)
	if err != nil || len(rs) != 2 || rs[0].ID != 1 || rs[1].ID != 3 {
		t.Fatalf("history = %+v, %v", rs, err)
	}
}

func TestHistorySurvivesOversizedLine(t *testing.T) {
	s := New(t.TempDir())
	if err := s.Append(rec(1, jobs.Done)); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(s.HistoryPath(), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	// A damaged line longer than any scanner buffer, with no newline.
	_, _ = f.WriteString(`{"id":2,"name":"` + strings.Repeat("x", 2<<20))
	f.Close()
	if err := s.Append(rec(3, jobs.Failed)); err != nil {
		t.Fatal(err)
	}
	rs, err := s.History(0)
	if err != nil || len(rs) != 2 || rs[0].ID != 1 || rs[1].ID != 3 {
		t.Fatalf("history = %+v, %v", rs, err)
	}
}

func TestHistoryTrimKeepsNewest(t *testing.T) {
	s := New(t.TempDir())
	s.maxBytes = 1200
	s.keep = 2
	for i := uint64(1); i <= 8; i++ {
		r := rec(i, jobs.Done)
		r.Name = strings.Repeat("n", 100)
		if err := s.Append(r); err != nil {
			t.Fatal(err)
		}
	}
	rs, err := s.History(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) == 0 || rs[len(rs)-1].ID != 8 {
		t.Fatalf("newest record lost: %+v", rs)
	}
	if len(rs) >= 8 {
		t.Fatalf("nothing was trimmed: %d records", len(rs))
	}
	for _, r := range rs {
		if r.ID == 1 {
			t.Fatalf("oldest record survived the trim: %+v", rs)
		}
	}
	if st, _ := os.Stat(s.HistoryPath()); st.Size() > 2*1200 {
		t.Fatalf("history is %d bytes, far over the cap", st.Size())
	}
}

func TestDefaultDirEnv(t *testing.T) {
	d := t.TempDir()
	t.Setenv("GOUI_JOBS_DIR", d)
	if got := DefaultDir(); got != d {
		t.Fatalf("DefaultDir = %q, want %q", got, d)
	}
}
