package disktalk

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"goui/internal/shellreq"
)

// Transfer states (plan 7.3).
const (
	XCutting  = "cut"
	XSend     = "send"
	XWaitHost = "waitHost"
	XSent     = "sent"
	XDone     = "done"
	XFailed   = "failed"
	XCancel   = "cancel"
	XExpired  = "expired"
)

// Chunk states.
const (
	CStaged  = "staged"
	CWriting = "writing"
	CWritten = "written"
	CAcked   = "acked"
	CBad     = "bad"
)

// XChunk is one chunk of a transfer.
type XChunk struct {
	ChunkInfo
	Attempt int       `json:"a"`
	State   string    `json:"s"`
	Next    time.Time `json:"next,omitempty"`
	Written time.Time `json:"w,omitempty"`
	Fails   int       `json:"f,omitempty"`
}

// Transfer is one export. It is persisted in xfer\<xid>.json at every change.
type Transfer struct {
	XID      string    `json:"xid"`
	Job      int       `json:"job"`
	Src      string    `json:"src"`
	Verb     string    `json:"verb,omitempty"`
	Fmt      string    `json:"fmt"`
	Name     string    `json:"name"`
	Cols     []string  `json:"cols,omitempty"`
	Class    int       `json:"class"`
	State    string    `json:"state"`
	Err      string    `json:"err,omitempty"`
	Chunks   []XChunk  `json:"chunks"`
	Rows     int64     `json:"rows"`
	Plain    int64     `json:"plain"`
	Gz       int64     `json:"gz"`
	SHA      string    `json:"sha256"`
	Redact   bool      `json:"redact"`
	Created  time.Time `json:"created"`
	Updated  time.Time `json:"updated"`
	DoneAt   time.Time `json:"done_at,omitempty"`
	Progress time.Time `json:"progress"` // last time a chunk was written or acked
	ManAtt   int       `json:"man_a"`    // next manifest attempt number
	ManState string    `json:"man_s"`    // "", written, acked
	ManAt    time.Time `json:"man_t,omitempty"`
	ManNext  time.Time `json:"man_next,omitempty"`

	manBusy bool // a manifest write is running (not saved)
}

// Config sets the helper side up. Zero values take the defaults of plan 7.9.
type Config struct {
	Remote    string // the shared folder as the remote sees it (\\tsclient\G\goui-disk)
	StateDir  string // the shell state folder; disk\stage and disk\xfer live under it
	Keys      Keys
	Namespace string // 8 hex digits, see Keys.Namespace
	FS        FS
	Drive     DriveConfig
	Sizing    Sizing

	Window      int64         // written but not acked (512 MB)
	AckEvery    time.Duration // 20 s
	AckWait     time.Duration // 30 min
	HostMinFree int64         // 2 GB
	JobMax      int64         // compressed bytes per transfer (2 GB)
	SpoolMax    int64         // all staging (5 GB)
	LocalMin    int64         // free bytes to keep on the remote's local volume (2 GB)
	Keep        time.Duration // staging kept after done/failed/cancel (72 h)
	GiveUp      time.Duration // no progress for this long: failed (6 h)
	Raw         bool          // -disk-raw: exports are not redacted
	Update      bool          // -disk-update: accept host uploads, and install them
	UploadDir   string        // where a pulled upload is staged (state/disk/uploads)
	UploadTotal int64         // all staged uploads together (1 GB)
	Queue       bool          // -disk-queue: run sealed requests from in\
	// QueueExec runs one queued request (op and argument, exactly as the screen
	// link would send them) through the helper's executor. Nil: nothing runs.
	QueueExec func(ctx context.Context, op uint8, arg string) ([]byte, error)
	// RemoteState reports locked or unlocked from inside the remote helper.
	RemoteState func() string
	RemoteHost  string
	// Install replaces a target (goui, plugin:<name>) with a verified upload and
	// says what it did. Nil: installing is refused.
	Install    func(target, path string) (string, error)
	Retry      []time.Duration
	FlushEvery int // see CutterConfig
	Streams    int // chunks written at once (1; at most 8)
	// Yield reports that something more urgent than the transfer is running (a
	// screen request): no new chunk starts, and no new block is written, while it
	// is true and for YieldHold after (2 s). Nil means never yield.
	Yield     func() bool
	YieldHold time.Duration

	Audit   func(event string, fields map[string]any)
	Metrics func(Metrics) // the dashboard's view, if it is listening
	Now     func() time.Time
	// Free returns the free bytes of the volume holding dir (tests replace it).
	Free func(dir string) (int64, error)
}

// Metrics is the disk path's state at one moment, handed to Config.Metrics so
// the dashboard can show the drive's health, rate and transfers.
type Metrics struct {
	State  string // off, unknown, ok, slow, stalled, down
	KBs    int    // measured write rate
	Xfers  int    // transfers in flight
	Chunks int64  // chunks written to the drive
	Bytes  int64  // compressed bytes written
	Stuck  int    // abandoned drive workers
	Err    string // last drive error code
}

