// Package radar is the host side of Radar (docs/plan-radar.md): the store that
// keeps runs, updates, incidents and the map on disk, and later the state
// engine, timing model and commitments on top of it.
//
// The record is plain files, the working set is memory, and there is no
// database: Radar's data is small, appended, and read in one pattern (the newest
// event at or before T), which a sorted slice answers faster than any query.
package radar

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Store is the one writer of a Radar folder. A second hub is refused by the
// lock.
type Store struct {
	dir      string
	lock     *fileLock
	readOnly bool  // a reader never truncates a torn line: the hub owns recovery
	skipped  int64 // bytes of an unterminated tail a reader skipped (reported, never cut)
	mu       sync.Mutex
}

// Pos names a place in a log: a file relative to the Radar folder and a byte
// offset in it. Snapshots remember one Pos per kind.
type Pos struct {
	File string `json:"file"`
	Off  int64  `json:"off"`
}

// ErrLocked says another hub already owns the folder.
var ErrLocked = errors.New("radar: another hub is running (the lock is held)")

var kindRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// Open takes the folder's lock and makes the layout. Every later read and write
// goes through the returned Store.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("radar folder: %w", err)
	}
	l, err := acquireLock(filepath.Join(dir, ".lock"))
	if err != nil {
		return nil, err
	}
	return &Store{dir: dir, lock: l}, nil
}

// Close releases the lock.
func (s *Store) Close() error {
	if s == nil || s.lock == nil {
		return nil
	}
	err := s.lock.release()
	s.lock = nil
	return err
}

// Dir is the Radar folder.
func (s *Store) Dir() string { return s.dir }

func checkKind(kind string) error {
	if !kindRe.MatchString(kind) {
		return fmt.Errorf("radar: %q is not a log kind (lower-case letters, digits, _ and -)", kind)
	}
	return nil
}

// logPath is kind/YYYY-MM.jsonl: a month per file, so deleting a month is
// deleting a file.
func (s *Store) logPath(kind string, at time.Time) string {
	return filepath.Join(kind, at.UTC().Format("2006-01")+".jsonl")
}

// Append writes one record as one line, in one write, and flushes it. It returns
// where the next record of the kind will start (the end of this line), which is
// what a snapshot stores.
func (s *Store) Append(kind string, at time.Time, rec any) (Pos, error) {
	if err := checkKind(kind); err != nil {
		return Pos{}, err
	}
	b, err := marshalLine(rec)
	if err != nil {
		return Pos{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rel := s.logPath(kind, at)
	path := filepath.Join(s.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return Pos{}, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return Pos{}, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return Pos{}, err
	}
	off := st.Size()
	if _, err := f.Write(b); err != nil {
		f.Close()
		return Pos{}, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return Pos{}, err
	}
	if err := f.Close(); err != nil {
		return Pos{}, err
	}
	return Pos{File: rel, Off: off + int64(len(b))}, nil
}

func marshalLine(rec any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(rec); err != nil {
		return nil, err
	}
	return b.Bytes(), nil // Encode ends with one '\n'
}

// Files lists a kind's log files, oldest first, as paths relative to the folder.
func (s *Store) Files(kind string) ([]string, error) {
	if err := checkKind(kind); err != nil {
		return nil, err
	}
	ents, err := os.ReadDir(filepath.Join(s.dir, kind))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
			out = append(out, kind+"/"+e.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

// Replay reads every record of a kind in order. A torn last line (a crash in
// the middle of a write) is cut off and noted; a broken line anywhere else is an
// error.
func (s *Store) Replay(kind string, fn func(line []byte) error) error {
	files, err := s.Files(kind)
	if err != nil {
		return err
	}
	for i, rel := range files {
		if err := s.replayFile(rel, 0, i == len(files)-1, fn); err != nil {
			return err
		}
	}
	return nil
}

// ReplayFrom reads from a Pos to the end (the file it names, then the later
// ones). It is how a snapshot is followed by the log tail.
func (s *Store) ReplayFrom(kind string, p Pos, fn func(line []byte) error) error {
	files, err := s.Files(kind)
	if err != nil {
		return err
	}
	start := sort.SearchStrings(files, p.File)
	if start == len(files) || files[start] != p.File {
		// The file is gone (rotation): replay what is left from the start.
		start, p = 0, Pos{}
	}
	for i := start; i < len(files); i++ {
		off := int64(0)
		if files[i] == p.File {
			off = p.Off
		}
		if err := s.replayFile(files[i], off, i == len(files)-1, fn); err != nil {
			return err
		}
	}
	return nil
}

// SkippedTail is how many bytes of an unterminated tail a read-only replay
// skipped. The hub recovers the torn line; a reader only reports it.
func (s *Store) SkippedTail() int64 { return s.skipped }

// LastPos is where the next append of a kind will go (the end of its last file).
func (s *Store) LastPos(kind string) (Pos, error) {
	files, err := s.Files(kind)
	if err != nil || len(files) == 0 {
		return Pos{}, err
	}
	rel := files[len(files)-1]
	st, err := os.Stat(filepath.Join(s.dir, filepath.FromSlash(rel)))
	if err != nil {
		return Pos{}, err
	}
	return Pos{File: rel, Off: st.Size()}, nil
}

// replayFile reads one file from off. Only the last file may end in a torn line.
func (s *Store) replayFile(rel string, off int64, last bool, fn func([]byte) error) error {
	path := filepath.Join(s.dir, filepath.FromSlash(rel))
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	if off > 0 {
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			return err
		}
	}
	rd := bufio.NewReader(f)
	pos := off
	lineNo := 0
	for {
		line, err := rd.ReadBytes('\n')
		if err == io.EOF {
			if len(line) == 0 {
				return nil
			}
			if !last {
				return fmt.Errorf("%s: a partial line at %d in a file that is not the last", rel, pos)
			}
			if s.readOnly {
				// The hub is probably writing it right now: skip it, count it,
				// and never cut it.
				s.skipped += int64(len(line))
				return nil
			}
			return s.cutTorn(rel, pos, int64(len(line)))
		}
		if err != nil {
			return err
		}
		lineNo++
		if err := fn(bytes.TrimSuffix(line, []byte("\n"))); err != nil {
			return fmt.Errorf("%s:%d: %w", rel, lineNo, err)
		}
		pos += int64(len(line))
	}
}

// cutTorn removes a torn last line and notes it in torn.jsonl at the folder
// root. It never hides a torn line in the middle of a file.
func (s *Store) cutTorn(rel string, off, n int64) error {
	path := filepath.Join(s.dir, filepath.FromSlash(rel))
	if err := os.Truncate(path, off); err != nil {
		return fmt.Errorf("%s: cannot cut the torn last line: %w", rel, err)
	}
	note := map[string]any{"file": rel, "off": off, "bytes": n, "at": time.Now().UTC().Format(time.RFC3339)}
	b, _ := marshalLine(note)
	f, err := os.OpenFile(filepath.Join(s.dir, "torn.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("%s: cut the torn line but could not log it: %w", rel, err)
	}
	_, werr := f.Write(b)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}
