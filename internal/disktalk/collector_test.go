package disktalk

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type colEnv struct {
	t     *testing.T
	share string
	ns    string
	keys  Keys
	c     *Collector
	now   time.Time
	xid   [8]byte
}

func newColEnv(t *testing.T, mod func(*CollectorConfig)) *colEnv {
	e := &colEnv{t: t, share: t.TempDir(), keys: testKeys(), now: time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC), xid: [8]byte{1, 2, 3, 4, 5, 6, 7, 8}}
	e.ns = e.keys.Namespace("h\\u")
	if err := os.MkdirAll(filepath.Join(e.share, e.ns, "out"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := CollectorConfig{Dir: e.share, RecvDir: t.TempDir(), Keys: e.keys, Epoch: "ep", MinFree: -1, AckEvery: time.Nanosecond,
		Now: func() time.Time { return e.now }, Free: func(string) (int64, error) { return 1 << 40, nil }}
	if mod != nil {
		mod(&cfg)
	}
	c, err := NewCollector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.c = c
	return e
}

func gz(s string) []byte {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	w.Write([]byte(s))
	w.Close()
	return b.Bytes()
}

func (e *colEnv) put(name string, data []byte) string {
	e.now = e.now.Add(time.Second) // acks are rate limited by the (fake) clock
	p := filepath.Join(e.share, e.ns, "out", name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		e.t.Fatal(err)
	}
	return p
}

func (e *colEnv) chunk(idx, att int, payload []byte) string {
	f, _ := Seal(e.keys.Transfer(e.xid), Header{Kind: KindChunk, Flags: FlagGzip, XID: e.xid, Index: uint32(idx), Attempt: uint16(att)}, payload)
	return e.put(ChunkName(e.xid, uint32(idx), uint16(att)), f)
}

func (e *colEnv) manifest(chunks int, sha string) {
	m, _ := json.Marshal(Manifest{V: 1, XID: XIDString(e.xid), Job: 5, Src: "sql", Fmt: "csv", Chunks: chunks, SHA256: sha, Name: "sql-test", Rows: 3})
	f, _ := Seal(e.keys.Transfer(e.xid), Header{Kind: KindManifest, XID: e.xid, Index: ManifestIndex, Attempt: 1}, m)
	e.put(ManifestName(e.xid, 1), f)
}

func (e *colEnv) ack() ackXfer {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.share, e.ns, "in", AckName))
	if err != nil {
		e.t.Fatal(err)
	}
	_, pt, err := Open(e.keys.Ack(e.ns), b)
	if err != nil {
		e.t.Fatal(err)
	}
	var a ackFile
	json.Unmarshal(pt, &a)
	return a.X[XIDString(e.xid)]
}

// The dashboard's host view: what the collector has received.
func TestCollectorMetrics(t *testing.T) {
	var mu sync.Mutex
	var last Metrics
	e := newColEnv(t, func(c *CollectorConfig) {
		c.Metrics = func(m Metrics) { mu.Lock(); last = m; mu.Unlock() }
	})
	e.chunk(0, 1, gz("a,b\n1,2\n"))
	e.chunk(1, 1, gz("3,4\n"))
	e.c.Scan()
	mu.Lock()
	m := last
	mu.Unlock()
	if m.State != StateOK || m.Xfers != 1 || m.Chunks != 2 || m.Bytes == 0 {
		t.Errorf("metrics %+v", m)
	}
	// A missing shared folder is a down drive, not a silent zero.
	e.c.cfg.Dir = filepath.Join(e.share, "missing")
	e.c.Scan()
	mu.Lock()
	m = last
	mu.Unlock()
	if m.State != StateDown {
		t.Errorf("metrics of a missing folder: %+v", m)
	}
}

func TestCollectorOutOfOrderDuplicatesAndAssembly(t *testing.T) {
	e := newColEnv(t, nil)
	parts := [][]byte{gz("a,b\n1,2\n"), gz("3,4\n"), gz("5,6\n")}
	all := append(append(append([]byte(nil), parts[0]...), parts[1]...), parts[2]...)
	sum := fmt.Sprintf("%x", sha256.Sum256(all))
	e.chunk(2, 1, parts[2])
	e.c.Scan()
	if a := e.ack(); a.Upto != -1 || len(a.Have) != 1 || a.Have[0] != 2 {
		t.Errorf("after chunk 2: %+v", a)
	}
	e.chunk(0, 1, parts[0])
	e.chunk(0, 2, parts[0]) // a second attempt of the same chunk: the first good one is kept
	e.c.Scan()
	if a := e.ack(); a.Upto != 0 || len(a.Have) != 1 {
		t.Errorf("after chunk 0: %+v", a)
	}
	e.manifest(3, sum)
	e.chunk(1, 1, parts[1])
	e.c.Scan()
	a := e.ack()
	if !a.Done || a.Upto != 2 || !a.Man {
		t.Fatalf("not done: %+v", a)
	}
	r, err := e.c.Find("5")
	if err != nil || !r.Done {
		t.Fatalf("%+v %v", r, err)
	}
	b, _ := os.ReadFile(r.Output)
	if !bytes.Equal(b, all) || !strings.HasSuffix(r.Output, "sql-test.csv.gz") {
		t.Errorf("output %s differs or is misnamed", r.Output)
	}
	if left, _ := filepath.Glob(filepath.Join(e.share, e.ns, "out", "*")); len(left) != 0 {
		t.Errorf("left in out: %v", left)
	}
	// Find by xid prefix, and a drop.
	if _, err := e.c.Find(XIDString(e.xid)[:6]); err != nil {
		t.Error(err)
	}
	if err := e.c.Drop("5"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.Output); err == nil {
		t.Error("drop left the output")
	}
}