func (c *Config) fill() {
	if c.Streams <= 0 {
		c.Streams = 1
	}
	if c.Streams > 8 {
		c.Streams = 8
	}
	if c.YieldHold <= 0 {
		c.YieldHold = 2 * time.Second
	}
	if c.FS == nil {
		c.FS = OSFS{}
	}
	if c.Sizing.Target == 0 {
		c.Sizing = DefaultSizing()
	}
	if c.UploadDir == "" {
		c.UploadDir = join(c.StateDir, "disk", "uploads")
	}
	if c.UploadTotal <= 0 {
		c.UploadTotal = 1 << 30
	}
	if c.Window <= 0 {
		c.Window = 512 << 20
	}
	if c.AckEvery <= 0 {
		c.AckEvery = 20 * time.Second
	}
	if c.AckWait <= 0 {
		c.AckWait = 30 * time.Minute
	}
	if c.HostMinFree == 0 {
		c.HostMinFree = 2 << 30
	}
	if c.JobMax <= 0 {
		c.JobMax = 2 << 30
	}
	if c.SpoolMax <= 0 {
		c.SpoolMax = 5 << 30
	}
	if c.LocalMin == 0 {
		c.LocalMin = 2 << 30
	}
	if c.Keep <= 0 {
		c.Keep = 72 * time.Hour
	}
	if c.GiveUp <= 0 {
		c.GiveUp = 6 * time.Hour
	}
	if len(c.Retry) == 0 {
		c.Retry = []time.Duration{10 * time.Second, 30 * time.Second, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute}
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
}

// Helper is the remote side: it cuts results into chunks and sends them over the
// drive in the background.
type Helper struct {
	cfg   Config
	drive *Drive

	mu        sync.Mutex
	xfers     map[string]*Transfer
	hostFree  int64 // from the ack, -1 unknown
	lastAck   time.Time
	ackEpoch  string
	radarAck  map[string]int64
	ackAt     time.Time // when the ack file was last read
	kick      chan struct{}
	stop      chan struct{}
	wg        sync.WaitGroup
	outDir    string
	inDir     string
	ackPath   string
	rootReady bool
	busy      []bool    // data streams that are writing
	yieldTill time.Time // no new writes before this

	queueLast  uint64 // the last queued request that ran
	queueEpoch string // the host's queue epoch
	queueLost  bool   // queue.json was missing at start
	badSeq     uint64 // the request being retried
	badCount   int    // rounds it could not be read
}

// NewHelper opens the state folder, loads unfinished transfers and returns a
// helper. Call Start to run the sender.
func NewHelper(cfg Config) (*Helper, error) {
	cfg.fill()
	if cfg.Remote == "" || cfg.StateDir == "" || cfg.Namespace == "" {
		return nil, errors.New("disktalk: remote folder, state folder and namespace are needed")
	}
	cfg.Drive.Streams = cfg.Streams
	h := &Helper{cfg: cfg, drive: NewDrive(cfg.FS, cfg.Drive), xfers: map[string]*Transfer{}, hostFree: -1,
		radarAck: map[string]int64{},
		kick:     make(chan struct{}, 1), stop: make(chan struct{}), busy: make([]bool, cfg.Streams)}
	if cfg.Yield != nil {
		h.drive.Gate = h.gate
	}
	h.outDir = join(cfg.Remote, cfg.Namespace, "out")
	h.inDir = join(cfg.Remote, cfg.Namespace, "in")
	h.ackPath = join(h.inDir, AckName)
	for _, d := range []string{h.stageRoot(), h.xferDir()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	h.load()
	h.loadQueue()
	return h, nil
}

// Drive is the helper's drive gate (for status and tests).
func (h *Helper) Drive() *Drive { return h.drive }

// Namespace is the stable, key-derived identity of this helper on the disk path.
func (h *Helper) Namespace() string { return h.cfg.Namespace }

func (h *Helper) stageRoot() string          { return join(h.cfg.StateDir, "disk", "stage") }
func (h *Helper) xferDir() string            { return join(h.cfg.StateDir, "disk", "xfer") }
func (h *Helper) stageDir(xid string) string { return join(h.stageRoot(), xid) }

func (h *Helper) save(t *Transfer) {
	t.Updated = h.cfg.Now()
	b, err := json.Marshal(t)
	if err != nil {
		return
	}
	tmp := join(h.xferDir(), t.XID+".tmp")
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, join(h.xferDir(), t.XID+".json"))
	}
}

// load reads the persisted transfers (plan 7.7): a chunk that was being written goes
// back to staged with the next attempt number; a transfer that was still being cut
// lost its producer and fails, keeping what was cut.
func (h *Helper) load() {
	ents, _ := os.ReadDir(h.xferDir())
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(join(h.xferDir(), e.Name()))
		if err != nil {
			continue
		}
		var t Transfer
		if json.Unmarshal(b, &t) != nil || t.XID == "" {
			continue
		}
		changed := false
		for i := range t.Chunks {
			if t.Chunks[i].State == CWriting {
				t.Chunks[i].State = CStaged
				t.Chunks[i].Attempt++
				changed = true
			}
		}
		if t.State == XCutting {
			t.State, t.Err, changed = XFailed, "producer lost (the helper restarted while the result was being cut)", true
		}
		h.xfers[t.XID] = &t
		if changed {
			h.save(&t)
		}
	}
}

// Start runs the sender (and the request queue, when it is on) in the background.
func (h *Helper) Start() {
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		h.loop()
	}()
	if h.cfg.Queue {
		h.wg.Add(1)
		go func() {
			defer h.wg.Done()
			h.queueLoop()
		}()
	}
}

