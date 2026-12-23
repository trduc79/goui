// Package jobstore keeps a durable view of scheduled jobs on disk so other
// processes (for example the dashboard web portal) can show what the agent is
// running now and what it ran before.
//
// The agent writes two kinds of file under one folder: active-<instance>.json,
// one snapshot of queued and running jobs per agent process (merged on read),
// and history.jsonl, one record per finished job (newest last). Readers never
// lock and tolerate a missing or half-written file, so the portal can start
// before the agent and run beside it.
package jobstore

import (
	"bufio"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"goui/internal/filelock"
	"goui/internal/jobs"
)

const (
	historyFile  = "history.jsonl"
	activePrefix = "active-"
	activeSuffix = ".json"

	// historyMaxBytes bounds history.jsonl: when it grows past this, the
	// oldest records are dropped so a long-running agent never fills the disk.
	historyMaxBytes = 8 << 20
	// historyKeep is how many of the newest records survive that trim.
	historyKeep = 2000
)

// Record is one job's state as written to disk. It mirrors jobs.JobInfo with
// real timestamps, so both the agent and the portal can sort and age records.
// Instance names the agent process that ran it: ids restart at 1 in each
// process, so (Instance, ID) is the global key.
type Record struct {
	Instance  string     `json:"instance,omitempty"`
	ID        uint64     `json:"id"`
	Name      string     `json:"name"`
	Mode      string     `json:"mode,omitempty"`
	Access    string     `json:"access,omitempty"`
	Resources []string   `json:"resources,omitempty"`
	Shared    []string   `json:"shared,omitempty"` // held shared whatever Access says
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

// Store reads and writes the job records under one folder. Several agent
// processes may share a folder: each writes its own active snapshot (merged on
// read) and appends to the history under an inter-process lock. Writes within a
// process are serialized too.
type Store struct {
	dir      string
	pid      int
	instance string
	maxBytes int
	keep     int
	// lockTimeout bounds waiting for another process's history lock.
	lockTimeout time.Duration
	mu          sync.Mutex
	// alive reports whether a pid is running; tests replace it.
	alive func(pid int) bool
}

// New returns a store rooted at dir for this process.
func New(dir string) *Store {
	return &Store{
		dir:         dir,
		pid:         os.Getpid(),
		instance:    newInstance(),
		maxBytes:    historyMaxBytes,
		keep:        historyKeep,
		lockTimeout: 2 * time.Second,
		alive:       processAlive,
	}
}

// newInstance is this process's name in the records: its pid plus a random
// suffix, so a reused pid never merges two runs.
func newInstance() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", os.Getpid())
	}
	return fmt.Sprintf("%d-%x", os.Getpid(), b)
}

// Instance identifies this agent process in the records.
func (s *Store) Instance() string { return s.instance }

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

// ActivePath is this process's snapshot file of queued and running jobs.
func (s *Store) ActivePath() string {
	return filepath.Join(s.dir, activePrefix+s.instance+activeSuffix)
}

// RemoveActive deletes this process's snapshot, for a clean exit.
func (s *Store) RemoveActive() { _ = os.Remove(s.ActivePath()) }

// Append adds one record to the history (newest last), trimming the oldest
// records first when the file has grown too large. An inter-process lock makes
// the trim and the append one step, so several agents can share the folder.
func (s *Store) Append(r Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	lock, err := filelock.Acquire(s.HistoryPath()+".lock", s.lockTimeout)
	if err != nil {
		return err
	}
	defer lock.Release()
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
	if err := replaceFile(name, path); err != nil {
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

// Active merges every live process's snapshot, sorted by instance and then by
// id, and removes snapshots that cannot be live: a name that is not ours, an
// earlier process that had our pid, or a process that is gone. A missing file
// means no active jobs. A dead agent whose pid was reused by an unrelated
// process is the one case it cannot tell apart.
func (s *Store) Active() ([]Record, error) {
	files, err := filepath.Glob(filepath.Join(s.dir, activePrefix+"*"+activeSuffix))
	if err != nil {
		return nil, err
	}
	var out []Record
	for _, p := range files {
		pid := pidFromActive(p)
		switch {
		case pid <= 0:
			_ = os.Remove(p) // not a snapshot we wrote
			continue
		case p != s.ActivePath() && pid == s.pid:
			_ = os.Remove(p) // an earlier process with the same pid
			continue
		case pid != s.pid && !s.alive(pid):
			_ = os.Remove(p) // a crashed agent left it behind
			continue
		}
		f, err := openShared(p)
		if err != nil {
			continue
		}
		b, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			continue
		}
		var rs []Record
		if json.Unmarshal(b, &rs) != nil {
			continue
		}
		out = append(out, rs...)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Instance != out[j].Instance {
			return out[i].Instance < out[j].Instance
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// pidFromActive reads the pid out of active-<pid>-<random>.json.
func pidFromActive(path string) int {
	name := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), activePrefix), activeSuffix)
	pid, _ := strconv.Atoi(strings.SplitN(name, "-", 2)[0])
	return pid
}

// Recent returns the newest limit finished jobs, oldest first, reading only
// the end of the history file: for a live view that polls, the whole file is
// too much.
func (s *Store) Recent(limit int) ([]Record, error) {
	if limit <= 0 {
		return s.History(0)
	}
	f, err := openShared(s.HistoryPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	const tail = 256 << 10
	cut := false
	if st.Size() > tail {
		if _, err := f.Seek(st.Size()-tail, io.SeekStart); err != nil {
			return nil, err
		}
		cut = true
	}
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
		if err != nil {
			break
		}
	}
	if cut && len(rs) > 0 {
		rs = rs[1:] // the first line starts mid-record
	}
	if len(rs) > limit {
		rs = rs[len(rs)-limit:]
	}
	return rs, nil
}

// History returns the newest limit finished jobs, oldest first. limit <= 0
// returns everything. Damaged lines (a write cut short) are skipped, including
// one longer than a scanner could hold.
func (s *Store) History(limit int) ([]Record, error) {
	f, err := openShared(s.HistoryPath())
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
