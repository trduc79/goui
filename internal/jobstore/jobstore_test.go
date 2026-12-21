package jobstore

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goui/internal/filelock"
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
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Fatalf("leftover temp file %s", e.Name())
		}
	}
}

func TestActiveMergesProcesses(t *testing.T) {
	dir := t.TempDir()
	a, b := New(dir), New(dir)
	// Two stores in one test process stand in for two processes: b gets its
	// own pid and a is told that pid is alive.
	b.pid = a.pid + 1
	b.instance = fmt.Sprintf("%d-%s", b.pid, strings.SplitN(a.Instance(), "-", 2)[1])
	a.alive = func(pid int) bool { return pid == b.pid }
	if a.Instance() == b.Instance() || a.ActivePath() == b.ActivePath() {
		t.Fatalf("instances must differ: %q %q", a.Instance(), b.Instance())
	}
	ra, rb := rec(1, jobs.Running), rec(1, jobs.Queued)
	ra.Instance, rb.Instance = a.Instance(), b.Instance()
	if err := a.SaveActive([]Record{ra}); err != nil {
		t.Fatal(err)
	}
	if err := b.SaveActive([]Record{rb}); err != nil {
		t.Fatal(err)
	}
	all, err := a.Active()
	if err != nil || len(all) != 2 {
		t.Fatalf("active = %+v, %v", all, err)
	}
	if all[0].Instance == all[1].Instance {
		t.Fatalf("one process was merged twice: %+v", all)
	}
	if all[0].Instance > all[1].Instance {
		t.Fatalf("not sorted by instance: %+v", all)
	}
	// A clean exit removes only its own snapshot.
	a.RemoveActive()
	all, _ = a.Active()
	if len(all) != 1 || all[0].Instance != b.Instance() {
		t.Fatalf("after remove = %+v", all)
	}
}

func TestActivePrunesDeadProcess(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	s.alive = func(int) bool { return false }
	dead := filepath.Join(dir, activePrefix+"424242-dead"+activeSuffix)
	if err := os.WriteFile(dead, []byte(`[]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Active(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dead); !os.IsNotExist(err) {
		t.Fatalf("dead snapshot kept: %v", err)
	}
}

func TestAppendRespectsHeldLock(t *testing.T) {
	s := New(t.TempDir())
	s.lockTimeout = 50 * time.Millisecond
	if err := os.MkdirAll(s.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	held, err := filelock.Acquire(s.HistoryPath()+".lock", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	if err := s.Append(rec(1, jobs.Done)); err == nil {
		t.Fatal("append must fail while another process holds the lock")
	}
	held.Release()
	if err := s.Append(rec(1, jobs.Done)); err != nil {
		t.Fatal(err)
	}
}

// A writer can replace a file while a reader has it open: on Windows that
// needs FILE_SHARE_DELETE, which openShared passes.
func TestReplaceWhileReaderOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.json")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := openShared(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := writeFileAtomic(path, []byte("new")); err != nil {
		t.Fatalf("replace while a reader is open: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "new" {
		t.Fatalf("content = %q", b)
	}
}

func TestActivePrunesBadNames(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	garbage := filepath.Join(dir, activePrefix+"garbage"+activeSuffix)
	ownPIDOther := filepath.Join(dir, fmt.Sprintf("%s%d-beef%s", activePrefix, os.Getpid(), activeSuffix))
	for _, p := range []string{garbage, ownPIDOther} {
		if err := os.WriteFile(p, []byte("[]"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Active(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{garbage, ownPIDOther} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s kept: %v", filepath.Base(p), err)
		}
	}
}

func TestProcessAlive(t *testing.T) {
	if !processAlive(os.Getpid()) {
		t.Fatal("the test process should be alive")
	}
	if processAlive(0) {
		t.Fatal("pid 0 is not a process")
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

func TestRecentReadsTheTail(t *testing.T) {
	s := New(t.TempDir())
	for i := uint64(1); i <= 12; i++ {
		r := rec(i, jobs.Done)
		r.Name = strings.Repeat("n", 40<<10) // force the file past the tail window
		if err := s.Append(r); err != nil {
			t.Fatal(err)
		}
	}
	rs, err := s.Recent(3)
	if err != nil || len(rs) != 3 || rs[2].ID != 12 || rs[0].ID != 10 {
		t.Fatalf("recent = %+v, %v", rs, err)
	}
}

func TestDefaultDirEnv(t *testing.T) {
	d := t.TempDir()
	t.Setenv("GOUI_JOBS_DIR", d)
	if got := DefaultDir(); got != d {
		t.Fatalf("DefaultDir = %q, want %q", got, d)
	}
}