// Close stops the sender. It never waits for a drive call that is blocked.
func (h *Helper) Close() {
	select {
	case <-h.stop:
	default:
		close(h.stop)
	}
	h.drive.Close()
	done := make(chan struct{})
	go func() { h.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

func (h *Helper) wake() {
	select {
	case h.kick <- struct{}{}:
	default:
	}
}

// ---- export ----

// Source is what an export reads: a table (rows) or text (lines).
type Source struct {
	Job    int
	Family string
	Verb   string // never query text
	Format string // csv, jsonl or text
	Cols   []string
	Rows   [][]any // a table
	Text   string  // or text
	Class  int     // 0 interactive, 1 bulk
	Redact bool
	Name   string // suggested output name; made when empty
	// Feed is the streaming form: it calls row for every row (or line for text).
	// When set, Rows and Text are not used.
	Feed func(row func([]any) error, line func(string) error) error
}

// Export cuts a source into staged chunks and queues the transfer. The cut is local
// and runs before it returns; the sending goes on in the background.
func (h *Helper) Export(src Source) (*Transfer, error) {
	if src.Format == "" {
		src.Format = FmtCSV
	}
	switch src.Format {
	case FmtCSV, FmtJSONL, FmtText:
	default:
		return nil, fmt.Errorf("disk: format must be csv, jsonl or text, not %q", src.Format)
	}
	h.mu.Lock()
	if used := h.stagedBytesLocked(); used >= h.cfg.SpoolMax {
		h.mu.Unlock()
		return nil, fmt.Errorf("disk: the staging folder holds %d MB (-disk-spool-max); drop old transfers first", used>>20)
	}
	h.mu.Unlock()
	var xid [8]byte
	if _, err := rand.Read(xid[:]); err != nil {
		return nil, err
	}
	xs := XIDString(xid)
	now := h.cfg.Now()
	name := src.Name
	if name == "" {
		name = fmt.Sprintf("%s-%s", src.Family, now.UTC().Format("20060102-1504"))
	}
	t := &Transfer{XID: xs, Job: src.Job, Src: src.Family, Verb: src.Verb, Fmt: src.Format, Name: name, Cols: src.Cols,
		Class: src.Class, State: XCutting, Redact: src.Redact, Created: now, Progress: now, ManAtt: 1}
	h.mu.Lock()
	h.xfers[xs] = t
	h.save(t)
	h.mu.Unlock()

	dir := h.stageDir(xs)
	cut, err := NewCutter(CutterConfig{Dir: dir, Format: src.Format, Cols: src.Cols, JobMax: h.cfg.JobMax, FlushEvery: h.cfg.FlushEvery,
		SizeFor: func(first bool) int {
			return h.cfg.Sizing.ChunkSize(h.drive.Health.Rate(), h.drive.Health.Fixed(), h.drive.Health.State() == StateSlow, first)
		},
		Free: func() (int64, error) { return h.cfg.Free(dir) }, MinFree: h.cfg.LocalMin})
	if err == nil {
		err = h.feed(cut, src)
	}
	var res Result
	if err == nil {
		res, err = cut.Finish()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err != nil {
		t.State, t.Err = XFailed, err.Error()
		h.save(t)
		h.cfg.Audit("disk.failed", map[string]any{"job": t.Job, "xid": xs, "err": t.Err})
		return t, err
	}
	for _, c := range res.Chunks {
		t.Chunks = append(t.Chunks, XChunk{ChunkInfo: c, Attempt: 1, State: CStaged})
	}
	t.Rows, t.Plain, t.Gz, t.SHA = res.Rows, res.Plain, res.Gz, res.SHA256
	t.State, t.Progress = XSend, h.cfg.Now()
	h.save(t)
	h.cfg.Audit("disk.export", map[string]any{"job": t.Job, "xid": xs, "family": t.Src, "verb": t.Verb, "fmt": t.Fmt, "rows": t.Rows,
		"plain": t.Plain, "gz": t.Gz, "sha256": t.SHA, "redact": t.Redact, "chunks": len(t.Chunks)})
	h.wake()
	return t, nil
}

func (h *Helper) feed(c *Cutter, src Source) error {
	if src.Format != FmtText {
		if err := c.Header(); err != nil {
			return err
		}
	}
	switch {
	case src.Feed != nil:
		return src.Feed(c.Row, c.Line)
	case src.Format == FmtText:
		for _, l := range strings.Split(strings.TrimRight(src.Text, "\n"), "\n") {
			if src.Text == "" {
				break
			}
			if err := c.Line(l); err != nil {
				return err
			}
		}
	default:
		for _, r := range src.Rows {
			if err := c.Row(r); err != nil {
				return err
			}
		}
	}
	return nil
}

func (h *Helper) stagedBytesLocked() int64 {
	var n int64
	for _, t := range h.xfers {
		switch t.State {
		case XDone, XCancel, XExpired:
			continue
		}
		n += t.Gz
	}
	return n
}

// ---- status and control ----

// Status is the screen-link view of one transfer.
type Status struct {
	Job   int    `json:"job"`
	XS    string `json:"xs"`
	XC    int    `json:"xc"`
	XN    int    `json:"xn"`
	XB    int64  `json:"xb"`
	XT    int64  `json:"xt"`
	KBs   int    `json:"kbs,omitempty"`
	ETA   int    `json:"eta,omitempty"`
	Disk  string `json:"disk"`
	Rows  int64  `json:"rows,omitempty"`
	Err   string `json:"err,omitempty"`
	XID   string `json:"xid,omitempty"`
	SHA   string `json:"sha256,omitempty"`
	Fmt   string `json:"fmt,omitempty"`
	Stuck int    `json:"stuck,omitempty"`
	Lat   []int  `json:"lat,omitempty"` // create, write per MB, close in ms (disk status only)
}

func (h *Helper) statusOf(t *Transfer) Status {
	hi := h.drive.Health.Info()
	s := Status{SHA: doneSHA(t), Job: t.Job, XS: t.State, XN: len(t.Chunks), XT: t.Gz, Disk: hi.State, Rows: t.Rows, Err: t.Err, Fmt: t.Fmt}
	for _, c := range t.Chunks {
		if c.State == CAcked {
			s.XC++
			s.XB += int64(c.Gz)
		}
	}
	if t.State == XSend || t.State == XWaitHost || t.State == XSent {
		s.KBs = int(hi.Rate / 1024)
		if rest := t.Gz - s.XB; rest > 0 && hi.Rate > 1 {
			s.ETA = int(float64(rest) / hi.Rate)
		}
	}
	return s
}

// Get returns the status of the transfer of a job (the newest one).
func (h *Helper) Get(job int) (Status, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.newestLocked(job)
	if t == nil {
		return Status{}, false
	}
	return h.statusOf(t), true
}

func (h *Helper) newestLocked(job int) *Transfer {
	var best *Transfer
	for _, t := range h.xfers {
		if t.Job == job && (best == nil || t.Created.After(best.Created)) {
			best = t
		}
	}
	return best
}

// StatusAll is the status of every transfer, newest first, plus the drive.
func (h *Helper) StatusAll() (Status, []Status) {
	h.mu.Lock()
	defer h.mu.Unlock()
	hi := h.drive.Health.Info()
	general := Status{Disk: hi.State, KBs: int(hi.Rate / 1024), Stuck: hi.Stuck, Err: hi.LastErr,
		Lat: []int{int(hi.Create / time.Millisecond), int(hi.WritePerMB / time.Millisecond), int(hi.Close / time.Millisecond)}}
	var list []*Transfer
	for _, t := range h.xfers {
		list = append(list, t)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Created.After(list[j].Created) })
	var out []Status
	for _, t := range list {
		out = append(out, h.statusOf(t))
	}
	return general, out
}

// Resend marks chunks of a job's transfer to be written again (attempt + 1).
func (h *Helper) Resend(job int, idx []int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.newestLocked(job)
	if t == nil {
		return fmt.Errorf("disk: job %d has no transfer", job)
	}
	if t.State == XCancel || t.State == XExpired || t.State == XCutting {
		return fmt.Errorf("disk: the transfer is %s", t.State)
	}
	for _, i := range idx {
		if i < 0 || i >= len(t.Chunks) {
			return fmt.Errorf("disk: chunk %d does not exist (0..%d)", i, len(t.Chunks)-1)
		}
		c := &t.Chunks[i]
		c.State, c.Attempt, c.Next = CStaged, c.Attempt+1, time.Time{}
	}
	if t.State == XDone || t.State == XSent {
		t.State = XSend
	}
	t.Progress = h.cfg.Now()
	h.save(t)
	h.wake()
	return nil
}

// AckUpto applies an ack that came over the screen link instead of the ack file:
// every chunk of the job's transfer up to upto (inclusive) is on the host. It
// moves the sending window without waiting for the host's ack file.
//
// Unlike the ack file, whose upto is the collector's contiguous received prefix,
// upto here is a number someone typed. Only chunks already written to the drive
// can be acked: acking a staged or bad chunk would drop data that never left. So
// upto must not pass the end of the contiguous written prefix.
func (h *Helper) AckUpto(job, upto int) error {
	if upto < 0 {
		return fmt.Errorf("disk ack: %d is not a chunk index", upto)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.newestLocked(job)
	if t == nil {
		return fmt.Errorf("disk: job %d has no transfer", job)
	}
	if t.State == XCancel || t.State == XExpired {
		return fmt.Errorf("disk: the transfer is %s", t.State)
	}
	last := -1
	for i, c := range t.Chunks {
		if c.State != CWritten && c.State != CAcked {
			break
		}
		last = i
	}
	if upto > last {
		return fmt.Errorf("disk ack: chunk %d is not on the drive yet (the last written chunk is %d)", upto, last)
	}
	changed := false
	for i := 0; i <= upto; i++ {
		if t.Chunks[i].State != CAcked {
			t.Chunks[i].State, changed = CAcked, true
		}
	}
	if !changed {
		return nil // nothing new: do not refresh the host-silence clock
	}
	now := h.cfg.Now()
	h.lastAck, t.Progress = now, now
	h.save(t)
	h.wake()
	return nil
}

// Cancel stops a transfer and removes its staging.
func (h *Helper) Cancel(job int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.newestLocked(job)
	if t == nil {
		return fmt.Errorf("disk: job %d has no transfer", job)
	}
	if t.State == XDone || t.State == XCancel || t.State == XExpired {
		return fmt.Errorf("disk: the transfer is already %s", t.State)
	}
	t.State = XCancel
	_ = os.RemoveAll(h.stageDir(t.XID))
	h.save(t)
	h.cfg.Audit("disk.cancel", map[string]any{"job": t.Job, "xid": t.XID})
	return nil
}

// Resume lets a failed or waiting transfer try again.
func (h *Helper) Resume(job int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.newestLocked(job)
	if t == nil {
		return fmt.Errorf("disk: job %d has no transfer", job)
	}
	if t.State != XFailed && t.State != XWaitHost {
		return fmt.Errorf("disk: the transfer is %s; only a failed or waiting one resumes", t.State)
	}
	if len(t.Chunks) == 0 {
		return errors.New("disk: nothing was cut; run the export again")
	}
	if _, err := os.Stat(h.stageDir(t.XID)); err != nil {
		return errors.New("disk: the staged chunks are gone; run the export again")
	}
	for i := range t.Chunks {
		c := &t.Chunks[i]
		if c.State == CBad || c.State == CWriting || (c.State == CStaged) {
			c.Next = time.Time{}
		}
	}
	t.State, t.Err, t.Progress = XSend, "", h.cfg.Now()
	h.save(t)
	h.wake()
	return nil
}

// Probe writes a small sealed file and reports the latency of doing so.
func (h *Helper) Probe() (Latency, error) {
	if err := h.ensureRoot(); err != nil {
		return Latency{}, err
	}
	var r [4]byte
	_, _ = rand.Read(r[:])
	name := ProbeName(hex.EncodeToString(r[:]))
	payload, _ := json.Marshal(map[string]any{"t": h.cfg.Now().UTC().Format(time.RFC3339Nano), "ns": h.cfg.Namespace})
	f, err := Seal(h.cfg.Keys.Probe(h.cfg.Namespace), Header{Kind: KindProbe}, payload)
	if err != nil {
		return Latency{}, err
	}
	return h.drive.WriteFileOn(slotCtrl, join(h.outDir, name), f)
}

// ensureRoot checks the shared folder and makes out\ once.
func (h *Helper) ensureRoot() error {
	h.mu.Lock()
	ready := h.rootReady
	h.mu.Unlock()
	if ready {
		return nil
	}
	if err := h.drive.Stat(h.cfg.Remote); err != nil {
		return err
	}
	if err := h.drive.MkdirAll(h.outDir); err != nil {
		return err
	}
	h.mu.Lock()
	h.rootReady = true
	h.mu.Unlock()
	return nil
}

// ---- the sender ----

func (h *Helper) loop() {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-h.stop:
			return
		case <-timer.C:
		case <-h.kick:
		}
		wait := h.pump()
		if wait < 50*time.Millisecond {
			wait = 50 * time.Millisecond
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(wait)
	}
}

func (h *Helper) active() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, t := range h.xfers {
		switch t.State {
		case XSend, XWaitHost, XSent:
			return true
		}
	}
	return false
}

// reportMetrics hands the drive and transfer state to the dashboard, if one is
// listening.
func (h *Helper) reportMetrics() {
	if h.cfg.Metrics == nil {
		return
	}
	hi := h.drive.Health.Info()
	m := Metrics{State: hi.State, KBs: int(hi.Rate / 1024), Stuck: hi.Stuck, Err: hi.LastErr}
	h.mu.Lock()
	for _, t := range h.xfers {
		switch t.State {
		case XCutting, XSend, XWaitHost, XSent:
			m.Xfers++
		case XDone, XFailed, XCancel, XExpired:
			continue // the same rule as the collector: only what is in flight
		}
		for _, c := range t.Chunks {
			if c.State == CWritten || c.State == CAcked {
				m.Chunks++
				m.Bytes += int64(c.Gz)
			}
		}
	}
	h.mu.Unlock()
	if m.Xfers == 0 {
		m.KBs = 0 // no transfer: the last measured rate is not current
	}
	h.cfg.Metrics(m)
}

// pump does one round of work and says how long to wait before the next.
func (h *Helper) pump() time.Duration {
	h.gc()
	h.reportMetrics()
	if !h.active() {
		return 5 * time.Minute
	}
	if h.drive.Health.State() == StateDown || h.drive.Health.State() == StateStalled {
		d := h.drive.Health.ProbeDelay()
		if d == 0 {
			return time.Hour // the drive was given up for this run
		}
		h.mu.Lock()
		due := h.cfg.Now().Sub(h.ackAt) >= d
		h.mu.Unlock()
		if !due {
			return time.Second
		}
		h.mu.Lock()
		h.rootReady = false
		h.ackAt = h.cfg.Now()
		h.mu.Unlock()
		if _, err := h.Probe(); err != nil {
			return d
		}
	}
	if err := h.ensureRoot(); err != nil {
		return 10 * time.Second
	}
	h.readAck()
	if d := h.yieldWait(); d > 0 {
		return d
	}
	// Start work on every free stream; each stream's goroutine wakes the pump when
	// it is done.
	for {
		slot := h.takeSlot()
		if slot < 0 {
			break
		}
		if t, c := h.next(); c != nil {
			h.dispatch(slot, func() { h.sendChunk(slot, t, c) })
			continue
		}
		if t := h.nextManifest(); t != nil {
			h.dispatch(slot, func() { h.sendManifest(slot, t) })
			continue
		}
		h.freeSlot(slot)
		break
	}
	// Nothing more to start: wait for a stream to finish, an ack or the next retry.
	return h.nextWake()
}

// takeSlot reserves a free data stream, or returns -1.
func (h *Helper) takeSlot() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i, b := range h.busy {
		if !b {
			h.busy[i] = true
			return i
		}
	}
	return -1
}

