package disktalk

import (
	"crypto/sha256"
	"encoding/hex"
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
)

// CollectorConfig sets the host side up.
type CollectorConfig struct {
	Dir         string // the shared folder as the host sees it (G:\goui-disk)
	RecvDir     string // the receive area (%LOCALAPPDATA%\goui\disk\recv)
	Keys        Keys
	Epoch       string        // identifies this collector run (default: random)
	StaleAfter  time.Duration // an invalid file that has not grown for this long is bad (2 min)
	StaleDelete time.Duration // and deleted after this (30 min)
	MinFree     int64         // stop taking new transfers under this much free space (2 GB)
	AckEvery    time.Duration // at most this often while something changed (10 s)
	Keep        time.Duration // received results kept this long (7 days)
	Audit       func(event string, fields map[string]any)
	Metrics     func(Metrics) // the dashboard's view, if it is listening
	Now         func() time.Time
	Free        func(dir string) (int64, error)
	// RadarIngest applies a verified Radar transfer. Its returned sequence is
	// acknowledged separately from the transfer's byte-level disk ACK.
	RadarIngest func(source, path string) (int64, error)
}

func (c *CollectorConfig) fill() {
	if c.StaleAfter <= 0 {
		c.StaleAfter = 2 * time.Minute
	}
	if c.StaleDelete <= 0 {
		c.StaleDelete = 30 * time.Minute
	}
	if c.MinFree == 0 {
		c.MinFree = 2 << 30
	}
	if c.AckEvery <= 0 {
		c.AckEvery = 10 * time.Second
	}
	if c.Keep <= 0 {
		c.Keep = 7 * 24 * time.Hour
	}
	if c.Audit == nil {
		c.Audit = func(string, map[string]any) {}
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Free == nil {
		c.Free = freeBytes
	}
	if c.Epoch == "" {
		var b [4]byte
		_, _ = rand_Read(b[:])
		c.Epoch = hex.EncodeToString(b[:])
	}
}

// Manifest is what the helper sends after the last chunk.
type Manifest struct {
	V       int      `json:"v"`
	XID     string   `json:"xid"`
	Job     int      `json:"job"`
	Src     string   `json:"src"`
	Verb    string   `json:"verb"`
	Fmt     string   `json:"fmt"`
	Cols    []string `json:"cols"`
	Chunks  int      `json:"chunks"`
	Rows    int64    `json:"rows"`
	Plain   int64    `json:"plain"`
	Gz      int64    `json:"gz"`
	SHA256  string   `json:"sha256"`
	Redact  bool     `json:"redact"`
	Created string   `json:"created"`
	Name    string   `json:"name"`
}

// Recv is the host's journal of one transfer (recv\<xid>\state.json).
type Recv struct {
	XID          string      `json:"xid"`
	NS           string      `json:"ns"`
	Upto         int         `json:"upto"` // chunks 0..upto are in part.gz
	Have         []int       `json:"have,omitempty"`
	Bad          []int       `json:"bad,omitempty"`
	Man          *Manifest   `json:"man,omitempty"`
	Done         bool        `json:"done"`
	Output       string      `json:"output,omitempty"`
	First        time.Time   `json:"first"`
	Updated      time.Time   `json:"updated"`
	DoneAt       time.Time   `json:"done_at,omitempty"`
	Bytes        int64       `json:"bytes"`
	BadCount     map[int]int `json:"bad_count,omitempty"`
	Err          string      `json:"err,omitempty"`
	RadarApplied bool        `json:"radar_applied,omitempty"`
	RadarUpto    int64       `json:"radar_upto,omitempty"`
}

// Collector is the host side: it reads the sealed chunks that arrive in the shared
// folder, checks them, appends them to the result, and writes the ack file.
type Collector struct {
	cfg CollectorConfig

	mu      sync.Mutex
	recv    map[string]*Recv // by xid
	seen    map[string]fileSeen
	dirty   map[string]bool // namespaces whose ack must be rewritten
	lastAck map[string]time.Time
	radar   map[string]map[string]int64 // namespace -> source -> applied sequence
	probes  []time.Duration             // end-to-end delays of probes (the last few)
	kick    chan struct{}               // a change in the shared folder: scan now
	stop    chan struct{}
	wg      sync.WaitGroup
}

type fileSeen struct {
	size  int64
	since time.Time
}

// NewCollector loads the journals found in the receive area.
func NewCollector(cfg CollectorConfig) (*Collector, error) {
	cfg.fill()
	if cfg.RecvDir == "" {
		return nil, errors.New("disktalk: the receive folder is needed")
	}
	if err := os.MkdirAll(cfg.RecvDir, 0o700); err != nil {
		return nil, err
	}
	c := &Collector{cfg: cfg, recv: map[string]*Recv{}, seen: map[string]fileSeen{}, dirty: map[string]bool{}, lastAck: map[string]time.Time{},
		radar: map[string]map[string]int64{},
		kick:  make(chan struct{}, 1), stop: make(chan struct{})}
	ents, _ := os.ReadDir(cfg.RecvDir)
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(cfg.RecvDir, e.Name(), "state.json"))
		if err != nil {
			continue
		}
		var r Recv
		if json.Unmarshal(b, &r) == nil && r.XID != "" {
			c.recv[r.XID] = &r
			c.dirty[r.NS] = true
			if r.RadarApplied && r.Man != nil && r.Man.Src == "radar" {
				c.recordRadarAck(r.NS, r.Man.Verb, r.RadarUpto)
			}
		}
	}
	return c, nil
}

