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
	// For a remote command (plan-stealth-input.md section 6): the input mode
	// its session used, the technique of its posted lines, and how many lines
	// were typed each way, the connect's included. Background input is not
	// seen by the user, so the log says which it was.
	Input           string `json:"input,omitempty"`
	Technique       string `json:"technique,omitempty"`
	LinesForeground int64  `json:"lines_foreground,omitempty"`
	LinesBackground int64  `json:"lines_background,omitempty"`
}

const (
	fileName      = "audit.jsonl"
	maxBytes      = 4 << 20
	lockWait      = 5 * time.Second
	rotatedSuffix = ".1"
)

// Log appends entries to one file. It is safe for concurrent use.
type Log struct {
	path     string
	maxBytes int
	mu       sync.Mutex
}

// New returns a log writing to path.
func New(path string) *Log { return &Log{path: path, maxBytes: maxBytes} }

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

// Append adds one entry, rotating the file to audit.jsonl.1 when it has grown
// too large. A rotation that fails (a reader on Windows) is retried next time
// and loses nothing: the current file is only renamed, never removed.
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
	if st, err := os.Stat(l.path); err == nil && st.Size() > int64(l.maxBytes) {
		_ = os.Rename(l.path, l.path+rotatedSuffix) // replaces the old generation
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
	if _, err := f.Write(line); err != nil {
		return err
	}
	return f.Sync() // an audit entry should survive a crash
}

// Tail returns the newest limit entries, oldest first (limit <= 0 means all),
// reading the rotated file first. It never fails: a missing or damaged file
// just yields fewer entries. It takes the writer's lock when it can, so a
// rotation cannot split one answer across two generations.
func (l *Log) Tail(limit int) []Entry {
	if lock, err := filelock.Acquire(l.path+".lock", time.Second); err == nil {
		defer lock.Release()
	}
	var out []Entry
	for _, p := range []string{l.path + rotatedSuffix, l.path} {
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
