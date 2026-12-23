package disktalk

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type e2e struct {
	t       *testing.T
	share   string
	keys    Keys
	ns      string
	h       *Helper
	c       *Collector
	state   string
	recv    string
	auditMu sync.Mutex
	audit   []string
}

func (e *e2e) log(ev string, f map[string]any) {
	e.auditMu.Lock()
	e.audit = append(e.audit, ev)
	e.auditMu.Unlock()
}

func newE2E(t *testing.T, fs FS, mod func(*Config)) *e2e {
	t.Helper()
	e := &e2e{t: t, share: t.TempDir(), state: t.TempDir(), recv: t.TempDir(), keys: testKeys()}
	e.ns = e.keys.Namespace("host\\user")
	cfg := Config{Remote: e.share, StateDir: e.state, Keys: e.keys, Namespace: e.ns, FS: fs,
		Sizing: Sizing{Target: time.Second, Min: 4 << 10, Max: 8 << 10}, FlushEvery: 1 << 10,
		Drive:    DriveConfig{OpTimeout: 300 * time.Millisecond, Grace: 100 * time.Millisecond, ProbeStalled: []time.Duration{50 * time.Millisecond}, ProbeDown: []time.Duration{50 * time.Millisecond}},
		AckEvery: 30 * time.Millisecond, Retry: []time.Duration{20 * time.Millisecond, 40 * time.Millisecond},
		HostMinFree: -1, LocalMin: -1, Audit: e.log,
		Free: func(string) (int64, error) { return 1 << 40, nil }}
	if mod != nil {
		mod(&cfg)
	}
	var err error
	if e.h, err = NewHelper(cfg); err != nil {
		t.Fatal(err)
	}
	e.startCollector()
	t.Cleanup(func() { e.h.Close(); e.c.Close() })
	return e
}

func (e *e2e) startCollector() {
	c, err := NewCollector(CollectorConfig{Dir: e.share, RecvDir: e.recv, Keys: e.keys, AckEvery: 20 * time.Millisecond, MinFree: -1,
		StaleAfter: 150 * time.Millisecond, StaleDelete: time.Second, Audit: e.log, Free: func(string) (int64, error) { return 1 << 40, nil }})
	if err != nil {
		e.t.Fatal(err)
	}
	e.c = c
	c.Start(15 * time.Millisecond)
}

func (e *e2e) waitDone(job int, d time.Duration) Status {
	e.t.Helper()
	deadline := time.Now().Add(d)
	for {
		st, ok := e.h.Get(job)
		if ok && st.XS == XDone {
			return st
		}
		if ok && st.XS == XFailed {
			e.t.Fatalf("transfer failed: %s", st.Err)
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("not done after %v: %+v, collector %+v", d, st, e.c.List())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func testRows(n int) [][]any {
	rows := make([][]any, n)
	for i := range rows {
		rows[i] = []any{i, fmt.Sprintf("row-%d", i), fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprint(i))))}
	}
	return rows
}

func (e *e2e) check(job int, rows [][]any, st Status) {
	e.t.Helper()
	r, err := e.c.Find(fmt.Sprint(job))
	if err != nil || !r.Done {
		e.t.Fatalf("collector: %+v %v", r, err)
	}
	b, err := os.ReadFile(r.Output)
	if err != nil {
		e.t.Fatal(err)
	}
	if fmt.Sprintf("%x", sha256.Sum256(b)) != st.SHA {
		e.t.Error("sha256 of the received file differs from the helper's")
	}
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		e.t.Fatal(err)
	}
	plain, _ := io.ReadAll(zr)
	lines := strings.Split(strings.TrimRight(string(plain), "\n"), "\n")
	if len(lines) != len(rows)+1 || lines[0] != "id,name,hash" {
		e.t.Fatalf("%d lines", len(lines))
	}
	for i, row := range rows {
		want := fmt.Sprintf("%d,%s,%s", row[0], row[1], row[2])
		if lines[i+1] != want {
			e.t.Fatalf("row %d = %q, want %q", i, lines[i+1], want)
		}
	}
}

