package disktalk

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
)

func readAllChunks(t *testing.T, dir string, res Result) ([]byte, []byte) {
	t.Helper()
	var all []byte
	for _, c := range res.Chunks {
		b, err := os.ReadFile(ChunkStagePath(dir, c.Idx))
		if err != nil {
			t.Fatal(err)
		}
		if len(b) != c.Gz {
			t.Errorf("chunk %d: %d bytes on disk, %d recorded", c.Idx, len(b), c.Gz)
		}
		all = append(all, b...)
	}
	zr, err := gzip.NewReader(bytes.NewReader(all)) // multistream: members concatenated
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return all, plain
}

func TestCutterCSVSplitsOnRowsAndConcatenates(t *testing.T) {
	dir := t.TempDir()
	c, err := NewCutter(CutterConfig{Dir: dir, Format: FmtCSV, Cols: []string{"id", "name", "note"}, SizeFor: func(bool) int { return 20 << 10 }})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Header(); err != nil {
		t.Fatal(err)
	}
	var want strings.Builder
	want.WriteString("id,name,note\n")
	for i := 0; i < 20000; i++ {
		note := fmt.Sprintf("line %d, with \"quotes\" and\nnewline %x", i, sha256.Sum256([]byte{byte(i), byte(i >> 8)}))
		if err := c.Row([]any{i, fmt.Sprintf("name-%d", i), note}); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&want, "%d,name-%d,\"line %d, with \"\"quotes\"\" and\nnewline %x\"\n", i, i, i, sha256.Sum256([]byte{byte(i), byte(i >> 8)}))
	}
	res, err := c.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Chunks) < 3 || res.Rows != 20000 {
		t.Fatalf("%d chunks, %d rows", len(res.Chunks), res.Rows)
	}
	all, plain := readAllChunks(t, dir, res)
	if string(plain) != want.String() {
		t.Errorf("decoded content differs (%d vs %d bytes)", len(plain), want.Len())
	}
	if fmt.Sprintf("%x", sha256.Sum256(all)) != res.SHA256 || res.Gz != int64(len(all)) || res.Plain != int64(len(plain)) {
		t.Error("totals do not match the files")
	}
	// Header only in chunk 0; every chunk is a whole gzip stream with whole rows.
	for _, ci := range res.Chunks {
		b, _ := os.ReadFile(ChunkStagePath(dir, ci.Idx))
		zr, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		p, _ := io.ReadAll(zr)
		hasHeader := strings.HasPrefix(string(p), "id,name,note\n")
		if hasHeader != (ci.Idx == 0) {
			t.Errorf("chunk %d header = %v", ci.Idx, hasHeader)
		}
		if !strings.HasSuffix(string(p), "\n") {
			t.Errorf("chunk %d ends inside a row", ci.Idx)
		}
		if ci.Gz > 20<<10+80<<10 { // a flush window past the target at most
			t.Errorf("chunk %d is %d bytes for a target of 20 KB", ci.Idx, ci.Gz)
		}
	}
}

func TestCutterJSONLAndText(t *testing.T) {
	dir := t.TempDir()
	c, _ := NewCutter(CutterConfig{Dir: dir, Format: FmtJSONL, Cols: []string{"a", "b"}})
	_ = c.Header()
	_ = c.Row([]any{1, "x"})
	_ = c.Row([]any{nil, "y\"z"})
	res, err := c.Finish()
	if err != nil {
		t.Fatal(err)
	}
	_, plain := readAllChunks(t, dir, res)
	if string(plain) != "{\"cols\":[\"a\",\"b\"]}\n[1,\"x\"]\n[null,\"y\\\"z\"]\n" {
		t.Errorf("jsonl = %q", plain)
	}
	dir2 := t.TempDir()
	c, _ = NewCutter(CutterConfig{Dir: dir2, Format: FmtText})
	_ = c.Line("first\r\n")
	_ = c.Line("second")
	res, _ = c.Finish()
	if _, plain := readAllChunks(t, dir2, res); string(plain) != "first\nsecond\n" {
		t.Errorf("text = %q", plain)
	}
}

func TestCutterLimits(t *testing.T) {
	c, _ := NewCutter(CutterConfig{Dir: t.TempDir(), Format: FmtJSONL, MaxRow: 100})
	if err := c.Row([]any{strings.Repeat("x", 200)}); err != ErrRowTooLarge {
		t.Errorf("oversized row: %v", err)
	}
	if err := c.Row([]any{1}); err != ErrRowTooLarge {
		t.Errorf("a failed cutter must stay failed: %v", err)
	}
	// The per-transfer cap fails the cut cleanly (random data does not compress).
	c, _ = NewCutter(CutterConfig{Dir: t.TempDir(), Format: FmtText, JobMax: 100 << 10, SizeFor: func(bool) int { return 64 << 10 }})
	var err error
	for i := 0; i < 4000 && err == nil; i++ {
		err = c.Line(fmt.Sprintf("%x%x%x", sha256.Sum256([]byte{byte(i), byte(i >> 8)}), sha256.Sum256([]byte{byte(i), 1}), sha256.Sum256([]byte{byte(i), 2})))
	}
	if err != ErrJobMax {
		t.Errorf("job max: %v", err)
	}
	// Low free space on the staging volume stops the cut.
	c, _ = NewCutter(CutterConfig{Dir: t.TempDir(), Format: FmtText, Free: func() (int64, error) { return 10, nil }, MinFree: 1 << 20})
	_ = c.Line("a")
	if _, err := c.Finish(); err == nil || !strings.Contains(err.Error(), "nearly full") {
		t.Errorf("low disk: %v", err)
	}
	// An empty result is one valid empty gzip.
	dir := t.TempDir()
	c, _ = NewCutter(CutterConfig{Dir: dir, Format: FmtCSV, Cols: []string{"a"}})
	_ = c.Header()
	res, err := c.Finish()
	if err != nil || res.Rows != 0 {
		t.Fatal(err, res)
	}
	if _, plain := readAllChunks(t, dir, res); string(plain) != "a\n" {
		t.Errorf("empty = %q", plain)
	}
}