func (c *Collector) xdir(xid string) string { return filepath.Join(c.cfg.RecvDir, xid) }

func (c *Collector) saveRecv(r *Recv) error {
	r.Updated = c.cfg.Now()
	if err := os.MkdirAll(c.xdir(r.XID), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp := filepath.Join(c.xdir(r.XID), "state.tmp")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(c.xdir(r.XID), "state.json"))
}

// Start scans every interval in the background, and at once when the shared
// folder changes (ReadDirectoryChangesW on Windows). The timer stays as the
// fallback: a watch can be lost, and the folder may not exist yet.
func (c *Collector) Start(every time.Duration) {
	if every <= 0 {
		every = 2 * time.Second
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		watchDir(c.cfg.Dir, func() {
			select {
			case c.kick <- struct{}{}:
			default:
			}
		}, c.stop)
	}()
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			c.Scan()
			select {
			case <-c.stop:
				return
			case <-c.kick:
			case <-t.C:
			}
		}
	}()
}

// Close stops the background scan.
func (c *Collector) Close() {
	select {
	case <-c.stop:
	default:
		close(c.stop)
	}
	c.wg.Wait()
}

// Scan looks at every namespace folder once.
func (c *Collector) Scan() {
	nss, err := os.ReadDir(c.cfg.Dir)
	for _, ns := range nss {
		if !ns.IsDir() || len(ns.Name()) != 8 {
			continue
		}
		c.scanNS(ns.Name())
	}
	c.ingestRadar()
	c.expire()
	c.reportMetrics(err == nil)
}

func (c *Collector) recordRadarAck(ns, source string, upto int64) {
	if c.radar[ns] == nil {
		c.radar[ns] = map[string]int64{}
	}
	if upto > c.radar[ns][source] {
		c.radar[ns][source] = upto
		c.dirty[ns] = true
	}
}

