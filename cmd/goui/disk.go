package main

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"goui/internal/disktalk"
	"goui/internal/envx"
	"goui/internal/rdpbridge"
	"goui/internal/shellreq"
	"goui/internal/shellx"
	"goui/internal/w32"
)

// The bulk path (docs/disk.md, docs/plan-disktalk.md): results too big for the
// screen link go through the folder the RDP client redirects. The helper cuts and
// sends sealed chunks (-disk); the host collector (in the hub, or goui disk
// collect) receives them.

var diskHelper *disktalk.Helper

var errDiskNotOffered = errors.New("the helper does not serve the disk path: start it with -disk <the shared folder as the remote sees it> (see docs/disk.md)")

// diskFlags are the helper's -disk* flags.
type diskFlags struct {
	path                              string
	chunkTarget                       time.Duration
	chunkMin, chunkMax, ioBlock       sizeFlag
	opTimeout                         time.Duration
	maxStuck                          int
	slow, window, hostMinFree, jobMax sizeFlag
	spoolMax                          sizeFlag
	ackEvery, ackWait, keep, giveUp   time.Duration
	raw                               bool
	streams                           int
	yield                             bool
	update                            bool
	queue                             bool
}

// sizeFlag is an int64 that reads 256KB, 16MB, 2GB.
type sizeFlag struct {
	v   int64
	def int64
}

func (s *sizeFlag) String() string { return fmt.Sprint(s.v) }
func (s *sizeFlag) Set(v string) error {
	v = strings.ToUpper(strings.TrimSpace(v))
	mult := int64(1)
	for _, u := range []struct {
		suf  string
		mult int64
	}{{"KB/S", 1 << 10}, {"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10}, {"G", 1 << 30}, {"M", 1 << 20}, {"K", 1 << 10}} {
		if strings.HasSuffix(v, u.suf) {
			mult, v = u.mult, strings.TrimSuffix(v, u.suf)
			break
		}
	}
	var n int64
	if _, err := fmt.Sscanf(v, "%d", &n); err != nil || n < 0 {
		return fmt.Errorf("%q is not a size (examples: 256KB, 16MB, 2GB)", v)
	}
	s.v = n * mult
	return nil
}
func (s sizeFlag) or(def int64) int64 {
	if s.v == 0 {
		return def
	}
	return s.v
}

// apply lets the disk flags reach the shell config: -disk-raw is the only one
// that changes how a disk export is shaped.
func (d diskFlags) apply(c *shellx.Config) {
	c.DiskRaw = d.raw
}

func (d *diskFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&d.path, "disk", os.Getenv("GOUI_DISK"), "send big results through the redirected drive: the shared folder as seen from this session, e.g. \\\\tsclient\\G\\goui-disk; env GOUI_DISK; default off (see docs/disk.md)")
	fs.DurationVar(&d.chunkTarget, "disk-chunk-target", 30*time.Second, "wanted time to write one chunk")
	fs.Var(&d.chunkMin, "disk-chunk-min", "smallest chunk (default 256KB)")
	fs.Var(&d.chunkMax, "disk-chunk-max", "largest chunk (default 16MB)")
	fs.Var(&d.ioBlock, "disk-io-block", "bytes per WriteFile call (default 1MB)")
	fs.DurationVar(&d.opTimeout, "disk-op-timeout", 90*time.Second, "deadline of one drive operation before it is cancelled")
	fs.IntVar(&d.maxStuck, "disk-max-stuck", 2, "abandoned drive workers before the drive is switched off until the helper restarts")
	fs.Var(&d.slow, "disk-slow", "under this write rate the drive counts as slow (default 32KB, per second)")
	fs.Var(&d.window, "disk-window", "bytes written but not yet acknowledged by the host (default 512MB)")
	fs.Var(&d.hostMinFree, "disk-host-min-free", "stop sending when the host reports less free space (default 2GB)")
	fs.Var(&d.jobMax, "disk-job-max", "largest compressed result of one transfer (default 2GB)")
	fs.Var(&d.spoolMax, "disk-spool-max", "all staging together (default 5GB)")
	fs.DurationVar(&d.ackEvery, "disk-ack-every", 20*time.Second, "how often the host's ack file is read while transfers run")
	fs.DurationVar(&d.ackWait, "disk-ack-wait", 30*time.Minute, "no ack for this long: the transfer waits for the host")
	fs.DurationVar(&d.keep, "disk-keep", 72*time.Hour, "staged chunks are kept this long after a transfer ends")
	fs.DurationVar(&d.giveUp, "disk-give-up", 6*time.Hour, "no progress for this long: the transfer fails (the chunks are kept, disk resume tries again)")
	fs.BoolVar(&d.raw, "disk-raw", false, "do not redact card numbers and e-mail addresses in disk exports (the host cannot ask for this; off is the safe default)")
	fs.IntVar(&d.streams, "disk-streams", 1, "chunks written to the drive at once (1; more only if D0 shows a gain)")
	fs.BoolVar(&d.yield, "disk-yield", false, "pause disk writes while a screen request runs, and for 2 s after (only if D0 shows the transfers slow the screen link)")
	fs.BoolVar(&d.update, "disk-update", false, "allow the host to upload files over the disk path (and install them as goui or a plugin); off means the disk path never brings code here")
	fs.BoolVar(&d.queue, "disk-queue", false, "run sealed requests the host leaves in the share (the same ops and families as the screen link); needs -disk")
}