func (h *Helper) freeSlot(i int) {
	h.mu.Lock()
	h.busy[i] = false
	h.mu.Unlock()
}

// dispatch runs one piece of writing on its own goroutine.
func (h *Helper) dispatch(slot int, fn func()) {
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		defer h.wake()
		defer h.freeSlot(slot)
		fn()
	}()
}

// yieldWait says how long the sender should stay quiet because a screen request is
// running (or just ran).
func (h *Helper) yieldWait() time.Duration {
	if h.cfg.Yield == nil {
		return 0
	}
	now := h.cfg.Now()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cfg.Yield() {
		h.yieldTill = now.Add(h.cfg.YieldHold)
	}
	if d := h.yieldTill.Sub(now); d > 0 {
		return min(d, 200*time.Millisecond)
	}
	return 0
}

// gate is the drive's hook before each block: it waits while a screen request
// runs, at most 30 s at a time so a stuck busy flag cannot hold a write for ever.
func (h *Helper) gate() {
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-h.stop:
			return
		default:
		}
		d := h.yieldWait()
		if d <= 0 {
			return
		}
		time.Sleep(d)
	}
}

func (h *Helper) nextWake() time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	wait := h.cfg.AckEvery
	now := h.cfg.Now()
	for _, t := range h.xfers {
		if t.State != XSend && t.State != XWaitHost && t.State != XSent {
			continue
		}
		for _, c := range t.Chunks {
			if (c.State == CStaged || c.State == CBad) && c.Next.After(now) {
				if d := c.Next.Sub(now); d < wait {
					wait = d
				}
			}
		}
	}
	return wait
}

