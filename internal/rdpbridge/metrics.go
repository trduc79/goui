package rdpbridge

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Metrics collects timings and counters for one run so it is clear where the
// time goes: connecting, typing, waiting for the helper, reading the screen, or
// repairing lost frames. All methods are safe from any goroutine.
type Metrics struct {
	mu    sync.Mutex
	start time.Time
	durs  map[string]time.Duration
	cnts  map[string]int64
	maxes map[string]time.Duration
	disk  *DiskInfo
}

// Stats is the process-wide collector.
var Stats = NewMetrics()

// The lines typed since the process started, by input mode. Unlike Stats they
// are never reset (a new connection resets Stats), so the audit log can take
// the difference over one command, reconnects included.
var typedForeground, typedBackground atomic.Int64

func countTypedLine(posted bool) {
	if posted {
		typedBackground.Add(1)
	} else {
		typedForeground.Add(1)
	}
}

// TypedLines returns how many lines this process has typed into remote
// sessions with real keystrokes (foreground) and with posted key messages
// (background).
func TypedLines() (foreground, background int64) {
	return typedForeground.Load(), typedBackground.Load()
}

// NewMetrics returns an empty collector whose clock starts now.
func NewMetrics() *Metrics {
	return &Metrics{start: time.Now(), durs: map[string]time.Duration{}, cnts: map[string]int64{}, maxes: map[string]time.Duration{}}
}

// Reset clears everything and restarts the clock.
func (m *Metrics) Reset() {
	m.mu.Lock()
	m.start = time.Now()
	m.durs = map[string]time.Duration{}
	m.cnts = map[string]int64{}
	m.maxes = map[string]time.Duration{}
	// The disk state is not a link metric: it is updated by the disk path itself
	// and kept across a new connection, or it would vanish for minutes.
	m.mu.Unlock()
}

// DiskInfo is the disk path's state at one moment, for the dashboard: drive
// health and what the transfers did. The helper fills it (docs/plan-disktalk.md).
type DiskInfo struct {
	State  string `json:"state"`           // off, unknown, ok, slow, stalled, down
	KBs    int    `json:"kbs,omitempty"`   // measured write rate, KB/s
	Xfers  int    `json:"xfers"`           // transfers in flight
	Chunks int64  `json:"chunks"`          // chunks written to the drive
	Bytes  int64  `json:"bytes"`           // compressed bytes written
	Stuck  int    `json:"stuck,omitempty"` // abandoned drive workers
	Err    string `json:"err,omitempty"`   // last drive error code
}

// SetDisk records the disk path's state for the next Snapshot.
func (m *Metrics) SetDisk(d DiskInfo) {
	m.mu.Lock()
	m.disk = &d
	m.mu.Unlock()
}

// Add adds d to the named duration and counts one occurrence.
func (m *Metrics) Add(name string, d time.Duration) {
	m.mu.Lock()
	m.durs[name] += d
	m.cnts[name+"#"]++
	if d > m.maxes[name] {
		m.maxes[name] = d
	}
	m.mu.Unlock()
}

// Inc adds n to the named counter.
func (m *Metrics) Inc(name string, n int64) {
	m.mu.Lock()
	m.cnts[name] += n
	m.mu.Unlock()
}

// Since records the time since t0 under name.
func (m *Metrics) Since(name string, t0 time.Time) { m.Add(name, time.Since(t0)) }

func (m *Metrics) dur(name string) time.Duration { return m.durs[name] }
func (m *Metrics) n(name string) int64           { return m.cnts[name] }
func (m *Metrics) occ(name string) int64         { return m.cnts[name+"#"] }

func secs(d time.Duration) string { return fmt.Sprintf("%.2fs", d.Seconds()) }

func bar(frac float64) string {
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	n := int(frac*20 + 0.5)
	return strings.Repeat("█", n) + strings.Repeat("░", 20-n)
}

// PhaseStat is one timed phase in a Snapshot.
type PhaseStat struct {
	Ms    float64 `json:"ms"`
	N     int64   `json:"n"`
	MaxMs float64 `json:"max_ms"`
}

// Snapshot is the metrics at one moment, in a form the dashboard reads.
type Snapshot struct {
	ElapsedMs float64              `json:"elapsed_ms"`
	Phases    map[string]PhaseStat `json:"phases"`
	Counts    map[string]int64     `json:"counts"`
	Hints     []string             `json:"hints"`
	Disk      *DiskInfo            `json:"disk,omitempty"`
}

// Snapshot copies the current metrics.
func (m *Metrics) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := Snapshot{
		ElapsedMs: float64(time.Since(m.start)) / float64(time.Millisecond),
		Phases:    map[string]PhaseStat{},
		Counts:    map[string]int64{},
	}
	if m.disk != nil {
		d := *m.disk // a copy: a caller must not see it change under it
		s.Disk = &d
	}
	for k, d := range m.durs {
		s.Phases[k] = PhaseStat{Ms: float64(d) / float64(time.Millisecond), N: m.cnts[k+"#"], MaxMs: float64(m.maxes[k]) / float64(time.Millisecond)}
	}
	for k, v := range m.cnts {
		if !strings.HasSuffix(k, "#") {
			s.Counts[k] = v
		}
	}
	s.Hints = m.hints(time.Since(m.start))
	return s
}