func goHome() string {
	h, _ := os.UserHomeDir()
	return h
}

// setupDisk starts the disk sender when -disk is given. busy reports whether a
// screen request is running (for -disk-yield); it may be nil before the executor
// exists.
func setupDisk(d diskFlags, key []byte, busy func() bool, queueExec func(context.Context, uint8, string) ([]byte, error)) error {
	if d.path == "" {
		if d.queue {
			rdpbridge.Logf("disk: -disk-queue needs -disk (the shared folder); the queue is off")
		}
		return nil
	}
	host, _ := os.Hostname()
	keys := disktalk.NewKeys(key)
	dir := filepath.Join(goHome(), "goui", "shell")
	if shellSvc != nil {
		dir = shellSvc.Config().Dir
	}
	audit := func(event string, f map[string]any) {
		if shellSvc != nil {
			shellSvc.Event(event, f)
		}
	}
	cfg := disktalk.Config{
		Remote: d.path, StateDir: dir, Keys: keys, Namespace: keys.Namespace(host + "\\" + os.Getenv("USERNAME")),
		Drive:  disktalk.DriveConfig{OpTimeout: d.opTimeout, IOBlock: int(d.ioBlock.or(1 << 20)), MaxStuck: d.maxStuck, SlowRate: float64(d.slow.or(32 << 10))},
		Sizing: disktalk.Sizing{Target: d.chunkTarget, Min: int(d.chunkMin.or(256 << 10)), Max: int(d.chunkMax.or(16 << 20))},
		Window: d.window.or(512 << 20), AckEvery: d.ackEvery, AckWait: d.ackWait, HostMinFree: d.hostMinFree.or(2 << 30),
		JobMax: d.jobMax.or(2 << 30), SpoolMax: d.spoolMax.or(5 << 30), Keep: d.keep, GiveUp: d.giveUp, Raw: d.raw, Audit: audit,
		Metrics: diskMetrics, Streams: d.streams, Update: d.update, Install: installUpload,
		Queue: d.queue, QueueExec: queueExec, RemoteHost: host, RemoteState: func() string {
			if w32.WorkstationLocked() {
				return "locked"
			}
			return "unlocked"
		},
	}
	if d.yield && busy != nil {
		cfg.Yield = busy
	}
	h, err := disktalk.NewHelper(cfg)
	if err != nil {
		return err
	}
	h.Start()
	diskHelper = h
	if shellSvc != nil {
		shellSvc.SetExporter(diskExporter(h))
	}
	rdpbridge.Logf("disk: sending big results to %s (namespace %s); the host needs: goui hub -disk-dir <the same folder on the host>", d.path, cfg.Namespace)
	return nil
}

// diskExporter lets the shell service stream a query's rows into the disk path.
func diskExporter(h *disktalk.Helper) shellx.ExportFunc {
	return func(r shellx.ExportRequest) (shellx.ExportReply, error) {
		t, err := h.Export(disktalk.Source{Job: r.Job, Family: r.Family, Verb: r.Verb, Format: r.Format, Cols: r.Cols,
			Class: 1, Redact: r.Redact, Feed: r.Feed})
		if err != nil {
			return shellx.ExportReply{}, err
		}
		st := h.StatusOf(t)
		return shellx.ExportReply{Rows: st.Rows, Chunks: st.XN, Bytes: st.XT, Format: st.Fmt, Disk: st.Disk}, nil
	}
}

// ---- host side ----

func diskStateDir() string {
	if v := os.Getenv("LOCALAPPDATA"); v != "" {
		return filepath.Join(v, "goui", "disk")
	}
	return filepath.Join(goHome(), "goui", "disk")
}

// hostAudit appends a line to the host's disk audit log (no data, only ids and counts).
func hostAudit(event string, f map[string]any) {
	m := map[string]any{"t": time.Now().UTC().Format("2006-01-02T15:04:05Z"), "op": event}
	for k, v := range f {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	p := filepath.Join(diskStateDir(), "audit.jsonl")
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	if fh, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		fh.Write(append(b, '\n'))
		fh.Close()
	}
}

// diskMetrics hands the disk path's state to the process's dashboard record.
func diskMetrics(m disktalk.Metrics) {
	rdpbridge.Stats.SetDisk(rdpbridge.DiskInfo{State: m.State, KBs: m.KBs, Xfers: m.Xfers,
		Chunks: m.Chunks, Bytes: m.Bytes, Stuck: m.Stuck, Err: m.Err})
}

func openCollector(key []byte, dir, recv string) (*disktalk.Collector, error) {
	if recv == "" {
		recv = filepath.Join(diskStateDir(), "recv")
	}
	return disktalk.NewCollector(disktalk.CollectorConfig{Dir: dir, RecvDir: recv, Keys: disktalk.NewKeys(key), Audit: hostAudit, Metrics: diskMetrics})
}

func startCollector(key []byte, dir, recv string) (*disktalk.Collector, error) {
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("-disk-dir %s is not a folder (create it, and redirect that drive into the remote session)", dir)
	}
	c, err := openCollector(key, dir, recv)
	if err != nil {
		return nil, err
	}
	c.Start(2 * time.Second)
	return c, nil
}