func (h *Helper) windowUsedLocked() int64 {
	var n int64
	for _, t := range h.xfers {
		for _, c := range t.Chunks {
			if c.State == CWritten || c.State == CWriting {
				n += int64(c.Gz)
			}
		}
	}
	return n
}

// next picks the next chunk to write: best class first, then oldest transfer, then
// the lowest index. A transfer whose window is full or whose host is silent waits.
func (h *Helper) next() (*Transfer, *XChunk) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.cfg.Now()
	var list []*Transfer
	for _, t := range h.xfers {
		if t.State == XSend || t.State == XWaitHost {
			list = append(list, t)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Class != list[j].Class {
			return list[i].Class < list[j].Class
		}
		return list[i].Created.Before(list[j].Created)
	})
	used := h.windowUsedLocked()
	hostFull := h.hostFree >= 0 && h.hostFree < h.cfg.HostMinFree
	for _, t := range list {
		if now.Sub(t.Progress) > h.cfg.GiveUp {
			t.State, t.Err = XFailed, fmt.Sprintf("no progress for %v (-disk-give-up); the staged chunks are kept, disk resume %d tries again", h.cfg.GiveUp, t.Job)
			h.save(t)
			h.cfg.Audit("disk.failed", map[string]any{"job": t.Job, "xid": t.XID, "err": t.Err})
			continue
		}
		var oldestWritten time.Time
		for _, c := range t.Chunks {
			if c.State == CWritten && (oldestWritten.IsZero() || c.Written.Before(oldestWritten)) {
				oldestWritten = c.Written
			}
		}
		waiting := used >= h.cfg.Window || hostFull || (!oldestWritten.IsZero() && now.Sub(oldestWritten) > h.cfg.AckWait && now.Sub(h.lastAck) > h.cfg.AckWait)
		if waiting {
			if t.State != XWaitHost {
				t.State = XWaitHost
				h.save(t)
			}
			continue
		}
		if t.State == XWaitHost {
			t.State = XSend
			h.save(t)
		}
		for i := range t.Chunks {
			c := &t.Chunks[i]
			if (c.State == CStaged || c.State == CBad) && !c.Next.After(now) {
				c.State = CWriting
				h.save(t)
				return t, c
			}
		}
	}
	return nil, nil
}

func (h *Helper) sendChunk(slot int, t *Transfer, c *XChunk) {
	plain, err := os.ReadFile(ChunkStagePath(h.stageDir(t.XID), c.Idx))
	if err != nil {
		h.mu.Lock()
		t.State, t.Err = XFailed, fmt.Sprintf("the staged chunk %d is unreadable", c.Idx)
		h.save(t)
		h.mu.Unlock()
		return
	}
	xid, _ := ParseXID(t.XID)
	flags := FlagGzip
	if c.Idx == len(t.Chunks)-1 {
		flags |= FlagLast
	}
	file, err := Seal(h.cfg.Keys.Transfer(xid), Header{Kind: KindChunk, Flags: flags, XID: xid, Index: uint32(c.Idx), Attempt: uint16(c.Attempt)}, plain)
	if err != nil {
		return
	}
	_, werr := h.drive.WriteFileOn(slot, join(h.outDir, ChunkName(xid, uint32(c.Idx), uint16(c.Attempt))), file)
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.cfg.Now()
	if werr == nil {
		c.State, c.Written, c.Fails, t.Progress = CWritten, now, 0, now
		h.save(t)
		return
	}
	c.Attempt++
	c.Fails++
	c.State = CStaged
	c.Next = now.Add(h.cfg.Retry[min(c.Fails-1, len(h.cfg.Retry)-1)])
	switch {
	case IsDiskFull(werr):
		t.State = XWaitHost
	case IsPathNotFound(werr):
		h.rootReady = false // out\ is recreated on the next round
		c.Next = now
	}
	h.save(t)
}

func (h *Helper) nextManifest() *Transfer {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.cfg.Now()
	for _, t := range h.xfers {
		if t.State != XSend && t.State != XSent && t.State != XWaitHost {
			continue
		}
		all := len(t.Chunks) > 0
		for _, c := range t.Chunks {
			if c.State != CWritten && c.State != CAcked {
				all = false
			}
		}
		if !all || t.ManState == "acked" || t.ManNext.After(now) || t.manBusy {
			continue
		}
		// first time, or no confirmation for a while (resend with the next attempt)
		if t.ManState == "" || now.Sub(t.ManAt) > 3*h.cfg.AckEvery {
			t.manBusy = true
			return t
		}
	}
	return nil
}

