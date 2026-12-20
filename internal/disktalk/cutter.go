package disktalk

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"os"
	"path/filepath"
	"strings"
)

// Output formats.
const (
	FmtCSV   = "csv"
	FmtJSONL = "jsonl"
	FmtText  = "text"
)

// ErrRowTooLarge is returned when one row does not fit in the largest chunk.
var ErrRowTooLarge = errors.New("row too large for the disk path")

// ErrJobMax is returned when a transfer passes the per-transfer cap.
var ErrJobMax = errors.New("result larger than -disk-job-max; filter or split it")

// ChunkInfo describes a cut chunk (kept in the transfer's state).
type ChunkInfo struct {
	Idx   int `json:"i"`
	Gz    int `json:"gz"`
	Plain int `json:"p"`
	Rows  int `json:"r"`
}

// CutterConfig sets a cutter up.
type CutterConfig struct {
	Dir     string // staging folder of the transfer
	Format  string
	Cols    []string
	SizeFor func(first bool) int // compressed size to aim for
	MaxRow  int                  // a row larger than this fails (default 16 MB)
	JobMax  int64                // compressed bytes of the whole transfer (0: none)
	// Free is checked before each chunk is written; it returns the free bytes of the
	// staging volume (nil: not checked) and MinFree is the least to leave.
	Free    func() (int64, error)
	MinFree int64
	// FlushEvery is how many plain bytes go in between looks at the compressed size
	// (default 64 KB); a chunk is at most one such step past its target.
	FlushEvery int
}

// Cutter turns rows into row-aligned gzip members, one staged file per chunk.
// Concatenated, the members are one valid .gz file, so the host's output is the
// chunks appended in order.
type Cutter struct {
	cfg     CutterConfig
	buf     bytes.Buffer
	gw      *gzip.Writer
	plainIn int // plain bytes in the open member
	sincePk int
	rows    int // rows in the open member
	chunks  []ChunkInfo
	total   hash.Hash // sha256 of the concatenated members
	totRows int64
	totPln  int64
	totGz   int64
	csvw    *csv.Writer
	csvBuf  bytes.Buffer
	started bool
	err     error
}

// NewCutter makes the staging folder and a cutter.
func NewCutter(cfg CutterConfig) (*Cutter, error) {
	if cfg.MaxRow <= 0 {
		cfg.MaxRow = 16 << 20
	}
	if cfg.FlushEvery <= 0 {
		cfg.FlushEvery = 64 << 10
	}
	if cfg.SizeFor == nil {
		cfg.SizeFor = func(bool) int { return 1 << 20 }
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return nil, err
	}
	c := &Cutter{cfg: cfg, total: sha256.New()}
	c.csvw = csv.NewWriter(&c.csvBuf)
	c.csvw.UseCRLF = false
	return c, nil
}

func (c *Cutter) open() {
	c.buf.Reset()
	c.gw, _ = gzip.NewWriterLevel(&c.buf, 6)
	c.plainIn, c.sincePk, c.rows = 0, 0, 0
	c.started = true
}

func (c *Cutter) write(b []byte) error {
	if !c.started {
		c.open()
	}
	if _, err := c.gw.Write(b); err != nil {
		return err
	}
	c.plainIn += len(b)
	c.sincePk += len(b)
	return nil
}

func (c *Cutter) maybeClose() error {
	if c.sincePk < c.cfg.FlushEvery {
		return nil
	}
	c.sincePk = 0
	if err := c.gw.Flush(); err != nil {
		return err
	}
	if c.buf.Len() >= c.cfg.SizeFor(len(c.chunks) == 0) {
		return c.closeMember()
	}
	return nil
}