func cmdDisk(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: goui disk collect|ls|get|drop|bench  (see docs/disk.md)")
	}
	sub := args[0]
	fs := newFlagSet("disk " + sub)
	var dir, recv, out string
	var gunzip, force bool
	fs.StringVar(&dir, "disk-dir", os.Getenv("GOUI_DISK_DIR"), "the shared folder on this machine (the drive the RDP client redirects); env GOUI_DISK_DIR")
	fs.StringVar(&recv, "disk-recv", "", "where received results are kept (default %LOCALAPPDATA%\\goui\\disk\\recv)")
	if sub == "get" {
		fs.StringVar(&out, "o", "", "copy the result here (a .gz name keeps it compressed; any other name decompresses it)")
		fs.BoolVar(&gunzip, "gunzip", false, "decompress even when -o ends in .gz")
		fs.BoolVar(&force, "force", false, "allow -o inside a OneDrive, Dropbox or Google Drive folder")
	}
	var mb int64
	var tries int
	var streams string
	var through, keep, short bool
	if sub == "bench" {
		fs.Int64Var(&mb, "mb", 64, "megabytes written per throughput run")
		fs.IntVar(&tries, "tries", 20, "tries per latency measurement")
		fs.StringVar(&streams, "streams", "1,2,4", "files written at once, comma separated")
		fs.BoolVar(&through, "through", true, "also measure FILE_FLAG_WRITE_THROUGH")
		fs.BoolVar(&keep, "keep", false, "keep the test folder on the share")
		fs.BoolVar(&short, "short", false, "print a few compact lines (rates, latencies, drive state) instead of the table")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if sub == "bench" {
		if dir == "" {
			return errors.New("usage: goui disk bench -disk-dir \\\\tsclient\\G\\goui-disk")
		}
		var ns []int
		for _, p := range strings.Split(streams, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(p))
			if err != nil || n < 1 || n > 8 {
				return fmt.Errorf("-streams: %q is not a count (1..8)", p)
			}
			ns = append(ns, n)
		}
		if mb < 1 || tries < 1 {
			return errors.New("-mb and -tries must be at least 1")
		}
		rep, err := disktalk.RunBench(disktalk.BenchConfig{Dir: dir, Size: mb << 20, Tries: tries,
			Streams: ns, Through: through, Keep: keep})
		if err != nil {
			return err
		}
		if short {
			fmt.Print(rep.Short())
		} else {
			rep.Print(os.Stdout)
		}
		return nil
	}
	key, err := linkKey()
	if err != nil {
		return err
	}
	switch sub {
	case "collect":
		if dir == "" {
			return errors.New("usage: goui disk collect -disk-dir G:\\goui-disk")
		}
		c, err := startCollector(key, dir, recv)
		if err != nil {
			return err
		}
		defer c.Close()
		fmt.Fprintf(os.Stderr, "goui disk: collecting from %s (Ctrl+C to stop)\n", dir)
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		<-ctx.Done()
		return nil
	case "ls":
		c, err := openCollector(key, dir, recv)
		if err != nil {
			return err
		}
		items := c.List()
		if len(items) == 0 {
			fmt.Println("nothing received yet")
			return nil
		}
		for _, it := range items {
			state := fmt.Sprintf("%d/%d chunks", it.Upto+1, it.Chunks)
			if it.Chunks == 0 {
				state = fmt.Sprintf("%d chunks, no manifest yet", it.Upto+1)
			}
			if it.Done {
				state = "done"
			}
			fmt.Printf("job %-4d %s  %-10s %8d rows %10d B  %s%s\n", it.Job, it.XID[:8], state, it.Rows, it.Gz, it.Name, errSuffix(it.Err))
		}
		return nil
	case "get":
		if fs.NArg() != 1 {
			return errors.New("usage: goui disk get <job or id> [-o file]")
		}
		c, err := openCollector(key, dir, recv)
		if err != nil {
			return err
		}
		r, err := c.Find(fs.Arg(0))
		if err != nil {
			return err
		}
		if !r.Done {
			return fmt.Errorf("transfer %s is not complete yet (goui disk ls)", r.XID[:8])
		}
		if out == "" {
			fmt.Println(r.Output)
			return nil
		}
		if !force && inSyncedFolder(out) {
			return fmt.Errorf("%s looks like a synced folder (OneDrive, Dropbox, Google Drive): the data would leave this machine; pick another place or add -force", out)
		}
		if err := copyResult(r.Output, out, gunzip); err != nil {
			return err
		}
		hostAudit("recv.copy", map[string]any{"xid": r.XID, "target_ext": filepath.Ext(out)})
		fmt.Println(out)
		return nil
	case "drop":
		if len(args) != 2 {
			return errors.New("usage: goui disk drop <job or id>")
		}
		c, err := openCollector(key, dir, recv)
		if err != nil {
			return err
		}
		return c.Drop(args[1])
	}
	return fmt.Errorf("unknown disk command %q (collect, ls, get, drop, bench)", sub)
}

func errSuffix(e string) string {
	if e == "" {
		return ""
	}
	return "  ! " + e
}