func (c *Collector) ingestRadar() {
	if c.cfg.RadarIngest == nil {
		return
	}
	c.mu.Lock()
	var pending []*Recv
	for _, r := range c.recv {
		if r.Done && !r.RadarApplied && r.Man != nil && r.Man.Src == "radar" {
			cp := *r
			pending = append(pending, &cp)
		}
	}
	c.mu.Unlock()
	sort.Slice(pending, func(i, j int) bool { return pending[i].First.Before(pending[j].First) })
	for _, r := range pending {
		if r.Man.Verb != r.NS {
			c.cfg.Audit("radar.ingest_failed", map[string]any{"xid": r.XID, "err": "source does not match namespace"})
			continue
		}
		upto, err := c.cfg.RadarIngest(r.Man.Verb, r.Output)
		if err != nil {
			c.cfg.Audit("radar.ingest_failed", map[string]any{"xid": r.XID, "err": err.Error()})
			continue
		}
		c.mu.Lock()
		if current := c.recv[r.XID]; current != nil && !current.RadarApplied {
			current.RadarApplied, current.RadarUpto = true, upto
			if err := c.saveRecv(current); err != nil {
				current.RadarApplied, current.RadarUpto = false, 0
				c.cfg.Audit("radar.ingest_failed", map[string]any{"xid": r.XID, "err": err.Error()})
				c.mu.Unlock()
				continue
			}
			c.recordRadarAck(current.NS, r.Man.Verb, upto)
		}
		c.mu.Unlock()
		c.maybeAck(r.NS, true)
	}
}

// reportMetrics hands the receive state to the dashboard, if one is listening.
func (c *Collector) reportMetrics(dirOK bool) {
	if c.cfg.Metrics == nil {
		return
	}
	m := Metrics{State: StateOK}
	if !dirOK {
		m.State = StateDown
	}
	c.mu.Lock()
	for _, r := range c.recv {
		if r.Done {
			continue
		}
		m.Xfers++
		// Only the chunks in the assembled result: r.Bytes counts those, and
		// out-of-order ones (Have) are not in it.
		m.Chunks += int64(r.Upto + 1)
		m.Bytes += r.Bytes
	}
	c.mu.Unlock()
	c.cfg.Metrics(m)
}

func (c *Collector) scanNS(ns string) {
	out := filepath.Join(c.cfg.Dir, ns, "out")
	ents, err := os.ReadDir(out)
	if err != nil {
		return
	}
	// The in folder is made when out is first seen.
	_ = os.MkdirAll(filepath.Join(c.cfg.Dir, ns, "in"), 0o700)
	names := make([]string, 0, len(ents))
	for _, e := range ents {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".gdk") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, n := range names {
		c.handle(ns, filepath.Join(out, n), n)
	}
	c.maybeAck(ns, false)
}

func (c *Collector) markDirty(ns string) {
	c.mu.Lock()
	c.dirty[ns] = true
	c.mu.Unlock()
}

// handle processes one file of out\.
func (c *Collector) handle(ns, path, name string) {
	pn, ok := ParseName(name)
	now := c.cfg.Now()
	fi, err := os.Stat(path)
	if err != nil {
		return
	}
	// Remember when the size last changed, for the stale rules.
	c.mu.Lock()
	s := c.seen[path]
	if s.size != fi.Size() || s.since.IsZero() {
		s = fileSeen{fi.Size(), now}
		c.seen[path] = s
	}
	c.mu.Unlock()
	age := now.Sub(s.since)
	if !ok {
		if age > c.cfg.StaleDelete {
			c.drop(path)
		}
		return
	}
	var key []byte
	switch pn.Kind {
	case KindProbe:
		key = c.cfg.Keys.Probe(ns)
	default:
		key = c.cfg.Keys.Transfer(pn.XID)
	}
	data, err := os.ReadFile(path) // a sharing violation (still open on the client) means later
	if err != nil {
		return
	}
	h, pt, err := Open(key, data)
	switch {
	case errors.Is(err, ErrShort):
		if age > c.cfg.StaleDelete {
			c.markBad(ns, pn, path, "incomplete")
		}
		return
	case err != nil:
		if age >= c.cfg.StaleAfter {
			c.markBad(ns, pn, path, "does not open (wrong key or damaged)")
		}
		return
	}
	if h.Kind != pn.Kind || h.Index != pn.Index || h.Attempt != pn.Attempt || (pn.Kind != KindProbe && h.XID != pn.XID) {
		c.markBad(ns, pn, path, "name and header disagree")
		return
	}
	switch pn.Kind {
	case KindProbe:
		var p struct {
			T string `json:"t"`
		}
		if json.Unmarshal(pt, &p) == nil {
			if t, err := time.Parse(time.RFC3339Nano, p.T); err == nil {
				c.mu.Lock()
				c.probes = append(c.probes, now.Sub(t))
				if len(c.probes) > 10 {
					c.probes = c.probes[1:]
				}
				c.mu.Unlock()
			}
		}
		c.drop(path)
	case KindManifest:
		c.takeManifest(ns, pn, path, pt)
	case KindChunk:
		c.takeChunk(ns, pn, path, h, pt)
	}
}

