// Package audit keeps an append-only JSON-lines log of the actions taken on
// the goui portal: who asked for what, when, and how it ended.
//
// The file is shared by every portal process (the dashboard and each agent's
// own portal), so appends and rotation run under an inter-process lock. Readers
// do not lock and skip a damaged line.
package audit

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"goui/internal/filelock"
)

// Entry is one recorded action.
type Entry struct {
	Time    time.Time `json:"time"`
	Remote  string    `json:"remote,omitempty"`
	Action  string    `json:"action"`
	Target  string    `json:"target,omitempty"`
	Outcome string    `json:"outcome"` // "ok" or the error
}

const (
	fileName = "audit.jsonl"
	oldName  = "audit.1.jsonl"
	maxBytes = 4 << 20
	lockWait = 2 * time.Second
)

// Log appends entries to one file. It is safe for concurrent use.
type Log struct {
	path string
	mu   sync.Mutex
}

// New returns a log writing to path.
func New(path string) *Log { return &Log{path: path} }

// DefaultPath is $GOUI_AUDIT_FILE, or <home>\goui\audit.jsonl.
func DefaultPath() string {
	if p := strings.TrimSpace(os.Getenv("GOUI_AUDIT_FILE")); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.TempDir()
	}
	return filepath.Join(home, "goui", fileName)
}

// Path returns the file the log writes to.
func (l *Log) Path() string { return l.path }

// Append adds one entry, rotating the file to audit.1.jsonl when it has grown
// too large. A rotation that fails (a reader on Windows) is retried next time.
func (l *Log) Append(e Entry) error {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return err
	}
	lock, err := filelock.Acquire(l.path+".lock", lockWait)
	if err != nil {
		return err
	}
	defer lock.Release()
	if st, err := os.Stat(l.path); err == nil && st.Size() > maxBytes {
		_ = os.Remove(l.path + ".1")
		if os.Rename(l.path, l.path+".1") == nil {
			// rotated: the new file starts empty
		}
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	// A crash may have left a partial line: end it so this entry stays readable.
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

// Tail returns the newest limit entries, oldest first (limit <= 0 means all),
// reading the rotated file first. It never fails: a missing or damaged file
// just yields fewer entries.
func (l *Log) Tail(limit int) []Entry {
	var out []Entry
	for _, p := range []string{l.path + ".1", l.path} {
		out = append(out, readEntries(p)...)
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

func readEntries(path string) []Entry {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	rd := bufio.NewReader(f)
	var out []Entry
	for {
		line, err := rd.ReadBytes('\n')
		if len(line) > 0 {
			var e Entry
			if json.Unmarshal(line, &e) == nil {
				out = append(out, e)
			}
		}
		if err != nil {
			break
		}
	}
	return out
}
