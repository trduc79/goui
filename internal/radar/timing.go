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
	ID     string    `json:"id,omitempty"` // dedupes a re-ingested run
	Node   string    `json:"node"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	Status string    `json:"status"` // Succeeded, Failed, Cancelled, Running
	Queue  int64     `json:"queue_s,omitempty"`
	Rows   int64     `json:"rows,omitempty"`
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
	ids  map[string]bool
	loc  *time.Location // the business zone, for weekday statistics
}

// NewTiming makes an empty model. The optional location is the business zone
// (UTC when it is not given).
func NewTiming(loc ...*time.Location) *Timing {
	t := &Timing{runs: map[string][]Run{}, ids: map[string]bool{}, loc: time.UTC}
	if len(loc) > 0 && loc[0] != nil {
		t.loc = loc[0]
	}
	return t
}

// Add records one run. A run with an ID that was already added is ignored, so
// re-ingesting a feed does not double-count it.
func (t *Timing) Add(r Run) {
	if t.runs == nil {
		t.runs = map[string][]Run{}
	}
	if t.ids == nil {
		t.ids = map[string]bool{}
	}
	if r.ID != "" {
		k := r.Node + "\x00" + r.ID
		if t.ids[k] {
			return
		}
		t.ids[k] = true
	}
	t.runs[r.Node] = append(t.runs[r.Node], r)
}

// Stats summarizes a node. Only finished runs count for the durations; Running
// ones count for nothing.
func (t *Timing) Stats(node string) Stats {
	return statsOf(node, t.runs[node])
}

// Weekday splits the history by day of week in the business zone.
func (t *Timing) Weekday(node string, wd time.Weekday) Stats {
	loc := t.loc
	if loc == nil {
		loc = time.UTC
	}
	var sel []Run
	for _, r := range t.runs[node] {
		if r.Start.In(loc).Weekday() == wd {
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

// Nodes lists the nodes that have runs, sorted.
func (t *Timing) Nodes() []string {
	out := make([]string, 0, len(t.runs))
	for n := range t.runs {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Runs returns a node's runs (oldest first, as they were added).
func (t *Timing) Runs(node string) []Run { return t.runs[node] }

// NormalRows is the median row count of a node's runs that have one.
func (t *Timing) NormalRows(node string) float64 {
	var rows []float64
	for _, r := range t.runs[node] {
		if r.Rows > 0 {
			rows = append(rows, float64(r.Rows))
		}
	}
	if len(rows) == 0 {
		return 0
	}
	sort.Float64s(rows)
	return medianOf(rows)
}

// dur is the expected duration of a node: its p50, or nothing when it has no
// history.
func (t *Timing) dur(node string) time.Duration {
	return time.Duration(t.Stats(node).P50) * time.Second
}

// scc returns each node's strongly connected component and the components in
// reverse topological order (a component comes before the ones it points to).
// Tarjan's algorithm, so a cycle is condensed instead of cut at random.
func scc(g *Graph, keys []string) (map[string]int, [][]string) {
	index := map[string]int{}
	low := map[string]int{}
	onStack := map[string]bool{}
	comp := map[string]int{}
	var stack []string
	var comps [][]string
	next := 0
	var strong func(v string)
	strong = func(v string) {
		index[v], low[v] = next, next
		next++
		stack = append(stack, v)
		onStack[v] = true
		for _, w := range g.Downstream(v, 1) {
			if _, seen := index[w]; !seen {
				strong(w)
				if low[w] < low[v] {
					low[v] = low[w]
				}
			} else if onStack[w] && index[w] < low[v] {
				low[v] = index[w]
			}
		}
		if low[v] == index[v] {
			var members []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				comp[w] = len(comps)
				members = append(members, w)
				if w == v {
					break
				}
			}
			comps = append(comps, members)
		}
	}
	for _, k := range keys {
		if _, seen := index[k]; !seen {
			strong(k)
		}
	}
	return comp, comps
}

// ETA computes the expected finish of every node: a node starts when its
// slowest upstream component ends (or now, for a source) and takes its p50. A
// cycle is one component: its members start together, after everything that
// feeds it, and its end is the slowest member. A node with no history finishes
// when it starts.
func (t *Timing) ETA(g *Graph, now time.Time) map[string]time.Time {
	keys := g.Keys()
	comp, comps := scc(g, keys)
	compEnd := make([]time.Time, len(comps))
	end := map[string]time.Time{}
	// comps are in reverse topological order: walk them backwards so every
	// predecessor component is decided first.
	for i := len(comps) - 1; i >= 0; i-- {
		start := now
		for _, n := range comps[i] {
			for _, u := range g.Upstream(n, 1) {
				if comp[u] == i {
					continue // inside the cycle
				}
				if e := compEnd[comp[u]]; e.After(start) {
					start = e
				}
			}
		}
		var maxDur time.Duration
		for _, n := range comps[i] {
			d := t.dur(n)
			end[n] = start.Add(d)
			if d > maxDur {
				maxDur = d
			}
		}
		compEnd[i] = start.Add(maxDur)
	}
	return end
}

// CriticalPath is the chain of nodes that decides a target's finish: from a
// source to the target, each step the input that ends last. A cycle never
// repeats a node.
func (t *Timing) CriticalPath(g *Graph, target string, now time.Time) []string {
	eta := t.ETA(g, now)
	path := []string{target}
	seen := map[string]bool{target: true}
	for cur := target; ; {
		best, bestEnd := "", time.Time{}
		for _, u := range g.Upstream(cur, 1) {
			if seen[u] {
				continue
			}
			if e := eta[u]; e.After(bestEnd) {
				best, bestEnd = u, e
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
// cannot make it. An unknown target has no ETA, so its slack is unknown too
// (reported as 0 with ok=false).
func (t *Timing) Slack(g *Graph, target string, due, now time.Time) (time.Duration, bool) {
	eta, ok := t.ETA(g, now)[target]
	if !ok {
		return 0, false
	}
	return due.Sub(eta), true
}