func TestEndToEndOverAHealthyFolder(t *testing.T) {
	e := newE2E(t, OSFS{}, nil)
	e.h.Start()
	rows := testRows(6000)
	tr, err := e.h.Export(Source{Job: 7, Family: "sql", Verb: "sql rpt", Format: FmtCSV, Cols: []string{"id", "name", "hash"}, Rows: rows, Redact: true})
	if err != nil {
		t.Fatal(err)
	}

	if len(tr.Chunks) < 3 {
		t.Fatalf("only %d chunks", len(tr.Chunks))
	}
	st := e.waitDone(7, 15*time.Second)
	if st.XC != st.XN || st.XB != st.XT || st.Rows != 6000 {
		t.Errorf("status %+v", st)
	}
	e.check(7, rows, st)
	// Nothing is left in out\ (the collector deletes what it consumed) and no probe/tmp files.
	left, _ := filepath.Glob(filepath.Join(e.share, e.ns, "out", "*"))
	if len(left) != 0 {
		t.Errorf("left in out: %v", left)
	}
	e.auditMu.Lock()
	joined := strings.Join(e.audit, ",")
	e.auditMu.Unlock()
	for _, ev := range []string{"disk.export", "disk.done", "recv.done"} {
		if !strings.Contains(joined, ev) {
			t.Errorf("audit lacks %s: %s", ev, joined)
		}
	}
}

func TestRadarDiskAckWaitsForHubAndSurvivesCollectorRestart(t *testing.T) {
	e := newE2E(t, OSFS{}, nil)
	e.c.Close()
	var permitted atomic.Bool
	ingest := func(source, path string) (int64, error) {
		if source != e.ns {
			return 0, fmt.Errorf("wrong source %q", source)
		}
		if !permitted.Load() {
			return 0, fmt.Errorf("hub unavailable")
		}
		if _, err := os.Stat(path); err != nil {
			return 0, err
		}
		return 7, nil
	}
	open := func() {
		t.Helper()
		c, err := NewCollector(CollectorConfig{Dir: e.share, RecvDir: e.recv, Keys: e.keys,
			AckEvery: 20 * time.Millisecond, MinFree: -1, RadarIngest: ingest,
			Free: func(string) (int64, error) { return 1 << 40, nil }})
		if err != nil {
			t.Fatal(err)
		}
		e.c = c
		c.Start(15 * time.Millisecond)
	}
	open()
	e.h.Start()
	if _, err := e.h.Export(Source{Job: 71, Family: "radar", Verb: e.ns, Format: FmtText,
		Text: `{"seq":7,"kind":"run"}`, Name: "radar-batch"}); err != nil {
		t.Fatal(err)
	}
	e.waitDone(71, 15*time.Second)
	if got := e.h.RadarAck(e.ns); got != 0 {
		t.Fatalf("disk completion acknowledged unprocessed Radar events: %d", got)
	}
	permitted.Store(true)
	deadline := time.Now().Add(5 * time.Second)
	for e.h.RadarAck(e.ns) != 7 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got := e.h.RadarAck(e.ns); got != 7 {
		t.Fatalf("missing Radar acknowledgement: %d", got)
	}
	e.c.Close()
	open()
	e.c.Scan()
	if got := e.c.radar[e.ns][e.ns]; got != 7 {
		t.Fatalf("collector did not restore applied cursor: %d", got)
	}
}

func TestEndToEndSurvivesStallsAndACollectorRestart(t *testing.T) {
	fs := newFakeFS()
	fs.createLag = 5 * time.Millisecond
	e := newE2E(t, fs, nil)
	e.h.Drive().cancel = func(threadHandle) { // the cancel frees a hung write
		fs.mu.Lock()
		fs.hang = ""
		fs.mu.Unlock()
		select {
		case <-fs.release:
		default:
			close(fs.release)
		}
	}
	e.h.Start()
	rows := testRows(8000)
	if _, err := e.h.Export(Source{Job: 9, Family: "sql", Format: FmtCSV, Cols: []string{"id", "name", "hash"}, Rows: rows}); err != nil {
		t.Fatal(err)
	}
	// Hang a write once; stop the collector in the middle and start another one.
	time.Sleep(100 * time.Millisecond)
	fs.mu.Lock()
	fs.hang = "write"
	fs.mu.Unlock()
	time.Sleep(500 * time.Millisecond)
	e.c.Close()
	e.startCollector() // reads the journal and the files again
	st := e.waitDone(9, 30*time.Second)
	e.check(9, rows, st)
}

