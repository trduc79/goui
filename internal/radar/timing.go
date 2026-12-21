package radar

import (
	"sort"
	"time"
)

// The timing model (docs/plan-radar.md 6.4): what history says a run takes,
// and what that means for today's expected finish. Robust statistics (median,
// p90), not the mean, so one bad morning does not move the baseline.

// Run is one recorded run of a node (a pipeline, an activity, a job, a refresh).
type Run struct {
	Node   string    `json:"node"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	Status string    `json:"status"` // Succeeded, Failed, Cancelled, Running
	Queue  int64     `json:"queue_s,omitempty"`
}

// Dur is the run's duration in seconds (0 while it runs or if unknown).
func (r Run) Dur() int64 {
	if r.End.IsZero() || r.End.Before(r.Start) {
		return 0
	}
	return int64(r.End.Sub(r.Start).Seconds())
}

func (r Run) ok() bool { return r.Status == "Succeeded" }

// Stats is what the history of one node says.
type Stats struct {
	Node   string  `json:"node"`
	N      int     `json:"n"`
	OKRate float64 `json:"ok_rate"`
	P50    int64   `json:"p50_s"`
	P90    int64   `json:"p90_s"`
	Queue  int64   `json:"queue_p50_s,omitempty"`
}

// Timing keeps the runs of the nodes in memory.
type Timing struct {
	runs map[string][]Run
}

// NewTiming makes an empty model.
func NewTiming() *Timing { return &Timing{runs: map[string][]Run{}} }

// Add records one run.
func (t *Timing) Add(r Run) {
	if t.runs == nil {
		t.runs = map[string][]Run{}
	}
	t.runs[r.Node] = append(t.runs[r.Node], r)
}

// Stats summarizes a node. Only finished runs count for the durations; Running
// ones count for nothing.
func (t *Timing) Stats(node string) Stats {
	return statsOf(node, t.runs[node])
}

// Weekday splits the history by day of week (in the run's own location).
func (t *Timing) Weekday(node string, wd time.Weekday) Stats {
	var sel []Run
	for _, r := range t.runs[node] {
		if r.Start.Weekday() == wd {
			sel = append(sel, r)
		}
	}
	return statsOf(node, sel)
}

func statsOf(node string, runs []Run) Stats {
	st := Stats{Node: node}
	var durs, queues []int64
	ok, finished := 0, 0
	for _, r := range runs {
		if r.Status == "Running" {
			continue
		}
		finished++
		if r.ok() {
			ok++
		}
		if d := r.Dur(); d > 0 {
			durs = append(durs, d)
		}
		if r.Queue > 0 {
			queues = append(queues, r.Queue)
		}
	}
	st.N = finished
	if finished > 0 {
		st.OKRate = float64(ok) / float64(finished)
	}
	st.P50, st.P90 = percentile(durs, 50), percentile(durs, 90)
	st.Queue = percentile(queues, 50)
	return st
}

// percentile is the nearest-rank percentile (for an even count, p50 is the
// lower of the two middle values).
func percentile(v []int64, p int) int64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]int64(nil), v...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	rank := (p*len(s) + 99) / 100 // ceil(p/100 * n)
	if rank < 1 {
		rank = 1
	}
	if rank > len(s) {
		rank = len(s)
	}
	return s[rank-1]
}

// dur is the expected duration of a node: its p50, or nothing when it has no
// history.
func (t *Timing) dur(node string) time.Duration {
	return time.Duration(t.Stats(node).P50) * time.Second
}

// ETA computes the expected finish of every node: a node starts when its
// slowest direct input ends (or now, for a source) and takes its p50. A node
// with no history finishes when it starts. Cycles are cut.
func (t *Timing) ETA(g *Graph, now time.Time) map[string]time.Time {
	end := map[string]time.Time{}
	visiting := map[string]bool{}
	var visit func(n string) time.Time
	visit = func(n string) time.Time {
		if e, ok := end[n]; ok {
			return e
		}
		if visiting[n] {
			return now
		}
		visiting[n] = true
		start := now
		for _, u := range g.Upstream(n, 1) {
			if e := visit(u); e.After(start) {
				start = e
			}
		}
		delete(visiting, n)
		e := start.Add(t.dur(n))
		end[n] = e
		return e
	}
	for _, n := range g.Keys() {
		visit(n)
	}
	return end
}

// CriticalPath is the chain of nodes that decides a target's finish: from a
// source to the target, each step the input that ends last.
func (t *Timing) CriticalPath(g *Graph, target string, now time.Time) []string {
	eta := t.ETA(g, now)
	path := []string{target}
	seen := map[string]bool{target: true}
	for cur := target; ; {
		best, varEnd := "", time.Time{}
		for _, u := range g.Upstream(cur, 1) {
			if seen[u] {
				continue // a cycle: never walk it twice
			}
			if e := eta[u]; e.After(varEnd) {
				best, varEnd = u, e
			}
		}
		if best == "" {
			break
		}
		seen[best] = true
		path = append(path, best)
		cur = best
	}
	for i, j := 0, len(path)-1; i < j; i, j = i+1, j-1 {
		path[i], path[j] = path[j], path[i]
	}
	return path
}

// Slack is how much room a target has before its due time: negative means it
// cannot make it.
func (t *Timing) Slack(g *Graph, target string, due, now time.Time) time.Duration {
	return due.Sub(t.ETA(g, now)[target])
}
