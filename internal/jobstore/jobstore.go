// Package jobstore keeps a durable view of scheduled jobs on disk so other
// processes (for example the dashboard web portal) can show what the agent is
// running now and what it ran before.
//
// The agent writes two files under one folder: active.json, the snapshot of
// queued and running jobs (replaced atomically), and history.jsonl, one record
// per finished job (newest last). Readers never lock and tolerate a missing or
// half-written file, so the portal can start before the agent and run beside it.
package jobstore

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"goui/internal/jobs"
)

const (
	historyFile = "history.jsonl"
	activeFile  = "active.json"

	// historyMaxBytes bounds history.jsonl: when it grows past this, the
	// oldest records are dropped so a long-running agent never fills the disk.
	historyMaxBytes = 8 << 20
	// historyKeep is how many of the newest records survive that trim.
	historyKeep = 2000
)

// Record is one job's state as written to disk. It mirrors jobs.JobInfo with
// real timestamps, so both the agent and the portal can sort and age records.
type Record struct {
	ID        uint64     `json:"id"`
	Name      string     `json:"name"`
	Mode      string     `json:"mode,omitempty"`
	Access    string     `json:"access,omitempty"`
	Resources []string   `json:"resources,omitempty"`
	Priority  int        `json:"priority,omitempty"`
	InputSafe bool       `json:"input_safe,omitempty"`
	State     jobs.State `json:"state"`
	Enqueued  time.Time  `json:"enqueued,omitempty"`
	Started   time.Time  `json:"started,omitempty"`
	Finished  time.Time  `json:"finished,omitempty"`
	Error     string     `json:"error,omitempty"`
}

// Terminal reports whether the job reached a final state.
func (r Record) Terminal() bool { return r.State.Terminal() }

// DurationMs is how long the job ran (finished - started), 0 until it does.
func (r Record) DurationMs() int64 {
	if r.Started.IsZero() || r.Finished.IsZero() {
		return 0
	}
	return r.Finished.Sub(r.Started).Milliseconds()
}

// Store reads and writes the job records under one folder. Its writes are
// serialized, so several goroutines may record jobs at once; it assumes one
// agent process writes a folder (see HistoryPath).
type Store struct {
	dir      string
	maxBytes int
	keep     int
	mu       sync.Mutex
}

// New returns a store rooted at dir.
func New(dir string) *Store {
	return &Store{dir: dir, maxBytes: historyMaxBytes, keep: historyKeep}
}

// DefaultDir is $GOUI_JOBS_DIR, or <home>\goui\jobs.
func DefaultDir() string {
	if d := strings.TrimSpace(os.Getenv("GOUI_JOBS_DIR")); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.TempDir()
	}
	return filepath.Join(home, "goui", "jobs")
}

// Dir returns the folder the store writes to.
func (s *Store) Dir() string { return s.dir }

// HistoryPath is the JSON-lines file of finished jobs.
func (s *Store) HistoryPath() string { return filepath.Join(s.dir, historyFile) }

// ActivePath is the snapshot file of queued and running jobs.
func (s *Store) ActivePath() string { return filepath.Join(s.dir, activeFile) }

// Append adds one record to the history (newest last), trimming the oldest
// records first when the file has grown too large.
func (s *Store) Append(r Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	if err := s.trimLocked(); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(s.HistoryPath(), os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	// A crash may have left a partial line without its newline: end it first so
	// the damaged record stays isolated and this one is readable.
	var line []byte
	if st, err := f.Stat(); err == nil && st.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, st.Size()-1); err == nil && last[0] != '\n' {
			line = append(line, '\n')
		}
	}
	line = append(line, b...)
	line = append(line, '\n')
	_, err = f.Write(line)
	return err
}

// trimLocked drops the oldest history records when the file is over its cap.
// s.mu must be held.
func (s *Store) trimLocked() error {
	st, err := os.Stat(s.HistoryPath())
	if errors.Is(err, os.ErrNotExist) || (err == nil && st.Size() < int64(s.maxBytes)) {
		return nil
	}
	if err != nil {
		return err
	}
	keep, err := s.History(s.keep)
	if err != nil {
		return err
	}
	var buf strings.Builder
	for _, r := range keep {
		b, err := json.Marshal(r)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	return writeFileAtomic(s.HistoryPath(), []byte(buf.String()))
}

// writeFileAtomic replaces path with b through a temp file and a rename, so a
// reader never sees a truncated file and a crash keeps the old one.
func writeFileAtomic(path string, b []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

// SaveActive replaces the active snapshot atomically, so a reader sees either
// the old set or the new one, never a partial file.
func (s *Store) SaveActive(rs []Record) error {
	if rs == nil {
		rs = []Record{}
	}
	b, err := json.Marshal(rs)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	return writeFileAtomic(s.ActivePath(), b)
}

// Active reads the current snapshot; a missing file means no active jobs.
func (s *Store) Active() ([]Record, error) {
	b, err := os.ReadFile(s.ActivePath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rs []Record
	if err := json.Unmarshal(b, &rs); err != nil {
		return nil, err
	}
	return rs, nil
}

// History returns the newest limit finished jobs, oldest first. limit <= 0
// returns everything. Damaged lines (a write cut short) are skipped, including
// one longer than a scanner could hold.
func (s *Store) History(limit int) ([]Record, error) {
	f, err := os.Open(s.HistoryPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rd := bufio.NewReader(f)
	var rs []Record
	for {
		line, err := rd.ReadBytes('\n')
		if len(line) > 0 {
			var r Record
			if json.Unmarshal(line, &r) == nil {
				rs = append(rs, r)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if limit > 0 && len(rs) > limit {
		rs = rs[len(rs)-limit:]
	}
	return rs, nil
}
