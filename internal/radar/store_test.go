package radar

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type rec struct {
	N    int    `json:"n"`
	Name string `json:"name"`
}

func openTemp(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, dir
}

// collect replays a kind into records.
func collect(t *testing.T, s *Store, kind string) []rec {
	t.Helper()
	var got []rec
	err := s.Replay(kind, func(line []byte) error {
		var r rec
		if err := json.Unmarshal(line, &r); err != nil {
			return err
		}
		got = append(got, r)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestAppendAndReplay(t *testing.T) {
	s, _ := openTemp(t)
	nov := time.Date(2026, 11, 30, 23, 0, 0, 0, time.UTC)
	dec := time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)
	for i, at := range []time.Time{nov, dec, dec.Add(time.Minute)} {
		if _, err := s.Append("runs", at, rec{N: i + 1, Name: "row"}); err != nil {
			t.Fatal(err)
		}
	}
	files, err := s.Files("runs")
	if err != nil || len(files) != 2 || files[0] != "runs/2026-11.jsonl" || files[1] != "runs/2026-12.jsonl" {
		t.Errorf("files = %v, %v", files, err)
	}
	got := collect(t, s, "runs")
	if len(got) != 3 || got[0].N != 1 || got[2].N != 3 {
		t.Errorf("replay = %v", got)
	}
	if _, err := s.Append("Bad Kind", dec, rec{}); err == nil {
		t.Error("a bad kind was accepted")
	}
}

func TestTornLastLineIsCut(t *testing.T) {
	s, dir := openTemp(t)
	at := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	for i := 1; i <= 2; i++ {
		if _, err := s.Append("runs", at, rec{N: i, Name: "row"}); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "runs", "2026-12.jsonl")
	before, _ := os.Stat(path)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"n":3,"name":"tor`)
	f.Close()

	if got := collect(t, s, "runs"); len(got) != 2 {
		t.Fatalf("replay = %v", got)
	}
	after, _ := os.Stat(path)
	if after.Size() != before.Size() {
		t.Errorf("the torn line was not cut: %d -> %d", before.Size(), after.Size())
	}
	note, _ := os.ReadFile(filepath.Join(dir, "torn.jsonl"))
	if !strings.Contains(string(note), "runs/2026-12.jsonl") {
		t.Errorf("the cut was not logged: %s", note)
	}

	// A partial line in a file that is not the last is an error, never hidden.
	if _, err := s.Append("runs", at.AddDate(0, 1, 0), rec{N: 4}); err != nil {
		t.Fatal(err)
	}
	f, _ = os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	f.WriteString(`{"n":5`)
	f.Close()
	err = s.Replay("runs", func([]byte) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "partial line") {
		t.Errorf("err = %v", err)
	}
}

func TestSnapshotThenTailEqualsReplay(t *testing.T) {
	s, _ := openTemp(t)
	at := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	var all []int
	for i := 1; i <= 2; i++ {
		if _, err := s.Append("runs", at, rec{N: i}); err != nil {
			t.Fatal(err)
		}
		all = append(all, i)
	}
	last, err := s.LastPos("runs")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveSnapshot(7, map[string]Pos{"runs": last}, []int{1, 2}); err != nil {
		t.Fatal(err)
	}
	for i := 3; i <= 5; i++ {
		if _, err := s.Append("runs", at, rec{N: i}); err != nil {
			t.Fatal(err)
		}
		all = append(all, i)
	}

	var got []int
	seq, pos, ok, err := s.LoadSnapshot(&got)
	if err != nil || !ok || seq != 7 || len(got) != 2 || got[1] != 2 {
		t.Fatalf("snapshot = %v %v %v %v", seq, pos, ok, err)
	}
	var tail []int
	if err := s.ReplayFrom("runs", pos["runs"], func(line []byte) error {
		var r rec
		if err := json.Unmarshal(line, &r); err != nil {
			return err
		}
		tail = append(tail, r.N)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got = append(got, tail...)
	if fmt.Sprint(got) != fmt.Sprint(all) {
		t.Errorf("snapshot+tail = %v, full replay = %v", got, all)
	}
	// No snapshot yet: not an error, just not found.
	fresh, _ := openTemp(t)
	var empty []int
	if _, _, ok, err := fresh.LoadSnapshot(&empty); ok || err != nil {
		t.Errorf("empty folder: ok=%v err=%v", ok, err)
	}
}

type cfg struct {
	TZ   string `json:"tz"`
	Note string `json:"note"`
}

func TestConfigAtomicAndAllOrNothing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config", "alerts.json")
	if err := SaveConfig(path, cfg{TZ: "UTC", Note: "v1"}); err != nil {
		t.Fatal(err)
	}
	var c cfg
	if err := LoadConfig(path, &c); err != nil || c.Note != "v1" {
		t.Fatalf("load = %+v, %v", c, err)
	}
	// A leftover temporary file from a killed writer is not the config.
	os.WriteFile(path+".tmp", []byte("{not json"), 0o600)
	if err := LoadConfig(path, &c); err != nil || c.Note != "v1" {
		t.Errorf("the tmp file mattered: %+v %v", c, err)
	}
	// A bad file changes nothing, and the error names the line.
	os.WriteFile(path, []byte("{\n  \"tz\": \"X\",\n  \"note\": 5\n}\n"), 0o600)
	err := LoadConfig(path, &c)
	if err == nil || c.Note != "v1" {
		t.Errorf("partial decode: %+v %v", c, err)
	}
	var ce *ConfigError
	if !errors.As(err, &ce) || ce.Line != 3 {
		t.Errorf("line: %v", err)
	}
	// A missing file is not an error.
	if err := LoadConfig(filepath.Join(dir, "missing.json"), &c); err != nil || c.Note != "v1" {
		t.Errorf("missing: %+v %v", c, err)
	}
	if err := SaveConfig(path, cfg{TZ: "Asia/Ho_Chi_Minh", Note: "v2"}); err != nil {
		t.Fatal(err)
	}
	if err := LoadConfig(path, &c); err != nil || c.Note != "v2" {
		t.Errorf("v2: %+v %v", c, err)
	}
}

func TestReadOnlyReplayReportsTheTail(t *testing.T) {
	s, dir := openTemp(t)
	at := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	if _, err := s.Append("runs", at, rec{N: 1}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "runs", "2026-12.jsonl")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"n":2`)
	f.Close()
	before, _ := os.Stat(path)
	s.Close()

	ro, err := OpenRead(dir)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	if err := ro.Replay("runs", func([]byte) error { n++; return nil }); err != nil {
		t.Fatal(err)
	}
	if n != 1 || ro.SkippedTail() == 0 {
		t.Errorf("n = %d, skipped = %d", n, ro.SkippedTail())
	}
	if after, _ := os.Stat(path); after.Size() != before.Size() {
		t.Error("the reader cut the tail")
	}
}

func TestSecondHubIsRefused(t *testing.T) {
	dir := t.TempDir()
	a, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); !errors.Is(err, ErrLocked) {
		t.Fatalf("second hub = %v, want ErrLocked", err)
	}
	a.Close()
	b, err := Open(dir)
	if err != nil {
		t.Fatalf("after close: %v", err)
	}
	b.Close()
}
