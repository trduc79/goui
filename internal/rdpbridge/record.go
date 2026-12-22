package rdpbridge

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// MetricsDir (~/goui/metrics) is where each side writes its run record, one JSON-lines file per
// side (host.jsonl, helper.jsonl). The dashboard command reads these files, so
// it can be started at any time, before or after the host or helper.
func MetricsDir() string {
	base, err := os.UserHomeDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "goui", "metrics")
}

// Event is one line of a run record.
type Event struct {
	T    time.Time `json:"t"`
	Kind string    `json:"k"`           // "log" or "metrics"
	Msg  string    `json:"m,omitempty"` // log line
	Snap *Snapshot `json:"snap,omitempty"`
}

// Recorder appends log lines and periodic metrics snapshots to a side's file.
type Recorder struct {
	mu   sync.Mutex
	f    *os.File
	stop chan struct{}
	done chan struct{}
	last string
}

const maxRecordSize = 4 << 20

// StartRecorder begins recording for side ("host", "helper", ...). Every Logf
// line is also written to the file, and the metrics are written once a second
// while they change. The previous record is kept as <side>.jsonl.1 and the new
// one starts empty. Call Stop to write the final snapshot.
func StartRecorder(side string) (*Recorder, error) {
	dir := MetricsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, side+".jsonl")
	if st, err := os.Stat(path); err == nil && st.Size() > 0 {
		_ = os.Remove(path + ".1")
		_ = os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	r := &Recorder{f: f, stop: make(chan struct{}), done: make(chan struct{})}
	prev := Logf
	Logf = func(format string, args ...any) {
		prev(format, args...)
		r.write(Event{T: time.Now(), Kind: "log", Msg: fmt.Sprintf(format, args...)})
	}
	go r.loop()
	return r, nil
}

func (r *Recorder) write(e Event) {
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return
	}
	if st, err := r.f.Stat(); err == nil && st.Size() > maxRecordSize {
		// A very long run: start over rather than grow without bound.
		_ = r.f.Truncate(0)
	}
	_, _ = r.f.Write(append(b, '\n'))
}

func (r *Recorder) snapshot(force bool) bool { return r.snapshotOf(Stats, force) }

// snapshotOf writes m's state when it changed since the last write (or when
// force is set) and reports whether it wrote. A caller gives its own Metrics
// so a test does not depend on whatever else the process collected.
func (r *Recorder) snapshotOf(m *Metrics, force bool) bool {
	s := m.Snapshot()
	key := fmt.Sprint(s.Counts, s.Disk)
	names := make([]string, 0, len(s.Phases))
	for k := range s.Phases {
		names = append(names, k)
	}
	sort.Strings(names) // a map's order changes every run; the key must not
	for _, k := range names {
		key += fmt.Sprint(k, s.Phases[k].N)
	}
	if !force && key == r.last {
		return false
	}
	r.last = key
	r.write(Event{T: time.Now(), Kind: "metrics", Snap: &s})
	return true
}

// recordTick is how often the loop looks at the metrics and heartbeatEvery is
// how often an unchanged record is rewritten anyway, so a portal can tell a
// running but idle side from one that stopped. Variables for tests.
var (
	recordTick     = time.Second
	heartbeatEvery = time.Minute
)

func (r *Recorder) loop() {
	defer close(r.done)
	tk := time.NewTicker(recordTick)
	defer tk.Stop()
	lastWrite := time.Now()
	for {
		select {
		case <-tk.C:
			if r.snapshot(false) {
				lastWrite = time.Now()
			} else if time.Since(lastWrite) >= heartbeatEvery {
				r.snapshot(true)
				lastWrite = time.Now()
			}
		case <-r.stop:
			return
		}
	}
}

// Stop writes the final snapshot and closes the file.
func (r *Recorder) Stop() {
	if r == nil {
		return
	}
	select {
	case <-r.stop:
		return
	default:
	}
	close(r.stop)
	<-r.done
	r.snapshot(true)
	r.mu.Lock()
	if r.f != nil {
		_ = r.f.Close()
		r.f = nil
	}
	r.mu.Unlock()
}