func inSyncedFolder(p string) bool {
	abs, err := filepath.Abs(p)
	if err != nil {
		return false
	}
	l := strings.ToLower(abs)
	for _, w := range []string{"\\onedrive", "\\dropbox", "\\google drive", "\\googledrive", "\\icloud"} {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

func copyResult(src, dst string, gunzip bool) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriterSize(f, 1<<20)
	var r io.Reader = in
	if gunzip || !strings.HasSuffix(strings.ToLower(dst), ".gz") {
		zr, err := gzip.NewReader(in)
		if err != nil {
			return err
		}
		r = zr
	}
	if _, err := io.Copy(w, r); err != nil {
		return err
	}
	return w.Flush()
}

// ---- host: goui remote disk ... and job export ----

// planDiskCall builds the call for goui remote disk <op> / job export.
func planDiskCall(args []string, c shellCLI) (remoteCall, error) {
	render := diskRenderer(c)
	if len(args) == 0 {
		return remoteCall{}, errors.New("usage: goui remote disk status [job] | probe | export <job> [-fmt ...] | resend <job> <chunks> | cancel <job> | resume <job> | ack <job> <upto>")
	}
	req := shellreq.DiskReq{Op: args[0], Fmt: c.fmtName}
	num := func(s string) (int, error) {
		var n int
		if _, err := fmt.Sscanf(strings.TrimPrefix(s, "#"), "%d", &n); err != nil || n < 1 || n > 65535 {
			return 0, fmt.Errorf("%q is not a job number", s)
		}
		return n, nil
	}
	var err error
	switch req.Op {
	case shellreq.DiskStatus:
		if len(args) > 2 {
			return remoteCall{}, errors.New("usage: goui remote disk status [job]")
		}
		if len(args) == 2 {
			req.ID, err = num(args[1])
		}
	case shellreq.DiskProbe:
		if len(args) != 1 {
			return remoteCall{}, errors.New("usage: goui remote disk probe")
		}
	case shellreq.DiskResend:
		if len(args) != 3 {
			return remoteCall{}, errors.New("usage: goui remote disk resend <job> <chunks, e.g. 18,20-22>")
		}
		if req.ID, err = num(args[1]); err == nil {
			req.Chunks = args[2]
		}
	case shellreq.DiskCancel, shellreq.DiskResume, shellreq.DiskExport:
		if len(args) != 2 {
			return remoteCall{}, fmt.Errorf("usage: goui remote disk %s <job>", req.Op)
		}
		req.ID, err = num(args[1])
	case shellreq.DiskAck:
		if len(args) != 3 {
			return remoteCall{}, errors.New("usage: goui remote disk ack <job> <upto>")
		}
		if req.ID, err = num(args[1]); err == nil {
			var n int
			if n, err = strconv.Atoi(args[2]); err != nil || n < 0 {
				err = fmt.Errorf("%q is not a chunk index", args[2])
			} else {
				req.Upto = n
			}
		}
	case shellreq.DiskUnzip:
		// goui remote disk unzip <upload-id> -to <dir>: unpack a staged upload
		// (from disk put) into a directory on the remote. The helper needs
		// -disk-update, like install.
		uid, to, uerr := parseUnzipArgs(args[1:])
		if uerr != nil {
			return remoteCall{}, uerr
		}
		req.Fmt, req.UID, req.To = "", uid, to
		render = func(res []byte, _ uintptr) error {
			var m map[string]any
			if e := json.Unmarshal(res, &m); e != nil {
				return e
			}
			if c.asJSON {
				return printJSON(m)
			}
			fmt.Printf("unzipped %v files (%v bytes) to %v\n", num0(m["files"]), num0(m["bytes"]), m["to"])
			return nil
		}
	default:
		return remoteCall{}, fmt.Errorf("unknown disk command %q (status, probe, export, resend, cancel, resume, ack, unzip)", req.Op)
	}
	if err != nil {
		return remoteCall{}, err
	}
	arg, err := marshalArg(req)
	return remoteCall{op: rdpbridge.ExecDisk, arg: arg, render: render}, err
}

// parseUnzipArgs reads "<upload-id> -to <dir>" (the flag may come before or
// after the id, and -to=<dir> is accepted too).
func parseUnzipArgs(args []string) (uid, to string, err error) {
	var pos []string
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-to" || args[i] == "--to":
			if i+1 >= len(args) {
				return "", "", errors.New("disk unzip: -to needs a directory")
			}
			i++
			to = args[i]
		case strings.HasPrefix(args[i], "-to="):
			to = strings.TrimPrefix(args[i], "-to=")
		case strings.HasPrefix(args[i], "--to="):
			to = strings.TrimPrefix(args[i], "--to=")
		default:
			pos = append(pos, args[i])
		}
	}
	if len(pos) != 1 || to == "" {
		return "", "", errors.New("usage: goui remote disk unzip <upload-id> -to <dir>")
	}
	uid = strings.TrimPrefix(pos[0], "@")
	if b, e := hex.DecodeString(uid); e != nil || len(b) != 8 {
		return "", "", fmt.Errorf("disk unzip: %q is not a 16-hex upload id (from disk put)", pos[0])
	}
	return uid, to, nil
}

