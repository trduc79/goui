package disktalk

import (
	"crypto/rand"
	"encoding/hex"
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

// The bench (Phase D0, docs/plan-disktalk.md 17): the numbers the design is
// built on - the latency of one file operation, the throughput at several block
// sizes and with several files at once, and the cost of a listing - measured on
// the real redirected drive. It writes only under its own folder on the share
// and deletes what it made, through the drive worker like everything else.
//
// What it cannot measure from this side is printed as a note: the end-to-end
// delay and a disconnect need the host, and the drive's own type is best checked
// on the host.

// BenchConfig sets one measurement run.
type BenchConfig struct {
	Dir    string // the shared folder as this machine sees it (\\tsclient\G\goui-disk)
	Size   int64  // bytes per throughput file (64 MB)
	Tries  int    // tries per latency measurement (20)
	Block  int    // bytes per WriteFile for the throughput with one file (1 MB)
	Streams []int // files written at once (1, 2, 4)
	Through bool  // also measure FILE_FLAG_WRITE_THROUGH when the platform has it
	Keep    bool  // keep the test folder
	OpTimeout time.Duration
	Grace     time.Duration // after a deadline, how long a blocked call may take to return
	FS        FS
}

func (c *BenchConfig) fill() {
	if c.Size <= 0 {
		c.Size = 64 << 20
	}
	if c.Tries <= 0 {
		c.Tries = 20
	}
	if c.Block <= 0 {
		c.Block = 1 << 20
	}
	if len(c.Streams) == 0 {
		c.Streams = []int{1, 2, 4}
	}
	if c.OpTimeout <= 0 {
		c.OpTimeout = 90 * time.Second
	}
	if c.FS == nil {
		c.FS = OSFS{}
	}
}

// BenchStat is one latency measurement.
type BenchStat struct {
	Name           string
	N              int
	Median, P95, Max time.Duration
	Err            string
}

// BenchRate is one throughput measurement.
type BenchRate struct {
	Name  string
	Bytes int64
	Dur   time.Duration
}

// MBps is the measured rate in megabytes per second.
func (r BenchRate) MBps() float64 {
	if r.Dur <= 0 {
		return 0
	}
	return float64(r.Bytes) / r.Dur.Seconds() / (1 << 20)
}

// BenchReport is everything one run measured.
type BenchReport struct {
	Root  string
	State string // the drive's state at the end (ok, slow, stalled, down)
	KBps  int    // its last rate estimate
	Stuck int    // abandoned workers
	Stats []BenchStat
	Rates []BenchRate
	Notes []string
}

func hexRand() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func percentiles(ds []time.Duration) (med, p95, max time.Duration) {
	s := append([]time.Duration(nil), ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	if len(s) == 0 {
		return 0, 0, 0
	}
	med = s[len(s)/2]
	// Nearest rank: the ceil(0.95 n)th value, 1-based.
	i := (95*len(s)+99)/100 - 1
	if i < 0 {
		i = 0
	}
	if i >= len(s) {
		i = len(s) - 1
	}
	return med, s[i], s[len(s)-1]
}

// benchFS is what measuring needs beyond the transfer's FS (rule R7 keeps the
// transfer itself to create, write and read-small): listing, rename and delete,
// used only inside the bench's own folder.
type benchFS interface {
	FS
	List(path string) ([]string, error)
	Rename(oldp, newp string) error
	Remove(path string) error
}

func (OSFS) List(path string) ([]string, error) {
	ents, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(ents))
	for i, e := range ents {
		names[i] = e.Name()
	}
	return names, nil
}

func (OSFS) Rename(oldp, newp string) error { return os.Rename(oldp, newp) }
func (OSFS) Remove(path string) error       { return os.Remove(path) }

// throughFS is a file system that can create a file with FILE_FLAG_WRITE_THROUGH.
type throughFS interface{ CreateThrough(path string) (File, error) }

// throughWrap makes a Drive's creates write through.
type throughWrap struct {
	FS
	tc throughFS
}

func (w throughWrap) Create(path string) (File, error) { return w.tc.CreateThrough(path) }

// benchRun carries the state of one run.
type benchRun struct {
	cfg   BenchConfig
	rep   BenchReport
	drive *Drive
	fs    benchFS
	made  []string // files the run made, for the cleanup
	data  []byte   // one payload buffer, reused by every throughput run
}

func (b *benchRun) buf() []byte {
	if b.data == nil {
		b.data = make([]byte, b.cfg.Size)
	}
	return b.data
}

func (b *benchRun) path(name string) string { return join(b.rep.Root, name) }

// file makes a new file name and remembers it for the cleanup.
func (b *benchRun) file(tag string) string {
	p := b.path(fmt.Sprintf("%s-%s", tag, hexRand()))
	b.made = append(b.made, p)
	return p
}

// try runs fn n times on the drive worker and records the latencies. An
// operation can be faster than the clock's resolution, so a sample repeats it
// until the batch is measurable (at most 256 times) and keeps the average.
func (b *benchRun) try(name string, n int, fn func(i int) error) {
	var ds []time.Duration
	var lastErr error
	i := 0
	for len(ds) < n {
		for k := 1; ; k *= 4 {
			if k > 256 {
				k = 256
			}
			t0 := time.Now()
			for j := 0; j < k; j++ {
				if err := fn(i); err != nil {
					lastErr = err
					break
				}
				i++
			}
			d := time.Since(t0)
			if lastErr != nil {
				break
			}
			if d >= time.Millisecond || k == 256 {
				ds = append(ds, d/time.Duration(k))
				break
			}
		}
		if lastErr != nil {
			break
		}
	}
	st := BenchStat{Name: name, N: len(ds)}
	if lastErr != nil {
		st.Err = lastErr.Error()
	}
	if len(ds) > 0 {
		st.Median, st.P95, st.Max = percentiles(ds)
	}
	b.rep.Stats = append(b.rep.Stats, st)
}

// call runs one short operation on the control worker with a deadline.
func (b *benchRun) call(fn func() error) error {
	return b.drive.run(slotCtrl, b.cfg.OpTimeout, fn)
}

// latTry writes files of size bytes and records the create, write and close
// times. A close of a fast file can be under the clock's resolution, so a
// sample repeats the write (at most maxBatch times) until the average close is
// measurable.
func (b *benchRun) latTry(name string, size, maxBatch int) {
	var sc, sw, scl time.Duration
	n := 0
	for n < b.cfg.Tries {
		var bc, bw, bcl time.Duration
		batch := 0
		for batch < maxBatch && (batch == 0 || bcl/time.Duration(batch) == 0) {
			p := b.file("lat")
			lat, err := b.drive.WriteFileOn(slotCtrl, p, make([]byte, size))
			if err != nil {
				b.rep.Stats = append(b.rep.Stats, BenchStat{Name: "write " + name, N: n, Err: err.Error()})
				return
			}
			bc, bw, bcl = bc+lat.Create, bw+lat.Write, bcl+lat.Close
			batch++
		}
		sc += bc / time.Duration(batch)
		sw += bw / time.Duration(batch)
		scl += bcl / time.Duration(batch)
		n++
	}
	if n == 0 {
		return
	}
	d := time.Duration(n)
	for _, x := range []struct {
		name string
		d    time.Duration
	}{{"create " + name, sc / d}, {"write " + name, sw / d}, {"close " + name, scl / d}} {
		b.rep.Stats = append(b.rep.Stats, BenchStat{Name: x.name, N: n, Median: x.d, P95: x.d, Max: x.d})
	}
}

// rate writes one file of cfg.Size with a given block size and number of files
// at once, and records the throughput.
func (b *benchRun) rate(name string, block, streams int, through bool) {
	fs := b.cfg.FS
	if through {
		tc, ok := fs.(throughFS)
		if !ok {
			b.rep.Notes = append(b.rep.Notes, name+": FILE_FLAG_WRITE_THROUGH is not available here")
			return
		}
		fs = throughWrap{fs, tc}
	}
	d := NewDrive(fs, DriveConfig{OpTimeout: b.cfg.OpTimeout, IOBlock: block, Streams: streams})
	defer d.Close()
	data := b.buf()
	per := int64(len(data)) / int64(streams)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	paths := make([]string, streams)
	for i := range paths {
		paths[i] = b.file(fmt.Sprintf("rate%d", i))
	}
	t0 := time.Now()
	for i := 0; i < streams; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			lo := int64(i) * per
			if _, err := d.WriteFileOn(i, paths[i], data[lo:lo+per]); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	dur := time.Since(t0)
	if firstErr != nil {
		b.rep.Notes = append(b.rep.Notes, fmt.Sprintf("%s: %v", name, firstErr))
		return
	}
	if dur <= 0 {
		b.rep.Notes = append(b.rep.Notes, name+": too fast to measure on this clock")
		return
	}
	b.rep.Rates = append(b.rep.Rates, BenchRate{Name: name, Bytes: per * int64(streams), Dur: dur})
}

// RunBench measures the drive and returns the report. Nothing outside its own
// folder is touched.
func RunBench(cfg BenchConfig) (BenchReport, error) {
	cfg.fill()
	b := &benchRun{cfg: cfg, rep: BenchReport{Root: join(cfg.Dir, "goui-bench-"+hexRand())}}
	bfs, ok := cfg.FS.(benchFS)
	if !ok {
		return b.rep, errors.New("disktalk: this file system cannot be measured")
	}
	b.fs = bfs
	b.drive = NewDrive(cfg.FS, DriveConfig{OpTimeout: cfg.OpTimeout, Grace: cfg.Grace, IOBlock: cfg.Block})
	defer b.drive.Close()
	if err := b.drive.Stat(cfg.Dir); err != nil {
		return b.rep, fmt.Errorf("the shared folder %s is not reachable: %w", cfg.Dir, err)
	}
	if err := b.drive.MkdirAll(b.rep.Root); err != nil {
		b.cleanup()
		return b.rep, err
	}

	// Latencies of the small operations.
	b.try("stat root", cfg.Tries, func(int) error { return b.call(func() error { return b.fs.Stat(cfg.Dir) }) })
	b.try("mkdir", cfg.Tries, func(i int) error {
		p := b.path(fmt.Sprintf("d%d", i))
		b.made = append(b.made, p)
		return b.call(func() error { return b.fs.MkdirAll(p) })
	})
	b.try("create+close (empty)", cfg.Tries, func(i int) error {
		p := b.file("empty")
		lat, err := b.drive.WriteFileOn(slotCtrl, p, nil)
		if err == nil && i == 0 {
			b.rep.Notes = append(b.rep.Notes, fmt.Sprintf("empty file: create %s, close %s", fmtDur(lat.Create), fmtDur(lat.Close)))
		}
		return err
	})
	const small = 1 << 10
	kb := make([]byte, small)
	b.latTry("1 MB", 1<<20, 8)
	b.latTry("16 MB", 16<<20, 4)
	readPath := b.file("read")
	if _, err := b.drive.WriteFileOn(slotCtrl, readPath, kb); err != nil {
		b.rep.Stats = append(b.rep.Stats, BenchStat{Name: "read 1 KB", Err: err.Error()})
	} else {
		b.try("read 1 KB", cfg.Tries, func(int) error {
			return b.call(func() error { _, e := b.fs.ReadSmall(readPath, small); return e })
		})
	}
	b.try("rename", cfg.Tries, func(i int) error {
		p := b.file("ren")
		if _, err := b.drive.WriteFileOn(slotCtrl, p, nil); err != nil {
			return err
		}
		q := p + ".moved"
		b.made = append(b.made, q)
		return b.call(func() error { return b.fs.Rename(p, q) })
	})
	b.try("delete", cfg.Tries, func(i int) error {
		p := b.file("del")
		if _, err := b.drive.WriteFileOn(slotCtrl, p, nil); err != nil {
			return err
		}
		return b.call(func() error { return b.fs.Remove(p) })
	})

	// Listing cost: the call most likely to hang (plan 14.5).
	for _, n := range []int{10, 1000} {
		d := b.path(fmt.Sprintf("list%d", n))
		if err := b.drive.MkdirAll(d); err != nil {
			b.rep.Stats = append(b.rep.Stats, BenchStat{Name: fmt.Sprintf("list %d", n), Err: err.Error()})
			continue
		}
		for i := 0; i < n; i++ {
			p := join(d, fmt.Sprintf("f%04d", i))
			b.made = append(b.made, p)
			// Through the worker: a create on the redirector can block for minutes.
			if err := b.call(func() error {
				f, err := b.fs.Create(p)
				if err != nil {
					return err
				}
				return f.Close()
			}); err != nil {
				b.rep.Notes = append(b.rep.Notes, fmt.Sprintf("listing setup stopped after %d files: %v", i, err))
				break
			}
		}
		b.try(fmt.Sprintf("list %d entries", n), 5, func(int) error {
			return b.call(func() error { _, e := b.fs.List(d); return e })
		})
	}

	// Throughput: one file at several block sizes, then several files at once.
	for _, block := range []int{64 << 10, 256 << 10, 1 << 20, 4 << 20} {
		b.rate(fmt.Sprintf("1 file, %d KB blocks", block>>10), block, 1, false)
	}
	if cfg.Through {
		b.rate("1 file, 1 MB blocks, write through", 1<<20, 1, true)
	}
	for _, n := range cfg.Streams {
		if n == 1 {
			continue // already measured above
		}
		b.rate(fmt.Sprintf("%d files at once (1 MB blocks)", n), 1<<20, n, false)
	}
	b.rep.Notes = append(b.rep.Notes,
		"end-to-end delay: run `goui remote disk probe` here, then `goui disk ls` on the host",
		"disconnect: unplug or minimize the RDP client during a big write and see the helper log",
		"antivirus: the close times above include any scanning; an exclusion is an IT decision",
		"the drive is a redirector here; check on the host that G: is a local folder (not a network share)",
	)
	b.cleanup() // explicit, so its notes are in the returned report
	hi := b.drive.Health.Info()
	b.rep.State, b.rep.KBps, b.rep.Stuck = hi.State, int(hi.Rate/1024), hi.Stuck
	return b.rep, nil
}

// cleanup deletes what the run made, through the drive worker, newest first.
func (b *benchRun) cleanup() {
	if b.cfg.Keep {
		b.rep.Notes = append(b.rep.Notes, "kept: "+b.rep.Root)
		return
	}
	fails := 0
	count := func(err error) {
		// A file a measurement already removed (a delete or a rename) is gone,
		// not left behind.
		if err != nil && !IsPathNotFound(err) {
			fails++
		}
	}
	for i := len(b.made) - 1; i >= 0; i-- {
		count(b.call(func() error { return b.fs.Remove(b.made[i]) }))
	}
	// Folders last, deepest first.
	dirs := map[string]bool{b.rep.Root: true}
	for _, p := range b.made {
		for d := p[:strings.LastIndexAny(p, `\/`)]; len(d) > len(b.rep.Root); d = d[:strings.LastIndexAny(d, `\/`)] {
			dirs[d] = true
		}
	}
	list := make([]string, 0, len(dirs))
	for d := range dirs {
		list = append(list, d)
	}
	sort.Slice(list, func(i, j int) bool { return len(list[i]) > len(list[j]) })
	for _, d := range list {
		count(b.call(func() error { return b.fs.Remove(d) }))
	}
	if fails > 0 {
		b.rep.Notes = append(b.rep.Notes, fmt.Sprintf("%d paths could not be removed (the drive may be down); left behind: %s", fails, b.rep.Root))
	}
}

// fmtDur shows a duration with the precision it has: ms for a slow drive, µs
// for a fast folder, "-" for something under the clock's resolution.
func fmtDur(d time.Duration) string {
	switch {
	case d <= 0:
		return "-"
	case d < time.Millisecond:
		return d.Round(time.Microsecond).String()
	}
	return d.Round(time.Millisecond).String()
}

// fmtRate formats a rate row.
func fmtRate(r BenchRate) string {
	return fmt.Sprintf("%-38s %7.2f MB/s  (%d MB in %v)", r.Name, r.MBps(), r.Bytes>>20, r.Dur.Round(time.Millisecond))
}

// Print writes the report as a table.
func (r BenchReport) Print(w io.Writer) {
	fmt.Fprintf(w, "goui disk bench: %s\n\nlatency\n", r.Root)
	fmt.Fprintf(w, "  %-26s %5s %10s %10s %10s  %s\n", "operation", "n", "median", "p95", "max", "error")
	for _, s := range r.Stats {
		fmt.Fprintf(w, "  %-26s %5d %10s %10s %10s  %s\n", s.Name, s.N, fmtDur(s.Median),
			fmtDur(s.P95), fmtDur(s.Max), s.Err)
	}
	if len(r.Rates) > 0 {
		fmt.Fprintf(w, "\nthroughput (%d MB per run)\n", r.rateSize()>>20)
		for _, x := range r.Rates {
			fmt.Fprintln(w, "  "+fmtRate(x))
		}
	}
	if len(r.Notes) > 0 {
		fmt.Fprintf(w, "\nnotes\n")
		for _, n := range r.Notes {
			fmt.Fprintln(w, "  - "+n)
		}
	}
}

// rateSize is the size of one throughput run, from the first rate row.
func (r BenchReport) rateSize() int64 {
	if len(r.Rates) == 0 {
		return 0
	}
	return r.Rates[0].Bytes
}

// shortStat renames an operation for the compact summary.
func shortStat(s string) string {
	switch {
	case strings.HasPrefix(s, "create+close"):
		return "create"
	case strings.HasPrefix(s, "stat root"):
		return "stat"
	case strings.HasPrefix(s, "read 1 KB"):
		return "read1K"
	case strings.HasPrefix(s, "list 1000"):
		return "ls1k"
	case strings.HasPrefix(s, "list 10"):
		return "ls10"
	case strings.HasPrefix(s, "rename"):
		return "ren"
	case strings.HasPrefix(s, "delete"):
		return "del"
	}
	s = strings.ReplaceAll(s, " MB", "M")
	for a, b := range map[string]string{"write ": "w", "close ": "cl", "create ": "cr"} {
		s = strings.ReplaceAll(s, a, b)
	}
	return s
}

// shortRate renames a throughput row for the compact summary.
func shortRate(s string) string {
	switch {
	case strings.Contains(s, "write through"):
		return "thr"
	case strings.Contains(s, "files at once"):
		return strings.Fields(s)[0] + "f"
	case strings.Contains(s, "64 KB"):
		return "64K"
	case strings.Contains(s, "256 KB"):
		return "256K"
	case strings.Contains(s, "1024 KB"):
		return "1M"
	case strings.Contains(s, "4096 KB"):
		return "4M"
	}
	return s
}

func msText(d time.Duration) string {
	return strconv.FormatFloat(float64(d)/float64(time.Millisecond), 'f', 1, 64)
}

// Short is the compact summary, for a person who has to retype it into a chat:
// the rates, one latency line and the drive's state, in a few lines.
func (r BenchReport) Short() string {
	var b strings.Builder
	fmt.Fprintf(&b, "goui bench %s\n", filepath.Base(r.Root))
	if len(r.Rates) > 0 {
		var p []string
		for _, x := range r.Rates {
			p = append(p, fmt.Sprintf("%s=%.2f", shortRate(x.Name), x.MBps()))
		}
		fmt.Fprintf(&b, "rate MB/s: %s\n", strings.Join(p, " "))
	}
	var lat []string
	for _, s := range r.Stats {
		if s.N == 0 && s.Err == "" {
			continue
		}
		if s.Err != "" {
			lat = append(lat, shortStat(s.Name)+"=ERR")
			continue
		}
		lat = append(lat, fmt.Sprintf("%s=%s/%s", shortStat(s.Name), msText(s.Median), msText(s.P95)))
	}
	if len(lat) > 0 {
		fmt.Fprintf(&b, "lat ms med/p95: %s\n", strings.Join(lat, " "))
	}
	fmt.Fprintf(&b, "drive %s rate %d KB/s stuck %d\n", r.State, r.KBps, r.Stuck)
	return b.String()
}