func (h *Helper) sendManifest(slot int, t *Transfer) {
	defer func() { h.mu.Lock(); t.manBusy = false; h.mu.Unlock() }()
	h.mu.Lock()
	man := map[string]any{"v": 1, "xid": t.XID, "job": t.Job, "src": t.Src, "verb": t.Verb, "fmt": t.Fmt, "cols": t.Cols,
		"chunks": len(t.Chunks), "rows": t.Rows, "plain": t.Plain, "gz": t.Gz, "sha256": t.SHA, "redact": t.Redact,
		"created": t.Created.UTC().Format(time.RFC3339), "name": t.Name}
	att := t.ManAtt
	h.mu.Unlock()
	payload, _ := json.Marshal(man)
	xid, _ := ParseXID(t.XID)
	file, err := Seal(h.cfg.Keys.Transfer(xid), Header{Kind: KindManifest, XID: xid, Index: ManifestIndex, Attempt: uint16(att)}, payload)
	if err != nil {
		return
	}
	_, werr := h.drive.WriteFileOn(slot, join(h.outDir, ManifestName(xid, uint16(att))), file)
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.cfg.Now()
	t.ManAtt++
	if werr != nil {
		t.ManNext = now.Add(h.cfg.Retry[0])
		h.save(t)
		return
	}
	t.ManState, t.ManAt, t.Progress = "written", now, now
	if t.State == XSend || t.State == XWaitHost {
		t.State = XSent
	}
	h.save(t)
}

// ---- acks ----

type ackFile struct {
	V     int                `json:"v"`
	Epoch string             `json:"epoch"`
	T     string             `json:"t"`
	Free  int64              `json:"free"`
	X     map[string]ackXfer `json:"x"`
	Radar map[string]int64   `json:"radar,omitempty"`
}

// RadarAck returns the hub-applied sequence, not the disk transfer position.
func (h *Helper) RadarAck(source string) int64 {
	h.readAck()
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.radarAck[source]
}

type ackXfer struct {
	Upto int   `json:"upto"`
	Have []int `json:"have,omitempty"`
	Bad  []int `json:"bad,omitempty"`
	Man  bool  `json:"man,omitempty"`
	Done bool  `json:"done,omitempty"`
}

func (h *Helper) readAck() {
	h.mu.Lock()
	now := h.cfg.Now()
	if !h.ackAt.IsZero() && now.Sub(h.ackAt) < h.cfg.AckEvery {
		h.mu.Unlock()
		return
	}
	h.ackAt = now
	h.mu.Unlock()
	data, err := h.drive.ReadSmall(h.ackPath, 64<<10)
	if err != nil {
		return // no news
	}
	_, pt, err := Open(h.cfg.Keys.Ack(h.cfg.Namespace), data)
	if err != nil {
		return
	}
	var a ackFile
	if json.Unmarshal(pt, &a) != nil || a.V != 1 {
		return
	}
	h.applyAck(a)
}

func (h *Helper) applyAck(a ackFile) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.cfg.Now()
	h.hostFree, h.lastAck, h.ackEpoch = a.Free, now, a.Epoch
	for source, upto := range a.Radar {
		if upto > h.radarAck[source] {
			h.radarAck[source] = upto
		}
	}
	for xs, ax := range a.X {
		t := h.xfers[xs]
		if t == nil || t.State == XCancel || t.State == XExpired {
			continue
		}
		changed := false
		ack := func(i int) {
			if i >= 0 && i < len(t.Chunks) && t.Chunks[i].State != CAcked {
				t.Chunks[i].State, t.Progress, changed = CAcked, now, true
			}
		}
		for i := 0; i <= ax.Upto && i < len(t.Chunks); i++ {
			ack(i)
		}
		for _, i := range ax.Have {
			ack(i)
		}
		for _, i := range ax.Bad {
			if i >= 0 && i < len(t.Chunks) && t.Chunks[i].State != CAcked {
				c := &t.Chunks[i]
				c.State, c.Attempt, c.Next, changed = CStaged, c.Attempt+1, time.Time{}, true
			}
		}
		if ax.Man && t.ManState != "acked" {
			t.ManState, changed = "acked", true
		}
		if ax.Done && t.State != XDone {
			for i := range t.Chunks {
				t.Chunks[i].State = CAcked
			}
			t.State, t.ManState, t.DoneAt, changed = XDone, "acked", now, true
			h.cfg.Audit("disk.done", map[string]any{"job": t.Job, "xid": t.XID, "rows": t.Rows, "gz": t.Gz, "sha256": t.SHA})
		}
		if changed {
			h.save(t)
		}
	}
}

// ---- host uploads (Phase D4) ----

// uploadMeta is written next to a verified upload. install trusts only it: a
// part file left by an interrupted pull is never installed.
type uploadMeta struct {
	Name  string `json:"name"`
	SHA   string `json:"sha256"`
	Bytes int64  `json:"bytes"`
}

const uploadMetaName = "upload.json"

// maxUploadChunks bounds the reads one pull can cost (UploadMax in 1 MB chunks,
// plus one short chunk).
const maxUploadChunks = UploadMax/UploadChunk + 1

// uploadName keeps a host-given file name plain: no path, no leading dot, no
// reserved device name.
func uploadName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		}
	}
	n := strings.Trim(b.String(), ".")
	if n == "" {
		return "upload.bin"
	}
	if len(n) > 100 {
		n = n[len(n)-100:]
	}
	base, _, _ := strings.Cut(strings.ToUpper(n), ".")
	switch base {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		n = "_" + n
	}
	return n
}