func diskRenderer(c shellCLI) func(res []byte, session uintptr) error {
	return func(res []byte, _ uintptr) error {
		var m map[string]any
		if err := json.Unmarshal(res, &m); err != nil {
			return err
		}
		if c.asJSON {
			return printJSON(m)
		}
		line := func(m map[string]any) string {
			s := fmt.Sprintf("job %v: %v", m["job"], m["xs"])
			if n, _ := m["xn"].(float64); n > 0 {
				s += fmt.Sprintf(", chunk %v/%v, %v of %v bytes", m["xc"], m["xn"], num0(m["xb"]), num0(m["xt"]))
			}
			if k, _ := m["kbs"].(float64); k > 0 {
				s += fmt.Sprintf(", %v KB/s", k)
			}
			if e, _ := m["eta"].(float64); e > 0 {
				s += fmt.Sprintf(", about %ds left", int(e))
			}
			if e, _ := m["err"].(string); e != "" {
				s += "  ! " + e
			}
			return s
		}
		if m["job"] != nil {
			fmt.Println(line(m))
		}
		if d, ok := m["disk"].(string); ok {
			fmt.Printf("drive: %s", d)
			if l, ok := m["lat"].([]any); ok && len(l) == 3 {
				fmt.Printf(" (create %vms, write %vms per MB, close %vms)", l[0], l[1], l[2])
			}
			if s, _ := m["stuck"].(float64); s > 0 {
				fmt.Printf(", %v stuck workers", s)
			}
			fmt.Println()
		}
		if xs, ok := m["x"].([]any); ok {
			for _, x := range xs {
				if xm, ok := x.(map[string]any); ok {
					fmt.Println(line(xm))
				}
			}
		}
		if n, ok := m["note"].(string); ok {
			fmt.Println(n)
		}
		return nil
	}
}

// ---- following a job and its transfer ----

// jobStillRunning says whether a job reply means "not finished yet" (the small
// {"job":7,"state":"run"} reply) rather than a result (a table or text reply,
// which may itself have a column named state).
func jobStillRunning(data []byte) (bool, error) {
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return false, fmt.Errorf("job reply: %w", err)
	}
	if m["cols"] != nil || m["text"] != nil {
		return false, nil
	}
	switch st, _ := m["state"].(string); st {
	case "wait", "run":
		return true, nil
	case "":
		return false, errors.New("job reply: no state and no result")
	default:
		return false, fmt.Errorf("job %v is %v", m["job"], st)
	}
}

// transferState reads the state (and error) of a disk status reply.
func transferState(data []byte) (string, string, error) {
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return "", "", fmt.Errorf("disk reply: %w", err)
	}
	xs, _ := m["xs"].(string)
	if xs == "" {
		return "", "", errors.New("disk reply: no transfer state (xs)")
	}
	e, _ := m["err"].(string)
	return xs, e, nil
}

// transferProgress is the short progress text of a disk status reply.
func transferProgress(data []byte) string {
	var m map[string]any
	if json.Unmarshal(data, &m) != nil {
		return ""
	}
	s := ""
	if xn, _ := m["xn"].(float64); xn > 0 {
		s += fmt.Sprintf(", chunk %v/%v", m["xc"], m["xn"])
	}
	if k, _ := m["kbs"].(float64); k > 0 {
		s += fmt.Sprintf(", %v KB/s", k)
	}
	if eta, _ := m["eta"].(float64); eta > 0 {
		s += fmt.Sprintf(", about %ds left", int(eta))
	}
	return s
}

// waitJob follows a job over the screen link, then its disk transfer (when it
// had one), and prints where the result was received. The job goes on if the
// wait is stopped.
func waitJob(id string, cli shellCLI, c remoteConn) error {
	n, err := strconv.Atoi(strings.TrimPrefix(id, "#"))
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("%q is not a job number", id)
	}
	quiet := c
	quiet.showStats = false
	fmt.Fprintf(os.Stderr, "goui: waiting for job %d (Ctrl+C stops waiting; the job goes on)\n", n)
	var last remoteCall
	var lastData []byte
	for {
		cli.wait = 100
		call, err := planShellCall("job", []string{"get", strconv.Itoa(n)}, cli)
		if err != nil {
			return err
		}
		data, err := callRemoteData(call, quiet)
		if err != nil {
			return err
		}
		running, err := jobStillRunning(data)
		if err != nil {
			return err
		}
		if !running {
			last, lastData = call, data
			break
		}
	}
	// The transfer goes on after the job: follow it too, when there is one. The
	// local receive area is read as well, so a finished result is found even
	// when the helper has not seen the ack yet.
	col := hostCollector(cli.diskRecv)
	for {
		call, err := planDiskCall([]string{"status", strconv.Itoa(n)}, shellCLI{})
		if err != nil {
			return err
		}
		data, err := callRemoteData(call, quiet)
		if err != nil {
			// Not a disk result (or no disk path on the helper): print the job's
			// own result as usual.
			if strings.Contains(err.Error(), "no transfer") || strings.Contains(err.Error(), "does not serve the disk path") {
				return last.render(lastData, 0)
			}
			return err
		}
		xs, xerr, err := transferState(data)
		if err != nil {
			return err
		}
		switch xs {
		case "done":
			return printReceived(n, col)
		case "failed", "cancel", "expired":
			return fmt.Errorf("the transfer of job %d is %s: %s", n, xs, xerr)
		case "cut", "send", "waitHost", "sent":
		default:
			return fmt.Errorf("disk status of job %d: unknown state %q (did the helper restart?)", n, xs)
		}
		if col != nil {
			if r, err := col.Find(strconv.Itoa(n)); err == nil && r.Done {
				fmt.Println(r.Output)
				return nil
			}
		}
		fmt.Fprintf(os.Stderr, "job %d: %s%s\n", n, xs, transferProgress(data))
		time.Sleep(3 * time.Second)
	}
}

// hostCollector opens the receive area for the local view (nil when it cannot).
func hostCollector(recv string) *disktalk.Collector {
	key, err := linkKey()
	if err != nil {
		return nil
	}
	col, err := openCollector(key, "", recv)
	if err != nil {
		return nil
	}
	return col
}