func TestCollectorRejectsWrongKeyTamperedAndPartialFiles(t *testing.T) {
	e := newColEnv(t, nil)
	// Wrong key: sealed for another transfer id.
	other := [8]byte{9, 9, 9}
	f, _ := Seal(e.keys.Transfer(other), Header{Kind: KindChunk, XID: e.xid, Index: 0, Attempt: 1}, gz("x\n"))
	p := e.put(ChunkName(e.xid, 0, 1), f)
	e.c.Scan() // not yet stale: left alone
	if _, err := os.Stat(p); err != nil {
		t.Fatal("a file that does not open was removed at once")
	}
	e.now = e.now.Add(3 * time.Minute) // stale
	e.c.Scan()
	if _, err := os.Stat(p); err == nil {
		t.Error("the bad file stays in out")
	}
	if a := e.ack(); len(a.Bad) != 1 || a.Bad[0] != 0 {
		t.Errorf("ack %+v", a)
	}
	if bad, _ := filepath.Glob(filepath.Join(e.c.cfg.RecvDir, XIDString(e.xid), "bad", "*")); len(bad) != 1 {
		t.Error("the bad file was not kept for diagnosis")
	}
	// A partial file that is still growing is left alone; a good one then arrives.
	full, _ := Seal(e.keys.Transfer(e.xid), Header{Kind: KindChunk, XID: e.xid, Index: 0, Attempt: 2}, gz("ok\n"))
	pp := e.put(ChunkName(e.xid, 0, 2), full[:40])
	e.c.Scan()
	e.now = e.now.Add(10 * time.Second)
	e.c.Scan()
	if _, err := os.Stat(pp); err != nil {
		t.Fatal("a partial file was removed after 10 s")
	}
	os.WriteFile(pp, full, 0o600)
	e.c.Scan()
	if a := e.ack(); a.Upto != 0 || len(a.Bad) != 0 {
		t.Errorf("after the good attempt: %+v", a)
	}
	// A file that is not ours is ignored and removed after the stale time.
	junk := e.put("random.gdk", []byte("junk"))
	e.c.Scan()
	e.now = e.now.Add(time.Hour)
	e.c.Scan()
	if _, err := os.Stat(junk); err == nil {
		t.Error("junk stays in out")
	}
}

func TestCollectorShaMismatchAsksAgain(t *testing.T) {
	e := newColEnv(t, nil)
	e.chunk(0, 1, gz("a\n"))
	e.manifest(1, strings.Repeat("0", 64))
	e.c.Scan()
	a := e.ack()
	if a.Done || len(a.Bad) != 1 || a.Upto != -1 {
		t.Errorf("a wrong sha256 must ask for every chunk again: %+v", a)
	}
}

func TestCollectorProbeJournalAndLowSpace(t *testing.T) {
	e := newColEnv(t, nil)
	pl, _ := json.Marshal(map[string]any{"t": e.now.Add(-4 * time.Second).UTC().Format(time.RFC3339Nano)})
	f, _ := Seal(e.keys.Probe(e.ns), Header{Kind: KindProbe}, pl)
	pp := e.put(ProbeName("0a1b2c3d"), f)
	e.c.Scan()
	if d := e.c.Probes(); len(d) != 1 || d[0] != 5*time.Second {
		t.Errorf("probe delays %v", d)
	}
	if _, err := os.Stat(pp); err == nil {
		t.Error("the probe file stays")
	}
	// The journal survives a restart: a second collector knows chunk 0 is in.
	e.chunk(0, 1, gz("a\n"))
	e.c.Scan()
	c2, err := NewCollector(CollectorConfig{Dir: e.share, RecvDir: e.c.cfg.RecvDir, Keys: e.keys, Now: func() time.Time { return e.now }, MinFree: -1})
	if err != nil {
		t.Fatal(err)
	}
	if l := c2.List(); len(l) != 1 || l[0].Upto != 0 {
		t.Errorf("journal: %+v", l)
	}
	// Low free space: a new transfer's chunks stay in out\.
	low := newColEnv(t, func(c *CollectorConfig) {
		c.MinFree = 1 << 30
		c.Free = func(string) (int64, error) { return 1 << 20, nil }
	})
	p := low.chunk(0, 1, gz("a\n"))
	low.c.Scan()
	if _, err := os.Stat(p); err != nil {
		t.Error("a chunk was taken although the host is low on space")
	}
}