func (c *Collector) drop(path string) {
	_ = os.Remove(path)
	c.mu.Lock()
	delete(c.seen, path)
	c.mu.Unlock()
}

func (c *Collector) markBad(ns string, pn ParsedName, path, why string) {
	if pn.Kind == KindProbe {
		c.drop(path)
		return
	}
	xs := XIDString(pn.XID)
	c.mu.Lock()
	r := c.recv[xs]
	if r == nil {
		r = &Recv{XID: xs, NS: ns, Upto: -1, First: c.cfg.Now()}
		c.recv[xs] = r
	}
	if pn.Kind == KindChunk {
		if r.BadCount == nil {
			r.BadCount = map[int]int{}
		}
		r.BadCount[int(pn.Index)]++
		if !containsInt(r.Bad, int(pn.Index)) {
			r.Bad = append(r.Bad, int(pn.Index))
		}
		if r.BadCount[int(pn.Index)] >= 3 {
			r.Err = "integrity: chunk " + strconv.Itoa(int(pn.Index)) + " failed three times (" + why + ")"
		}
	}
	c.saveRecv(r)
	c.mu.Unlock()
	// Keep it for diagnosis, out of out\.
	bad := filepath.Join(c.xdir(xs), "bad")
	_ = os.MkdirAll(bad, 0o700)
	if os.Rename(path, filepath.Join(bad, filepath.Base(path))) != nil {
		_ = os.Remove(path)
	}
	c.mu.Lock()
	delete(c.seen, path)
	c.mu.Unlock()
	c.markDirty(ns)
	c.maybeAck(ns, true)
}

func containsInt(s []int, v int) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func (c *Collector) getRecv(ns, xs string) (*Recv, bool) {
	r := c.recv[xs]
	if r == nil {
		if free, err := c.cfg.Free(c.cfg.RecvDir); err == nil && free < c.cfg.MinFree {
			return nil, false // leave it in out\ until there is room
		}
		r = &Recv{XID: xs, NS: ns, Upto: -1, First: c.cfg.Now()}
		c.recv[xs] = r
	}
	return r, true
}

func (c *Collector) takeManifest(ns string, pn ParsedName, path string, pt []byte) {
	var m Manifest
	if json.Unmarshal(pt, &m) != nil || m.XID != XIDString(pn.XID) || m.Chunks < 1 {
		c.markBad(ns, pn, path, "manifest unreadable")
		return
	}
	xs := m.XID
	c.mu.Lock()
	r, ok := c.getRecv(ns, xs)
	if !ok {
		c.mu.Unlock()
		return
	}
	if r.Man == nil {
		r.Man = &m
		c.saveRecv(r)
	}
	c.mu.Unlock()
	c.drop(path)
	c.markDirty(ns)
	c.tryFinish(xs)
	c.maybeAck(ns, true)
}