// The dashboard's view: drive health, rate and the transfer totals.
func TestMetricsReportDriveAndTransfers(t *testing.T) {
	var mu sync.Mutex
	var last Metrics
	e := newE2E(t, OSFS{}, func(c *Config) {
		c.Metrics = func(m Metrics) { mu.Lock(); last = m; mu.Unlock() }
	})
	e.h.Start()
	tr, err := e.h.Export(Source{Job: 5, Family: "sql", Format: FmtCSV, Cols: []string{"id", "name", "hash"}, Rows: testRows(3000)})
	if err != nil {
		t.Fatal(err)
	}
	e.waitDone(5, 15*time.Second)
	// The counters are for what is in flight: they must have shown the whole
	// transfer at some point, and drop to zero when it ends.
	var maxChunks, maxBytes int64
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		m := last
		mu.Unlock()
		maxChunks, maxBytes = max(maxChunks, m.Chunks), max(maxBytes, m.Bytes)
		if m.Xfers == 0 && maxChunks > 0 {
			if m.KBs != 0 {
				t.Errorf("metrics at the end %+v, want no rate", m)
			}
			if maxChunks != int64(len(tr.Chunks)) || maxBytes != tr.Gz {
				t.Errorf("the metrics saw %d chunks / %d bytes, want %d / %d", maxChunks, maxBytes, len(tr.Chunks), tr.Gz)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the metrics never caught up: %+v", m)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// -disk-yield: the sender gives way while a screen request runs, and a little
// after it.
func TestYieldWaitsWhileBusy(t *testing.T) {
	busy := true
	e := newE2E(t, OSFS{}, func(c *Config) {
		c.Yield = func() bool { return busy }
		c.YieldHold = 10 * time.Millisecond
	})
	if d := e.h.yieldWait(); d <= 0 {
		t.Error("no wait while a screen request runs")
	}
	time.Sleep(20 * time.Millisecond)
	busy = false
	if d := e.h.yieldWait(); d != 0 {
		t.Errorf("still waiting %v after the hold", d)
	}
}

func TestSmallExportOvertakesABigOneBetweenChunks(t *testing.T) {
	e := newE2E(t, OSFS{}, func(c *Config) { c.Sizing = Sizing{Target: time.Second, Min: 4 << 10, Max: 4 << 10} })
	// Cut both before the sender starts, so the order is decided by class, not by timing.
	big := testRows(8000)
	if _, err := e.h.Export(Source{Job: 1, Family: "sql", Format: FmtCSV, Cols: []string{"id", "name", "hash"}, Rows: big, Class: 1}); err != nil {
		t.Fatal(err)
	}
	small := testRows(3)
	if _, err := e.h.Export(Source{Job: 2, Family: "ps", Format: FmtCSV, Cols: []string{"id", "name", "hash"}, Rows: small, Class: 0}); err != nil {
		t.Fatal(err)
	}
	_, c := e.h.next()
	if c == nil {
		t.Fatal("nothing to send")
	}
	st, _ := e.h.Get(2)
	if got := e.h.newestOf(2).Chunks[0].State; got != CWriting || st.XS != XSend {
		t.Errorf("the small interactive export was not first: chunk state %s", got)
	}
}

func TestWindowAndHostSilenceMakeATransferWait(t *testing.T) {
	// No collector acks: the window fills, the transfer waits for the host.
	e := newE2E(t, OSFS{}, func(c *Config) {
		c.Window = 8 << 10
		c.Sizing = Sizing{Target: time.Second, Min: 4 << 10, Max: 4 << 10}
	})
	e.c.Close() // no collector, no acks
	e.h.Start()
	if _, err := e.h.Export(Source{Job: 3, Family: "sql", Format: FmtCSV, Cols: []string{"id", "name", "hash"}, Rows: testRows(5000)}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, _ := e.h.Get(3)
		if st.XS == XWaitHost {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("never waited: %+v", st)
		}
		time.Sleep(20 * time.Millisecond)
	}
	files, _ := filepath.Glob(filepath.Join(e.share, e.ns, "out", "*.gdk"))
	var total int64
	for _, f := range files {
		fi, _ := os.Stat(f)
		total += fi.Size()
	}
	if total > 8<<10+(4<<10+2<<10) { // the window plus the chunk that crossed it
		t.Errorf("%d bytes written past a window of 8 KB", total)
	}
	for _, f := range files {
		if strings.Contains(f, "-man-") {
			t.Error("the manifest was written while chunks were still unsent")
		}
	}
	// The collector comes back (a new one: the first was closed): the transfer finishes.
	e.startCollector()
	e.waitDone(3, 20*time.Second)
}

// An ack can also come over the screen link (disk ack): it moves the sending
// window without waiting for the host's ack file.
func TestLinkAckMovesTheWindow(t *testing.T) {
	e := newE2E(t, OSFS{}, func(c *Config) {
		c.Window = 8 << 10
		c.Sizing = Sizing{Target: time.Second, Min: 4 << 10, Max: 4 << 10}
	})
	e.c.Close() // no ack file: only the link ack can move the window
	e.h.Start()
	if _, err := e.h.Export(Source{Job: 3, Family: "sql", Format: FmtCSV, Cols: []string{"id", "name", "hash"}, Rows: testRows(5000)}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if st, _ := e.h.Get(3); st.XS == XWaitHost {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the transfer never waited for the host")
		}
		time.Sleep(20 * time.Millisecond)
	}
	count := func() int {
		f, _ := filepath.Glob(filepath.Join(e.share, e.ns, "out", "x*.gdk"))
		n := 0
		for _, p := range f {
			if !strings.Contains(filepath.Base(p), "-man-") {
				n++
			}
		}
		return n
	}
	e.h.mu.Lock()
	last := -1
	for i, c := range e.h.newestLocked(3).Chunks {
		if c.State == CWritten || c.State == CAcked {
			last = i
		}
	}
	e.h.mu.Unlock()
	if last < 0 {
		t.Fatal("no chunk was written")
	}
	before := count()
	if err := e.h.AckUpto(3, last); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for count() <= before {
		if time.Now().After(deadline) {
			t.Fatalf("the sender did not resume after the link ack (%d files before)", before)
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.h.mu.Lock()
	for i := 0; i <= last; i++ {
		if st := e.h.newestLocked(3).Chunks[i].State; st != CAcked {
			t.Errorf("chunk %d is %s after the link ack", i, st)
		}
	}
	e.h.mu.Unlock()
}

func TestHelperRestartTurnsWritingBackToStaged(t *testing.T) {
	e := newE2E(t, OSFS{}, nil)
	tr, err := e.h.Export(Source{Job: 4, Family: "sql", Format: FmtCSV, Cols: []string{"id", "name", "hash"}, Rows: testRows(3000)})
	if err != nil {
		t.Fatal(err)
	}
	if _, c := e.h.next(); c == nil || c.State != CWriting {
		t.Fatal("no chunk taken")
	}
	// A second helper on the same state folder = a restart.
	h2, err := NewHelper(Config{Remote: e.share, StateDir: e.state, Keys: e.keys, Namespace: e.ns})
	if err != nil {
		t.Fatal(err)
	}
	defer h2.Close()
	t2 := h2.newestOf(4)
	if t2 == nil || t2.XID != tr.XID || t2.Chunks[0].State != CStaged || t2.Chunks[0].Attempt != 2 {
		t.Errorf("after restart: %+v", t2)
	}
	// A transfer that was still being cut is failed ("producer lost") and keeps its chunks.
	e.h.mu.Lock()
	e.h.xfers[tr.XID].State = XCutting
	e.h.save(e.h.xfers[tr.XID])
	e.h.mu.Unlock()
	h3, _ := NewHelper(Config{Remote: e.share, StateDir: e.state, Keys: e.keys, Namespace: e.ns})
	defer h3.Close()
	if t3 := h3.newestOf(4); t3.State != XFailed || !strings.Contains(t3.Err, "producer lost") || len(t3.Chunks) == 0 {
		t.Errorf("lost producer: %+v", t3)
	}
}

func (h *Helper) newestOf(job int) *Transfer {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.newestLocked(job)
}
