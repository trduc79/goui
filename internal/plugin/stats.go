package plugin

import (
	"fmt"
	"sort"
	"sync"
	"time"
)

// Metrics about plugin calls, shown by `goui helper serve -debug`. Only the
// plugin's name and the manifest-checked command name are recorded: arguments
// and error text can quote what the user asked for, so they are never kept.

// CallStat is what one plugin call cost.
type CallStat struct {
	Plugin    string
	Command   string        // the first argument, which the manifest has checked
	Duration  time.Duration // the whole call, including any hub start
	HubWait   time.Duration // time spent making sure the hub was up
	OutBytes  int           // bytes of output returned (after truncation)
	Truncated bool          // the output was cut to the manifest's MaxOutput
	Err       bool
	Timeout   bool // the call ended because its context did
}

// PluginStat adds up the calls of one plugin.
type PluginStat struct {
	Plugin    string
	Calls     int64
	Errors    int64
	Timeouts  int64
	Truncated int64
	Total     time.Duration
	Last      time.Duration
	Max       time.Duration
	HubWait   time.Duration // total
	HubStarts int64         // calls that waited noticeably for the hub
	OutBytes  int64
	LastCmd   string
	LastAt    time.Time
}

// Avg is the mean duration of a call.
func (p PluginStat) Avg() time.Duration {
	if p.Calls == 0 {
		return 0
	}
	return p.Total / time.Duration(p.Calls)
}

// hubStartedAfter is the hub wait above which a call counts as having started
// the hub (an already-running hub answers the liveness check in a few ms).
const hubStartedAfter = 200 * time.Millisecond

// StatBook holds the stats of every plugin. It is safe for concurrent use.
type StatBook struct {
	mu      sync.Mutex
	by      map[string]*PluginStat
	onCall  func(c CallStat, total PluginStat) // optional; called after each call, outside the lock
	changed bool
}

// SetOnCall sets (or, with nil, removes) the function called after each recorded
// call. It runs on the calling goroutine, outside the book's lock.
func (b *StatBook) SetOnCall(f func(c CallStat, total PluginStat)) {
	b.mu.Lock()
	b.onCall = f
	b.mu.Unlock()
}

// HasOnCall reports whether a per-call function is set.
func (b *StatBook) HasOnCall() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.onCall != nil
}

// Stats is the process-wide book Manifest.Run records into.
var Stats = &StatBook{by: map[string]*PluginStat{}}

// Record adds one call.
func (b *StatBook) Record(c CallStat) {
	b.mu.Lock()
	p := b.by[c.Plugin]
	if p == nil {
		p = &PluginStat{Plugin: c.Plugin}
		b.by[c.Plugin] = p
	}
	p.Calls++
	if c.Err {
		p.Errors++
	}
	if c.Timeout {
		p.Timeouts++
	}
	if c.Truncated {
		p.Truncated++
	}
	p.Total += c.Duration
	p.Last = c.Duration
	if c.Duration > p.Max {
		p.Max = c.Duration
	}
	p.HubWait += c.HubWait
	if c.HubWait > hubStartedAfter {
		p.HubStarts++
	}
	p.OutBytes += int64(c.OutBytes)
	p.LastCmd = c.Command
	p.LastAt = time.Now()
	b.changed = true
	total, cb := *p, b.onCall
	b.mu.Unlock()
	if cb != nil {
		cb(c, total)
	}
}

// Snapshot returns the stats of every plugin that has been called, by name.
func (b *StatBook) Snapshot() []PluginStat {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]PluginStat, 0, len(b.by))
	for _, p := range b.by {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Plugin < out[j].Plugin })
	return out
}

// TakeChanged returns the snapshot and true when a call was recorded since the
// last time it was asked, so a periodic report stays quiet while idle.
func (b *StatBook) TakeChanged() ([]PluginStat, bool) {
	b.mu.Lock()
	changed := b.changed
	b.changed = false
	b.mu.Unlock()
	if !changed {
		return nil, false
	}
	return b.Snapshot(), true
}

// Reset forgets everything (used by tests).
func (b *StatBook) Reset() {
	b.mu.Lock()
	b.by = map[string]*PluginStat{}
	b.changed = false
	b.mu.Unlock()
}

// FormatCall is the one-line debug text for a finished call. It is kept short
// (the billboard's debug area cuts a line at about 95 characters); the totals
// have their own line, FormatTotal.
func FormatCall(c CallStat) string {
	state := "ok"
	switch {
	case c.Timeout:
		state = "timeout"
	case c.Err:
		state = "failed"
	}
	s := fmt.Sprintf("plugin %s %s: %s %s", c.Plugin, c.Command, state, round(c.Duration))
	if c.HubWait > hubStartedAfter {
		s += fmt.Sprintf(" (hub start %s)", round(c.HubWait))
	}
	s += fmt.Sprintf(", out %s", bytesText(int64(c.OutBytes)))
	if c.Truncated {
		s += " cut"
	}
	return s
}

// FormatTotal is the one-line summary of one plugin's calls so far.
func FormatTotal(p PluginStat) string {
	s := fmt.Sprintf("%s: %d calls, %d failed, avg %s, max %s", p.Plugin, p.Calls, p.Errors, round(p.Avg()), round(p.Max))
	if p.Timeouts > 0 {
		s += fmt.Sprintf(", %d timeouts", p.Timeouts)
	}
	if p.HubStarts > 0 {
		s += fmt.Sprintf(", %d hub starts", p.HubStarts)
	}
	return s
}

func round(d time.Duration) string {
	switch {
	case d < time.Millisecond:
		return "<1ms"
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	default:
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
}

func bytesText(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%dB", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1fKB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1fMB", float64(n)/(1<<20))
	}
}