// StagedUpload reads the verified file of an upload: ref is its uid or a unique
// prefix of it (at least 4 hex digits). It reads only the upload area, and only
// a file that still matches the sha256 recorded when it was pulled, which it
// returns (so the caller uses exactly the bytes that were checked).
func StagedUpload(root, ref string) ([]byte, error) {
	ref = strings.ToLower(ref)
	if len(ref) < 4 || strings.Trim(ref, "0123456789abcdef") != "" {
		return nil, errors.New("an upload id is at least 4 hex digits")
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil, errors.New("no uploads yet (goui remote disk put, on the host)")
	}
	var match []string
	for _, e := range ents {
		if e.IsDir() && strings.HasPrefix(e.Name(), ref) {
			match = append(match, e.Name())
		}
	}
	switch len(match) {
	case 0:
		return nil, fmt.Errorf("no upload matches @%s (goui remote disk put)", ref)
	case 1:
	default:
		return nil, fmt.Errorf("@%s matches %d uploads; use more hex digits", ref, len(match))
	}
	dir := join(root, match[0])
	b, err := os.ReadFile(join(dir, uploadMetaName))
	if err != nil {
		return nil, fmt.Errorf("@%s is not a verified upload", match[0])
	}
	var meta uploadMeta
	if json.Unmarshal(b, &meta) != nil || meta.Name == "" {
		return nil, fmt.Errorf("@%s has no upload record", match[0])
	}
	p := join(dir, filepath.Base(meta.Name))
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != meta.SHA {
		return nil, errors.New("the upload no longer matches its sha256")
	}
	return data, nil
}

// pruneUploads removes upload folders older than Keep and returns the bytes in
// the rest, so a host cannot fill the remote's disk with uploads.
func (h *Helper) pruneUploads() int64 {
	var total int64
	cutoff := h.cfg.Now().Add(-h.cfg.Keep)
	ents, _ := os.ReadDir(h.cfg.UploadDir)
	for _, e := range ents {
		p := join(h.cfg.UploadDir, e.Name())
		if fi, err := e.Info(); err == nil && fi.ModTime().Before(cutoff) {
			_ = os.RemoveAll(p)
			continue
		}
		_ = filepath.WalkDir(p, func(_ string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if fi, e := d.Info(); e == nil {
					total += fi.Size()
				}
			}
			return nil
		})
	}
	return total
}

// pull reads a host upload (sealed chunks in in\, read by known name) into a
// local file and checks its sha256. It needs -disk-update: the disk path alone
// must never mean that code arrives on this machine.
func (h *Helper) pull(ctx context.Context, req shellreq.DiskReq) ([]byte, error) {
	if !h.cfg.Update {
		return nil, errors.New("disk pull: uploads are off; start the helper with -disk-update to allow them")
	}
	uid, err := ParseXID(req.UID)
	if err != nil {
		return nil, fmt.Errorf("disk pull: %w", err)
	}
	want, err := hex.DecodeString(req.SHA)
	if err != nil || len(want) != sha256.Size {
		return nil, errors.New("disk pull: sha256 must be 64 hex digits")
	}
	if used := h.pruneUploads(); used > h.cfg.UploadTotal {
		return nil, fmt.Errorf("disk pull: the upload area holds %d MB (limit %d MB); old uploads are removed after %v", used>>20, h.cfg.UploadTotal>>20, h.cfg.Keep)
	}
	dir := join(h.cfg.UploadDir, XIDString(uid))
	_ = os.RemoveAll(dir) // an earlier try of this uid
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	done := false
	defer func() {
		if !done {
			_ = os.RemoveAll(dir)
		}
	}()
	tmp, err := os.CreateTemp(dir, "part-*")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()
	sum := sha256.New()
	var total int64
	for idx := uint32(0); ; idx++ {
		if err := ctx.Err(); err != nil {
			tmp.Close()
			return nil, err
		}
		if idx >= maxUploadChunks {
			tmp.Close()
			return nil, fmt.Errorf("disk pull: more than %d chunks", maxUploadChunks)
		}
		b, err := h.drive.ReadSmall(join(h.inDir, UploadName(uid, idx)), UploadChunk+1024)
		if err != nil {
			if IsPathNotFound(err) {
				break // the host wrote 0..idx-1
			}
			tmp.Close()
			return nil, err
		}
		hdr, pt, err := Open(h.cfg.Keys.Upload(uid), b)
		if err != nil {
			tmp.Close()
			return nil, fmt.Errorf("upload chunk %d: %w", idx, err)
		}
		if hdr.Kind != KindUpload || hdr.Index != idx || len(pt) == 0 || len(pt) > UploadChunk {
			tmp.Close()
			return nil, fmt.Errorf("upload chunk %d: bad header or size", idx)
		}
		total += int64(len(pt))
		if total > UploadMax {
			tmp.Close()
			return nil, fmt.Errorf("disk pull: the upload is larger than %d MB", UploadMax>>20)
		}
		if _, err := tmp.Write(pt); err != nil {
			tmp.Close()
			return nil, err
		}
		sum.Write(pt)
	}
	if total == 0 {
		tmp.Close()
		return nil, errors.New("disk pull: no upload chunks were found in the share")
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != hex.EncodeToString(want) {
		return nil, fmt.Errorf("disk pull: the upload's sha256 is %s, not the one asked for", got)
	}
	final := join(dir, uploadName(req.Name))
	if err := os.Rename(tmpName, final); err != nil {
		return nil, err
	}
	tmpName = "" // renamed: the deferred remove must not touch it
	meta, _ := json.Marshal(uploadMeta{Name: filepath.Base(final), SHA: req.SHA, Bytes: total})
	if err := os.WriteFile(join(dir, uploadMetaName+".tmp"), meta, 0o600); err != nil {
		return nil, err
	}
	if err := os.Rename(join(dir, uploadMetaName+".tmp"), join(dir, uploadMetaName)); err != nil {
		return nil, err
	}
	done = true
	h.cfg.Audit("disk.upload", map[string]any{"uid": XIDString(uid), "name": filepath.Base(final), "bytes": total, "sha256": req.SHA})
	return marshalJSON(map[string]any{"uid": XIDString(uid), "path": final, "bytes": total, "sha256": req.SHA})
}

// install hands a verified upload to the helper's install function (goui itself
// or a plugin executable). It needs -disk-update like pull.
func (h *Helper) install(req shellreq.DiskReq) ([]byte, error) {
	if !h.cfg.Update {
		return nil, errors.New("disk install: uploads are off; start the helper with -disk-update to allow them")
	}
	uid, err := ParseXID(req.UID)
	if err != nil {
		return nil, fmt.Errorf("disk install: %w", err)
	}
	dir := join(h.cfg.UploadDir, XIDString(uid))
	b, err := os.ReadFile(join(dir, uploadMetaName))
	if err != nil {
		return nil, fmt.Errorf("disk install: nothing verified was uploaded as %s", req.UID)
	}
	var meta uploadMeta
	if json.Unmarshal(b, &meta) != nil || meta.Name == "" || meta.SHA == "" {
		return nil, fmt.Errorf("disk install: %s has no upload record", req.UID)
	}
	path := join(dir, filepath.Base(meta.Name))
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != meta.SHA {
		return nil, errors.New("disk install: the staged file no longer matches its sha256")
	}
	if h.cfg.Install == nil {
		return nil, errors.New("disk install: this helper has no install target")
	}
	msg, err := h.cfg.Install(req.Target, path)
	if err != nil {
		return nil, err
	}
	_ = os.RemoveAll(dir) // consumed
	h.cfg.Audit("disk.install", map[string]any{"uid": XIDString(uid), "target": req.Target, "msg": msg})
	return marshalJSON(map[string]any{"target": req.Target, "msg": msg})
}

// Bounds on one unzip, so a crafted archive cannot exhaust the remote's disk or
// its file table (a zip bomb). The staged upload is kept, not removed, so the
// operator can retry to a different place.
const (
	maxUnzipFiles = 50000
	maxUnzipBytes = 2 << 30 // uncompressed, in all
	maxUnzipFile  = 1 << 30 // one entry
)

// unzip extracts a verified staged upload (a .zip) into a directory on the
// remote. It needs -disk-update like pull and install: the disk path alone must
// never put files on this machine. It refuses entries that would escape the
// destination (zip slip), is bounded against zip bombs, and never runs anything
// it writes.
func (h *Helper) unzip(req shellreq.DiskReq) ([]byte, error) {
	if !h.cfg.Update {
		return nil, errors.New("disk unzip: uploads are off; start the helper with -disk-update to allow them")
	}
	uid, err := ParseXID(req.UID)
	if err != nil {
		return nil, fmt.Errorf("disk unzip: %w", err)
	}
	dest := filepath.Clean(strings.TrimSpace(req.To))
	if req.To == "" {
		return nil, errors.New("disk unzip: give the destination directory (-to)")
	}
	if !filepath.IsAbs(dest) {
		return nil, errors.New("disk unzip: the destination must be an absolute path")
	}
	dir := join(h.cfg.UploadDir, XIDString(uid))
	b, err := os.ReadFile(join(dir, uploadMetaName))
	if err != nil {
		return nil, fmt.Errorf("disk unzip: nothing verified was uploaded as %s", req.UID)
	}
	var meta uploadMeta
	if json.Unmarshal(b, &meta) != nil || meta.Name == "" || meta.SHA == "" {
		return nil, fmt.Errorf("disk unzip: %s has no upload record", req.UID)
	}
	src := join(dir, filepath.Base(meta.Name))
	if err := verifySHA(src, meta.SHA); err != nil {
		return nil, fmt.Errorf("disk unzip: %w", err)
	}
	zr, err := zip.OpenReader(src)
	if err != nil {
		return nil, fmt.Errorf("disk unzip: %s is not a readable zip: %w", filepath.Base(src), err)
	}
	defer zr.Close()
	if len(zr.File) > maxUnzipFiles {
		return nil, fmt.Errorf("disk unzip: the archive holds %d entries (limit %d)", len(zr.File), maxUnzipFiles)
	}
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return nil, err
	}
	var files, dirs int
	var total int64
	for _, f := range zr.File {
		full, ok := safeJoin(dest, f.Name)
		if !ok {
			return nil, fmt.Errorf("disk unzip: entry %q would escape the destination", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(full, 0o700); err != nil {
				return nil, err
			}
			dirs++
			continue
		}
		if f.UncompressedSize64 > maxUnzipFile {
			return nil, fmt.Errorf("disk unzip: %q is larger than %d MB", f.Name, maxUnzipFile>>20)
		}
		total += int64(f.UncompressedSize64)
		if total > maxUnzipBytes {
			return nil, fmt.Errorf("disk unzip: the archive expands past %d MB", maxUnzipBytes>>20)
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			return nil, err
		}
		if err := writeZipEntry(f, full); err != nil {
			return nil, fmt.Errorf("disk unzip: %q: %w", f.Name, err)
		}
		files++
	}
	h.cfg.Audit("disk.unzip", map[string]any{"uid": XIDString(uid), "to": dest, "files": files, "dirs": dirs, "bytes": total})
	return marshalJSON(map[string]any{"uid": XIDString(uid), "to": dest, "files": files, "dirs": dirs, "bytes": total})
}

// verifySHA streams a file and checks its sha256 (lower hex) without reading it
// whole into memory.
func verifySHA(path, want string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return err
	}
	if hex.EncodeToString(sum.Sum(nil)) != want {
		return errors.New("the staged file no longer matches its sha256")
	}
	return nil
}