// Report renders a small text dashboard: time per phase with its share of the
// run, then the typing, screen and link figures behind it, then hints about
// the largest cost.
func (m *Metrics) Report() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	elapsed := time.Since(m.start)
	var b strings.Builder
	fmt.Fprintf(&b, "\n── goui performance ─────────────────────────────────────────\n")
	fmt.Fprintf(&b, "elapsed %s\n", secs(elapsed))
	phase := func(label, key, detail string) {
		d := m.dur(key)
		if m.occ(key) == 0 {
			return
		}
		fmt.Fprintf(&b, "%-9s %7s  %s %3.0f%%  x%d  %s\n", label, secs(d), bar(float64(d)/float64(elapsed)), 100*float64(d)/float64(elapsed), m.occ(key), detail)
	}
	phase("connect", "connect", fmt.Sprintf("bring %s · find code %s · knock typing %s · wait for hello %s",
		secs(m.dur("connect.bring")), secs(m.dur("connect.code")), secs(m.dur("connect.knock")), secs(m.dur("connect.hello"))))
	phase("send", "call.send", "typing the request and getting it acknowledged")
	phase("wait", "call.wait", "helper runs the task and the result comes back over the screen")
	phase("goodbye", "goodbye", "")

	fmt.Fprintf(&b, "\ntyping    lines %d · chars %d · input %s (%.1f ms/char) · focus checks %s · before each line %s\n",
		m.n("type.lines"), m.n("type.chars"), secs(m.dur("type.send")), perChar(m.dur("type.send"), m.n("type.chars")),
		secs(m.dur("type.check")), secs(m.dur("type.prelude")))
	if r := m.n("type.retypes"); r > 0 {
		fmt.Fprintf(&b, "          lines retyped after focus was lost: %d\n", r)
	}
	if r := m.n("type.refused"); r > 0 {
		fmt.Fprintf(&b, "          lines refused (code hidden, red or busy), sent again by the link: %d\n", r)
	}
	fmt.Fprintf(&b, "screen    typer looks %d (avg %s) · reader captures %d (avg %s) · frames read %d\n",
		m.occ("capture.look"), avg(m.dur("capture.look"), m.occ("capture.look")),
		m.occ("capture.read"), avg(m.dur("capture.read"), m.occ("capture.read")), m.n("capture.frames"))
	fmt.Fprintf(&b, "link      sent: data %d, ack %d, resent %d · received: data %d, duplicate %d, early %d, damaged %d\n",
		m.n("link.tx.data"), m.n("link.tx.ack"), m.n("link.tx.resend"),
		m.n("link.rx.data"), m.n("link.rx.dup"), m.n("link.rx.ahead"), m.n("link.rx.bad"))

	hints := m.hints(elapsed)
	if len(hints) > 0 {
		sort.Strings(hints)
		fmt.Fprintf(&b, "\nwhere to improve:\n")
		for _, h := range hints {
			fmt.Fprintf(&b, "  - %s\n", h)
		}
	}
	return b.String()
}

func perChar(d time.Duration, chars int64) float64 {
	if chars == 0 {
		return 0
	}
	return float64(d.Milliseconds()) / float64(chars)
}

func avg(d time.Duration, n int64) string {
	if n == 0 {
		return "-"
	}
	return (d / time.Duration(n)).Round(time.Millisecond).String()
}

// hints names the largest costs. The caller holds m.mu.
func (m *Metrics) hints(elapsed time.Duration) []string {
	var hints []string
	send, wait := m.dur("call.send"), m.dur("call.wait")
	if typ := m.dur("type.send"); elapsed > 0 && typ*100 > elapsed*35 {
		hints = append(hints, fmt.Sprintf("keys typed into the session take %.0f%% of the run: lower -type-delay (now ~%.1f ms/char)", 100*float64(typ)/float64(elapsed), perChar(typ, m.n("type.chars"))))
	}
	if m.dur("type.prelude") > 0 && send > 0 && m.dur("type.prelude")*4 > send {
		hints = append(hints, "the click and focus check before each line is over a quarter of the send time")
	}
	if wait > send && wait > time.Second {
		hints = append(hints, "waiting for the helper dominates: its task, or the result codes (raise/lower -dwell on the helper)")
	}
	if m.n("link.tx.resend") > 0 || m.n("link.rx.bad") >= 3 {
		hints = append(hints, "frames were lost or damaged and repaired: check -dwell (codes missed) and -type-delay (keys dropped)")
	}
	if c := m.dur("connect"); c*5 > elapsed*2 && m.occ("connect") > 0 {
		hints = append(hints, "connecting is over 40% of the run: reuse one session for several commands")
	}
	if m.disk != nil {
		switch m.disk.State {
		case "stalled":
			hints = append(hints, "the redirected drive is stalled: check the RDP connection; the helper retries with backoff")
		case "down":
			hints = append(hints, "the redirected drive is down: reconnect the RDP client or check drive redirection")
		}
	}
	sort.Strings(hints)
	return hints
}