// printReceived prints the file the host collector made for a job.
func printReceived(job int, col *disktalk.Collector) error {
	if col == nil {
		return fmt.Errorf("job %d is done on the helper, but the receive area could not be opened (goui disk ls)", job)
	}
	for i := 0; ; i++ {
		r, err := col.Find(strconv.Itoa(job))
		if err != nil {
			return err
		}
		if r.Done {
			fmt.Println(r.Output)
			return nil
		}
		if i >= 10 {
			return fmt.Errorf("the helper says job %d is done but the host has not finished it yet (goui disk ls)", job)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// ---- host: uploading a file to the helper (Phase D4) ----

// isHex8 reports whether s is 8 hex digits (a namespace or uid).
func isHex8(s string) bool {
	if len(s) != 8 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// findNamespace is the helper's namespace folder on the share: the 8-hex
// directory that has an out\ folder. A wanted one is taken as given (a fresh
// helper has made nothing yet).
func findNamespace(dir, want string) (string, error) {
	if want != "" {
		if !isHex8(want) {
			return "", fmt.Errorf("-ns %q is not 8 hex digits", want)
		}
		return want, nil
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var found []string
	for _, e := range ents {
		if !e.IsDir() || len(e.Name()) != 8 {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, e.Name(), "out")); err == nil {
			found = append(found, e.Name())
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("no goui namespace in %s yet; name one with -ns, or run a transfer once", dir)
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("%s holds %d namespaces (%v); name one with -ns", dir, len(found), found)
}

// putUpload seals a local file into the share's in\ folder and asks the helper
// to pull it (and install it, with -install). The upload chunks are removed
// here once the helper confirms.
func putUpload(args []string, cli shellCLI, c remoteConn) error {
	// Flags may come after the file ("disk put goui.exe -install goui"): take
	// them out first. All of put's flags have a value.
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		if strings.HasPrefix(args[i], "-") {
			flags = append(flags, args[i])
			if !strings.Contains(args[i], "=") && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, args[i])
	}
	fs := flag.NewFlagSet("disk put", flag.ContinueOnError)
	dir, ns, install := cli.diskDir, cli.ns, cli.install
	fs.StringVar(&dir, "disk-dir", dir, "")
	fs.StringVar(&ns, "ns", ns, "")
	fs.StringVar(&install, "install", install, "")
	if err := fs.Parse(flags); err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: goui remote disk put <file> [-install goui|plugin:<name>] [-disk-dir DIR] [-ns 8hex]")
	}
	src := pos[0]
	if dir == "" {
		return errors.New("disk put: give -disk-dir (the shared folder on this machine, e.g. G:\\goui-disk)")
	}
	switch {
	case install == "" || install == "goui" || install == "helper":
	case strings.HasPrefix(install, "plugin:"):
	default:
		return fmt.Errorf("-install %q: use goui or plugin:<name>", install)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if len(data) == 0 || len(data) > disktalk.UploadMax {
		return fmt.Errorf("disk put: the file must be 1 byte to %d MB", disktalk.UploadMax>>20)
	}
	// A large upload must not fail on the fixed 3-minute default; scale the
	// deadline by the file size unless the user set -timeout.
	c = c.withSizedTimeout(int64(len(data)))
	if ns, err = resolveNamespace(dir, ns, c); err != nil {
		return err
	}
	var uid [8]byte
	if _, err := rand.Read(uid[:]); err != nil {
		return err
	}
	key, err := linkKey()
	if err != nil {
		return err
	}
	keys := disktalk.NewKeys(key)
	in := filepath.Join(dir, ns, "in")
	if err := os.MkdirAll(in, 0o700); err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	var written []string
	cleanup := func() {
		for _, p := range written {
			_ = os.Remove(p)
		}
	}
	for idx, off := 0, 0; off < len(data); idx, off = idx+1, off+disktalk.UploadChunk {
		end := min(off+disktalk.UploadChunk, len(data))
		file, err := disktalk.Seal(keys.Upload(uid), disktalk.Header{Kind: disktalk.KindUpload, XID: uid, Index: uint32(idx), Attempt: 1}, data[off:end])
		if err != nil {
			cleanup()
			return err
		}
		p := filepath.Join(in, disktalk.UploadName(uid, uint32(idx)))
		written = append(written, p) // a failed write is removed too
		if err := os.WriteFile(p, file, 0o600); err != nil {
			cleanup()
			return err
		}
	}
	uidText := disktalk.XIDString(uid)
	m, err := diskSend(shellreq.DiskReq{Op: shellreq.DiskPull, UID: uidText, SHA: hex.EncodeToString(sum[:]), Name: filepath.Base(src)}, c)
	if err != nil {
		return fmt.Errorf("%w (the upload chunks are kept in %s)", err, in)
	}
	cleanup()
	fmt.Printf("uploaded %s (%d bytes) to %s\n", filepath.Base(src), len(data), remotePath(fmt.Sprint(m["path"])))
	if install == "" {
		return nil
	}
	m, err = diskSend(shellreq.DiskReq{Op: shellreq.DiskInstall, UID: uidText, Target: install}, c)
	if err != nil {
		return err
	}
	fmt.Printf("%v: %v\n", m["target"], m["msg"])
	return nil
}

// uploadRoot is where a pulled upload is staged on this machine.
func uploadRoot() string {
	dir := filepath.Join(goHome(), "goui", "shell")
	if shellSvc != nil {
		dir = shellSvc.Config().Dir
	}
	return filepath.Join(dir, "disk", "uploads")
}

// isUploadRef reports whether -f names an upload on the remote ("@<hex>", at
// least 4 digits) rather than a file here.
func isUploadRef(s string) bool {
	if !strings.HasPrefix(s, "@") {
		return false
	}
	ref := strings.ToLower(strings.TrimPrefix(s, "@"))
	return len(ref) >= 4 && strings.Trim(ref, "0123456789abcdef") == ""
}

// resolveUploadRef replaces a file_ref (sql or ps) with the content of a
// verified upload on this machine. Only the upload area is read, and only bytes
// that still match the recorded sha256. A script or query that merely starts
// with "@" is not a reference: the host marks a real one in file_ref.
func resolveUploadRef(root string, op uint8, arg string) (string, error) {
	var req map[string]json.RawMessage
	if json.Unmarshal([]byte(arg), &req) != nil {
		return arg, nil // not a JSON request: the family will say why
	}
	field := ""
	switch op {
	case rdpbridge.ExecSQL:
		field = "query"
	case rdpbridge.ExecPS, rdpbridge.ExecPSStream:
		field = "script"
	default:
		return arg, nil
	}
	var ref string
	if json.Unmarshal(req["file_ref"], &ref) != nil || ref == "" {
		return arg, nil
	}
	b, err := disktalk.StagedUpload(root, ref)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(b) {
		return "", fmt.Errorf("@%s is not UTF-8 text", ref)
	}
	req[field], _ = json.Marshal(string(b))
	delete(req, "file_ref")
	out, err := json.Marshal(req)
	return string(out), err
}

// diskSend sends one disk request through the session and returns its reply.
func diskSend(req shellreq.DiskReq, c remoteConn) (map[string]any, error) {
	quiet := c
	quiet.showStats = false
	arg, err := marshalArg(req)
	if err != nil {
		return nil, err
	}
	b, err := callRemoteData(remoteCall{op: rdpbridge.ExecDisk, arg: arg, render: func([]byte, uintptr) error { return nil }}, quiet)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// resolveNamespace is the helper's namespace folder: on the share when it is
// there, else from the helper itself (a fresh helper has made no out\ yet).
func resolveNamespace(dir, ns string, c remoteConn) (string, error) {
	if n, err := findNamespace(dir, ns); err == nil {
		return n, nil
	} else if ns != "" {
		return "", err
	}
	if m, err := diskSend(shellreq.DiskReq{Op: shellreq.DiskStatus}, c); err == nil {
		if v, _ := m["ns"].(string); v != "" {
			return v, nil
		}
	}
	return "", fmt.Errorf("no goui namespace in %s yet; name one with -ns", dir)
}

// shellOpCode maps a shell family name to its opcode.
func shellOpCode(name string) (uint8, error) {
	switch name {
	case "sql":
		return rdpbridge.ExecSQL, nil
	case "az":
		return rdpbridge.ExecAz, nil
	case "ps":
		return rdpbridge.ExecPS, nil
	case "recipe":
		return rdpbridge.ExecRecipe, nil
	case "job":
		return rdpbridge.ExecJob, nil
	case "ctx":
		return rdpbridge.ExecCtx, nil
	case "disk":
		return rdpbridge.ExecDisk, nil
	}
	return 0, fmt.Errorf("-op %q: use sql, az, ps, recipe, job, ctx or disk", name)
}

// queueRequest seals one request into the share's queue, for the helper to run
// without a screen session (it needs -disk-queue).
func queueRequest(args []string, cli shellCLI, c remoteConn) error {
	// Like put: the flags may follow the subcommand.
	fs := flag.NewFlagSet("disk queue", flag.ContinueOnError)
	var opName, arg string
	var wait int
	fs.StringVar(&opName, "op", "", "")
	fs.StringVar(&arg, "arg", "", "")
	fs.IntVar(&wait, "wait", 0, "wait up to this many seconds for the request's answer and print it")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: goui remote disk queue -op <family> -arg <request JSON>")
	}
	if cli.diskDir == "" {
		return errors.New("disk queue: give -disk-dir (the shared folder on this machine, e.g. G:\\goui-disk)")
	}
	op, err := shellOpCode(opName)
	if err != nil {
		return err
	}
	if arg == "" {
		return errors.New("disk queue: -arg is the request JSON the family would receive")
	}
	var v any
	if err := json.Unmarshal([]byte(arg), &v); err != nil {
		return fmt.Errorf("disk queue: -arg is not JSON: %w", err)
	}
	key, err := linkKey()
	if err != nil {
		return err
	}
	ns, err := resolveNamespace(cli.diskDir, cli.ns, c)
	if err != nil {
		return err
	}
	keys := disktalk.NewKeys(key)
	seq, rid, err := disktalk.Enqueue(cli.diskDir, ns, keys, op, arg, wait > 0)
	if err != nil {
		return err
	}
	fmt.Printf("queued request %d (op %#x) in %s\n", seq, op, filepath.Join(cli.diskDir, ns, "in"))
	if wait > 0 {
		out, err := readQueuedResponse(cli.diskDir, ns, keys, seq, rid, time.Duration(wait)*time.Second)
		if err != nil {
			return err
		}
		fmt.Println(string(out))
	}
	return nil
}

// readQueuedResponse waits for the helper's answer to request seq (with id rid)
// on the share and returns its data (or its error). The answer file is removed
// once read. A stale answer for an older request with the same sequence number
// is ignored, not printed.
func readQueuedResponse(dir, ns string, keys disktalk.Keys, seq uint64, rid string, wait time.Duration) ([]byte, error) {
	p := filepath.Join(dir, ns, "out", disktalk.ResponseDir, disktalk.ResponseName(seq))
	deadline := time.Now().Add(wait)
	for {
		if b, err := os.ReadFile(p); err == nil {
			if hdr, pt, err := disktalk.Open(keys.Queue(ns), b); err == nil &&
				hdr.Kind == disktalk.KindRequest && uint64(hdr.Index) == seq && hdr.Attempt == 3 {
				var m struct {
					Seq  uint64 `json:"seq"`
					RID  string `json:"rid"`
					OK   bool   `json:"ok"`
					Data []byte `json:"data"`
					Err  string `json:"err"`
				}
				if err := json.Unmarshal(pt, &m); err == nil && m.Seq == seq && m.RID == rid {
					_ = os.Remove(p)
					if !m.OK {
						if m.Err == "" {
							m.Err = "the request failed"
						}
						return nil, errors.New(m.Err)
					}
					return m.Data, nil
				}
			}

		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("no answer after %v (the request may still run; its answer stays in %s)", wait, p)
		}
		time.Sleep(time.Second)
	}
}

type remoteHelperState struct {
	Host  string `json:"remote_host"`
	State string `json:"remote_state"`
}

// queuedRemoteStates asks every helper namespace for its workstation state over
// the redirected drive. It needs -disk-queue and never reads remote pixels.
func queuedRemoteStates(wait time.Duration) ([]remoteHelperState, error) {
	dir, _, ok := envx.Lookup("GOUI_DISK_DIR")
	dir = strings.TrimSpace(dir)
	if !ok || dir == "" {
		return nil, errors.New("GOUI_DISK_DIR is not set")
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	key, err := linkKey()
	if err != nil {
		return nil, err
	}
	keys := disktalk.NewKeys(key)
	var states []remoteHelperState
	for _, e := range ents {
		ns := e.Name()
		if !e.IsDir() || !isHex8(ns) {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, ns, "in", disktalk.QueueHeadName)); err != nil {
			continue
		}
		state, err := queuedRemoteStateFrom(dir, ns, keys, wait)
		if err == nil {
			states = append(states, state)
		}
	}
	return states, nil
}

func queuedRemoteStateFrom(dir, ns string, keys disktalk.Keys, wait time.Duration) (remoteHelperState, error) {
	seq, rid, err := disktalk.Enqueue(dir, ns, keys, rdpbridge.ExecDisk, `{"op":"status"}`, true)
	if err != nil {
		return remoteHelperState{}, err
	}
	out, err := readQueuedResponse(dir, ns, keys, seq, rid, wait)
	if err != nil {
		return remoteHelperState{}, err
	}
	var status remoteHelperState
	if err := json.Unmarshal(out, &status); err != nil {
		return remoteHelperState{}, err
	}
	switch status.State {
	case "unlocked", "locked":
		return status, nil
	default:
		return remoteHelperState{}, errors.New("the helper did not report its remote workstation state")
	}
}

func queuedRemoteStateForSession(session string, wait time.Duration) (string, bool) {
	states, err := queuedRemoteStates(wait)
	if err != nil {
		return "", false
	}
	session = strings.ToLower(session)
	for _, st := range states {
		host := strings.ToLower(strings.TrimSpace(st.Host))
		if host != "" && strings.HasPrefix(session, host) {
			return st.State, true
		}
	}
	return "", false
}

// installUpload replaces the helper itself or a plugin executable with a
// verified upload. A running exe can be renamed on Windows, not overwritten.
func installUpload(target, path string) (string, error) {
	switch {
	case target == "goui" || target == "helper":
		exe, err := os.Executable()
		if err != nil {
			return "", err
		}
		if err := replaceFile(exe, path); err != nil {
			return "", err
		}
		go func() {
			// Give the install reply time to reach the host before this process ends.
			time.Sleep(3 * time.Second)
			if err := restartHelper(0); err != nil {
				rdpbridge.Logf("disk: the new goui could not start: %v", err)
			}
		}()
		return "goui replaced; the helper restarts", nil
	case strings.HasPrefix(target, "plugin:"):
		name := strings.TrimPrefix(target, "plugin:")
		m, err := registry().Get(name)
		if err != nil {
			return "", err
		}
		exe, err := m.FindExe(pluginExe[name])
		if err != nil {
			return "", err
		}
		if err := replaceFile(exe, path); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s replaced at %s (restart it to use the new one)", name, exe), nil
	}
	return "", fmt.Errorf("unknown install target %q (goui or plugin:<name>)", target)
}

// replaceFile puts src over dst, keeping the old dst as a .old file (a unique
// one, since a running exe cannot be deleted).
func replaceFile(dst, src string) error {
	old := fmt.Sprintf("%s.%d.old", dst, time.Now().Unix())
	if err := os.Rename(dst, old); err != nil {
		return err
	}
	if err := copyFile(src, dst); err != nil {
		_ = os.Rename(old, dst)
		return err
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func num0(v any) int64 {
	f, _ := v.(float64)
	return int64(f)
}
