package radar

import (
	"encoding/gob"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
)

// A snapshot is the in-memory index written with gob (standard library), plus
// where in each log it stopped. Starting up is: load the newest snapshot, then
// replay the log tail from those positions. Without a snapshot a full replay
// takes a second or two per year of data; with one, a fraction of a second.

// snapshotHeader is what a snapshot remembers about the logs it covers.
type snapshotHeader struct {
	Seq uint64
	Pos map[string]Pos
}

// SaveSnapshot writes v and the log positions it covers. The file goes to a
// temporary name first, is flushed, and is renamed: a crash leaves the old
// snapshot or the new one, never half of each.
func (s *Store) SaveSnapshot(seq uint64, pos map[string]Pos, v any) (string, error) {
	dir := filepath.Join(s.dir, "snapshot")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := fmt.Sprintf("radar-%06d.gob", seq)
	tmp := filepath.Join(dir, name+".tmp")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	enc := gob.NewEncoder(f)
	err = enc.Encode(snapshotHeader{Seq: seq, Pos: pos})
	if err == nil {
		err = enc.Encode(v)
	}
	if err != nil {
		f.Close()
		os.Remove(tmp)
		return "", err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	final := filepath.Join(dir, name)
	if err := os.Rename(tmp, final); err != nil {
		return "", err
	}
	return final, nil
}

// MaxSnapshotSeq is the highest snapshot sequence number on disk (0 if none).
func (s *Store) MaxSnapshotSeq() uint64 {
	ents, err := os.ReadDir(filepath.Join(s.dir, "snapshot"))
	if err != nil {
		return 0
	}
	var max uint64
	for _, e := range ents {
		var n uint64
		if _, err := fmt.Sscanf(e.Name(), "radar-%d.gob", &n); err == nil && n > max {
			max = n
		}
	}
	return max
}

// LoadSnapshot decodes the newest snapshot that is readable into v (a non-nil
// pointer of the type that was saved). A corrupt newest file falls back to the
// one before it.
func (s *Store) LoadSnapshot(v any) (seq uint64, pos map[string]Pos, ok bool, err error) {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Ptr || rv.IsNil() {
		return 0, nil, false, errors.New("radar: LoadSnapshot needs a non-nil pointer")
	}
	ents, err := os.ReadDir(filepath.Join(s.dir, "snapshot"))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil, false, nil
	}
	if err != nil {
		return 0, nil, false, err
	}
	var names []string
	for _, e := range ents {
		n := e.Name()
		if !e.IsDir() && strings.HasPrefix(n, "radar-") && strings.HasSuffix(n, ".gob") {
			names = append(names, n)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	for _, n := range names {
		f, err := os.Open(filepath.Join(s.dir, "snapshot", n))
		if err != nil {
			continue
		}
		dec := gob.NewDecoder(f)
		var h snapshotHeader
		tmp := reflect.New(rv.Elem().Type())
		if dec.Decode(&h) == nil && dec.Decode(tmp.Interface()) == nil {
			f.Close()
			rv.Elem().Set(tmp.Elem())
			return h.Seq, h.Pos, true, nil
		}
		f.Close()
	}
	return 0, nil, false, nil
}