func (c *Collector) takeChunk(ns string, pn ParsedName, path string, h Header, pt []byte) {
	xs := XIDString(pn.XID)
	idx := int(pn.Index)
	c.mu.Lock()
	r, ok := c.getRecv(ns, xs)
	if !ok {
		c.mu.Unlock()
		return
	}
	if r.Done || idx <= r.Upto || containsInt(r.Have, idx) {
		c.mu.Unlock() // a duplicate attempt: keep the first good one
		c.drop(path)
		return
	}
	dir := c.xdir(xs)
	_ = os.MkdirAll(dir, 0o700)
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("c%06d", idx)), pt, 0o600); err != nil {
		c.mu.Unlock()
		return
	}
	r.Have = append(r.Have, idx)
	r.Bad = removeInt(r.Bad, idx)
	// Append every chunk that is now next in line.
	for {
		next := r.Upto + 1
		if !containsInt(r.Have, next) {
			break
		}
		cp := filepath.Join(dir, fmt.Sprintf("c%06d", next))
		b, err := os.ReadFile(cp)
		if err != nil {
			break
		}
		f, err := os.OpenFile(filepath.Join(dir, "part.gz"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			break
		}
		_, werr := f.Write(b)
		if werr == nil {
			werr = f.Sync()
		}
		f.Close()
		if werr != nil {
			break
		}
		r.Bytes += int64(len(b))
		r.Upto = next
		r.Have = removeInt(r.Have, next)
		_ = os.Remove(cp)
	}
	sort.Ints(r.Have)
	c.saveRecv(r)
	c.mu.Unlock()
	c.drop(path)
	c.markDirty(ns)
	c.tryFinish(xs)
	c.maybeAck(ns, r.Done)
}

func removeInt(s []int, v int) []int {
	out := s[:0:0]
	for _, x := range s {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}

// tryFinish checks the whole result once the manifest and every chunk are in.
func (c *Collector) tryFinish(xs string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.recv[xs]
	if r == nil || r.Done || r.Man == nil || r.Upto != r.Man.Chunks-1 {
		return
	}
	part := filepath.Join(c.xdir(xs), "part.gz")
	f, err := os.Open(part)
	if err != nil {
		return
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	f.Close()
	if err != nil {
		return
	}
	if hex.EncodeToString(h.Sum(nil)) != r.Man.SHA256 {
		// Should never happen with tags; ask for everything again.
		r.Err = "sha256 of the assembled result does not match the manifest; asked for every chunk again"
		_ = os.Remove(part)
		for i := 0; i < r.Man.Chunks; i++ {
			r.Bad = append(r.Bad, i)
		}
		r.Upto, r.Have, r.Bytes = -1, nil, 0
		c.saveRecv(r)
		c.cfg.Audit("recv.mismatch", map[string]any{"xid": xs, "job": r.Man.Job})
		return
	}
	name := safeName(r.Man.Name)
	if name == "" {
		name = "result-" + xs[:8]
	}
	out := filepath.Join(c.xdir(xs), name+"."+r.Man.Fmt+".gz")
	if err := os.Rename(part, out); err != nil {
		return
	}
	r.Done, r.Output, r.DoneAt, r.Err = true, out, c.cfg.Now(), ""
	c.saveRecv(r)
	c.cfg.Audit("recv.done", map[string]any{"xid": xs, "job": r.Man.Job, "rows": r.Man.Rows, "gz": r.Man.Gz, "sha256_ok": true, "output": out})
}

func safeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), ".")
}

