package radar

import (
	"testing"
	"time"
)

func runAt(node string, start time.Time, secs int64, status string) Run {
	return Run{Node: node, Start: start, End: start.Add(time.Duration(secs) * time.Second), Status: status}
}

func TestTimingStats(t *testing.T) {
	base := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	tm := NewTiming()
	for i, d := range []int64{100, 200, 300, 400} {
		tm.Add(runAt("PL_A", base.Add(time.Duration(i)*time.Hour), d, "Succeeded"))
	}
	tm.Add(runAt("PL_A", base.Add(5*time.Hour), 900, "Failed"))
	tm.Add(Run{Node: "PL_A", Start: base.Add(6 * time.Hour), Status: "Running"})
	st := tm.Stats("PL_A")
	if st.N != 5 || st.OKRate != 0.8 || st.P50 != 300 || st.P90 != 900 {
		t.Errorf("stats = %+v", st)
	}
	// 21 Dec 2026 is a Monday: the first four runs are all that day.
	if mon := tm.Weekday("PL_A", time.Monday); mon.N != 5 {
		t.Errorf("monday = %+v", mon)
	}
	if tue := tm.Weekday("PL_A", time.Tuesday); tue.N != 0 || tue.P50 != 0 {
		t.Errorf("tuesday = %+v", tue)
	}
}

func TestTimingETAAndCriticalPath(t *testing.T) {
	now := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	tm := NewTiming()
	for node, d := range map[string]int64{"a": 600, "b": 1200, "c": 1800, "d": 300} {
		tm.Add(runAt(node, now.Add(-24*time.Hour), d, "Succeeded"))
	}
	g := NewGraph()
	for _, e := range [][2]string{{"a", "b"}, {"a", "c"}, {"b", "d"}, {"c", "d"}} {
		g.AddEdge(Edge{From: e[0], To: e[1], Kind: EdgeReads}, now)
	}
	eta := tm.ETA(g, now)
	// a 10m; b starts after a (30m); c after a (40m); d after the slower c (45m).
	want := map[string]time.Duration{"a": 10 * time.Minute, "b": 30 * time.Minute, "c": 40 * time.Minute, "d": 45 * time.Minute}
	for n, w := range want {
		if got := eta[n].Sub(now); got != w {
			t.Errorf("eta[%s] = %v, want %v", n, got, w)
		}
	}
	if path := tm.CriticalPath(g, "d", now); len(path) != 3 || path[0] != "a" || path[1] != "c" || path[2] != "d" {
		t.Errorf("critical path = %v", path)
	}
	if slack := tm.Slack(g, "d", now.Add(60*time.Minute), now); slack != 15*time.Minute {
		t.Errorf("slack = %v", slack)
	}
	if slack := tm.Slack(g, "d", now.Add(40*time.Minute), now); slack != -5*time.Minute {
		t.Errorf("negative slack = %v", slack)
	}
}

func TestTimingCutsCyclesAndUnknownNodes(t *testing.T) {
	now := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	tm := NewTiming()
	g := NewGraph()
	g.AddEdge(Edge{From: "a", To: "b", Kind: EdgeReads}, now)
	g.AddEdge(Edge{From: "b", To: "a", Kind: EdgeReads}, now)
	eta := tm.ETA(g, now) // must terminate
	if len(eta) != 2 {
		t.Errorf("eta = %v", eta)
	}
	if p := tm.CriticalPath(g, "a", now); len(p) < 1 || p[len(p)-1] != "a" {
		t.Errorf("path = %v", p)
	}
}