func (c *Cutter) closeMember() error {
	if !c.started || c.plainIn == 0 {
		return nil
	}
	if err := c.gw.Close(); err != nil {
		return err
	}
	if c.cfg.Free != nil {
		if free, err := c.cfg.Free(); err == nil && free-int64(c.buf.Len()) < c.cfg.MinFree {
			return errors.New("the remote's local disk is nearly full; not cutting more")
		}
	}
	idx := len(c.chunks)
	if err := os.WriteFile(chunkStagePath(c.cfg.Dir, idx), c.buf.Bytes(), 0o600); err != nil {
		return err
	}
	c.total.Write(c.buf.Bytes())
	c.chunks = append(c.chunks, ChunkInfo{Idx: idx, Gz: c.buf.Len(), Plain: c.plainIn, Rows: c.rows})
	c.totGz += int64(c.buf.Len())
	c.totPln += int64(c.plainIn)
	c.started = false
	if c.cfg.JobMax > 0 && c.totGz > c.cfg.JobMax {
		return ErrJobMax
	}
	return nil
}

func chunkStagePath(dir string, idx int) string {
	return filepath.Join(dir, fmt.Sprintf("c%06d.gz", idx))
}

// ChunkStagePath is where chunk idx of a transfer waits for sending.
func ChunkStagePath(dir string, idx int) string { return chunkStagePath(dir, idx) }

func (c *Cutter) fail(err error) error {
	if c.err == nil {
		c.err = err
	}
	return c.err
}

// Header writes the format's header (csv column names, jsonl cols line). Call it
// once before the first row.
func (c *Cutter) Header() error {
	switch c.cfg.Format {
	case FmtCSV:
		if err := c.csvRecord(c.cfg.Cols); err != nil {
			return c.fail(err)
		}
	case FmtJSONL:
		b, _ := json.Marshal(map[string]any{"cols": c.cfg.Cols})
		if err := c.write(append(b, '\n')); err != nil {
			return c.fail(err)
		}
	}
	return nil
}

func (c *Cutter) csvRecord(rec []string) error {
	c.csvBuf.Reset()
	if err := c.csvw.Write(rec); err != nil {
		return err
	}
	c.csvw.Flush()
	return c.write(c.csvBuf.Bytes())
}

// Row adds one row. A row is never split across chunks.
func (c *Cutter) Row(vals []any) error {
	if c.err != nil {
		return c.err
	}
	var line []byte
	switch c.cfg.Format {
	case FmtCSV:
		rec := make([]string, len(vals))
		for i, v := range vals {
			rec[i] = cellText(v)
		}
		c.csvBuf.Reset()
		if err := c.csvw.Write(rec); err != nil {
			return c.fail(err)
		}
		c.csvw.Flush()
		line = c.csvBuf.Bytes()
	case FmtJSONL:
		b, err := json.Marshal(vals)
		if err != nil {
			return c.fail(err)
		}
		line = append(b, '\n')
	default:
		return c.fail(errors.New("Row on a text transfer"))
	}
	return c.add(line)
}

// Line adds one line of text (the text format).
func (c *Cutter) Line(s string) error {
	if c.err != nil {
		return c.err
	}
	return c.add([]byte(strings.TrimRight(s, "\r\n") + "\n"))
}

func (c *Cutter) add(line []byte) error {
	if len(line) > c.cfg.MaxRow {
		return c.fail(ErrRowTooLarge)
	}
	if err := c.write(line); err != nil {
		return c.fail(err)
	}
	c.rows++
	c.totRows++
	if err := c.maybeClose(); err != nil {
		return c.fail(err)
	}
	return nil
}

// Result is what a finished cut says.
type Result struct {
	Chunks []ChunkInfo
	Rows   int64
	Plain  int64
	Gz     int64
	SHA256 string // hex, of the concatenated members
}

// Finish closes the last member and returns the totals.
func (c *Cutter) Finish() (Result, error) {
	if c.err != nil {
		return Result{}, c.err
	}
	if !c.started && len(c.chunks) == 0 {
		c.open() // an empty result is still one (empty) member
		_ = c.write(nil)
		c.plainIn = 1 // closeMember skips an empty member
	}
	if err := c.closeMember(); err != nil {
		return Result{}, c.fail(err)
	}
	return Result{Chunks: c.chunks, Rows: c.totRows, Plain: c.totPln, Gz: c.totGz, SHA256: fmt.Sprintf("%x", c.total.Sum(nil))}, nil
}

func cellText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		return fmt.Sprintf("%v", x)
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return fmt.Sprint(x)
		}
		return string(b)
	}
}