// safeJoin joins a zip entry name onto base and reports whether it stays inside
// base: no absolute path, no drive letter and no ".." escape. A backslash counts
// as a separator too, since a zip made on Windows may use one.
func safeJoin(base, name string) (string, bool) {
	name = strings.ReplaceAll(name, `\`, "/")
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, ":") {
		return "", false
	}
	clean := filepath.Clean(filepath.FromSlash(name))
	if clean == ".." || clean == "." || filepath.IsAbs(clean) {
		return "", false
	}
	full := filepath.Join(base, clean)
	rel, err := filepath.Rel(base, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", false
	}
	return full, true
}

// writeZipEntry copies one file entry to dest, bounded so a lying header cannot
// write more than maxUnzipFile bytes.
func writeZipEntry(f *zip.File, dest string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, &io.LimitedReader{R: rc, N: maxUnzipFile + 1})
	if err == nil && n > maxUnzipFile {
		err = fmt.Errorf("entry is larger than %d MB", maxUnzipFile>>20)
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// gc removes the staging of finished transfers after Keep.
func (h *Helper) gc() {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.cfg.Now()
	for _, t := range h.xfers {
		switch t.State {
		case XDone, XFailed, XCancel:
			ref := t.DoneAt
			if ref.IsZero() {
				ref = t.Updated
			}
			if now.Sub(ref) > h.cfg.Keep {
				_ = os.RemoveAll(h.stageDir(t.XID))
				if t.State != XCancel {
					t.State = XExpired
					h.save(t)
				}
			}
		}
	}
}

// StagedBytes is the compressed size of the transfers still holding staged data.
func (h *Helper) StagedBytes() int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.stagedBytesLocked()
}

var _ = filepath.Join

func doneSHA(t *Transfer) string {
	if t.State == XDone {
		return t.SHA
	}
	return ""
}

// StatusOf is the status of a transfer Export returned (job 0 transfers, made by
// a producer that is not a job, have no other way to be looked up).
func (h *Helper) StatusOf(t *Transfer) Status {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.statusOf(t)
}