// maybeAck writes the namespace's ack file when something changed (at most every
// AckEvery, or at once when force is set).
func (c *Collector) maybeAck(ns string, force bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.dirty[ns] {
		return
	}
	now := c.cfg.Now()
	if !force && now.Sub(c.lastAck[ns]) < c.cfg.AckEvery {
		return
	}
	free, _ := c.cfg.Free(c.cfg.RecvDir)
	a := ackFile{V: 1, Epoch: c.cfg.Epoch, T: now.UTC().Format(time.RFC3339), Free: free, X: map[string]ackXfer{}, Radar: c.radar[ns]}
	for xs, r := range c.recv {
		if r.NS != ns {
			continue
		}
		if r.Done && now.Sub(r.DoneAt) > 24*time.Hour {
			continue
		}
		have := append([]int(nil), r.Have...)
		a.X[xs] = ackXfer{Upto: r.Upto, Have: have, Bad: append([]int(nil), r.Bad...), Man: r.Man != nil, Done: r.Done}
	}
	b, _ := json.Marshal(a)
	file, err := Seal(c.cfg.Keys.Ack(ns), Header{Kind: KindAck}, b)
	if err != nil {
		return
	}
	in := filepath.Join(c.cfg.Dir, ns, "in")
	_ = os.MkdirAll(in, 0o700)
	tmp := filepath.Join(in, "ack.tmp")
	if os.WriteFile(tmp, file, 0o600) == nil && os.Rename(tmp, filepath.Join(in, AckName)) == nil {
		c.lastAck[ns] = now
		c.dirty[ns] = false
	}
}

// expire removes received results after Keep.
func (c *Collector) expire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.cfg.Now()
	for xs, r := range c.recv {
		if r.Done && now.Sub(r.DoneAt) > c.cfg.Keep && (r.Man == nil || r.Man.Src != "radar" || r.RadarApplied) {
			_ = os.RemoveAll(c.xdir(xs))
			delete(c.recv, xs)
			c.cfg.Audit("recv.delete", map[string]any{"xid": xs, "why": "retention"})
		}
	}
}

// ---- host views ----

// Item is one line of `goui disk ls`.
type Item struct {
	XID    string
	Job    int
	Name   string
	Fmt    string
	Chunks int
	Upto   int
	Have   int
	Bad    int
	Bytes  int64
	Gz     int64
	Rows   int64
	Done   bool
	Output string
	Err    string
}

// List returns the transfers the collector knows, newest first.
func (c *Collector) List() []Item {
	c.mu.Lock()
	defer c.mu.Unlock()
	var rs []*Recv
	for _, r := range c.recv {
		rs = append(rs, r)
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i].First.After(rs[j].First) })
	var out []Item
	for _, r := range rs {
		it := Item{XID: r.XID, Upto: r.Upto, Have: len(r.Have), Bad: len(r.Bad), Bytes: r.Bytes, Done: r.Done, Output: r.Output, Err: r.Err}
		if m := r.Man; m != nil {
			it.Job, it.Name, it.Fmt, it.Chunks, it.Gz, it.Rows = m.Job, m.Name, m.Fmt, m.Chunks, m.Gz, m.Rows
		}
		out = append(out, it)
	}
	return out
}

// Probes returns the end-to-end delays of the last probes.
func (c *Collector) Probes() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Duration(nil), c.probes...)
}

// Find returns the finished transfer for a job number or an xid (or xid prefix).
func (c *Collector) Find(id string) (*Recv, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var found []*Recv
	job, jerr := strconv.Atoi(strings.TrimPrefix(id, "#"))
	for _, r := range c.recv {
		if (jerr == nil && r.Man != nil && r.Man.Job == job) || (len(id) >= 4 && strings.HasPrefix(r.XID, strings.ToLower(id))) {
			found = append(found, r)
		}
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("no transfer %q here", id)
	case 1:
		cp := *found[0]
		return &cp, nil
	}
	sort.Slice(found, func(i, j int) bool { return found[i].First.After(found[j].First) })
	if jerr == nil {
		cp := *found[0] // the newest run of that job number
		return &cp, nil
	}
	return nil, fmt.Errorf("%q matches %d transfers; give more of the id", id, len(found))
}

// Drop deletes a received transfer and its journal.
func (c *Collector) Drop(id string) error {
	r, err := c.Find(id)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = os.RemoveAll(c.xdir(r.XID))
	delete(c.recv, r.XID)
	c.cfg.Audit("recv.delete", map[string]any{"xid": r.XID, "why": "drop"})
	return nil
}
