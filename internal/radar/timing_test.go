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
	if slack, ok := tm.Slack(g, "d", now.Add(60*time.Minute), now); !ok || slack != 15*time.Minute {
		t.Errorf("slack = %v", slack)
	}
	if slack, ok := tm.Slack(g, "d", now.Add(40*time.Minute), now); !ok || slack != -5*time.Minute {
		t.Errorf("negative slack = %v", slack)
	}
	if _, ok := tm.Slack(g, "not-in-the-map", now.Add(time.Hour), now); ok {
		t.Error("an unknown target has slack")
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

func TestTimingSCCUsesRealUpstream(t *testing.T) {
	now := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	tm := NewTiming()
	tm.Add(runAt("x", now.Add(-24*time.Hour), 600, "Succeeded"))
	g := NewGraph()
	g.AddEdge(Edge{From: "x", To: "a", Kind: EdgeReads}, now)
	g.AddEdge(Edge{From: "a", To: "b", Kind: EdgeReads}, now)
	g.AddEdge(Edge{From: "b", To: "a", Kind: EdgeReads}, now)
	g.AddEdge(Edge{From: "b", To: "c", Kind: EdgeReads}, now)
	eta := tm.ETA(g, now)
	// a and b are one cycle after x; c must still wait for x's 10 minutes.
	if got := eta["c"].Sub(now); got != 10*time.Minute {
		t.Errorf("c = %v, want 10m (x must not be lost in the cycle)", got)
	}
}

func TestTimingDedupesRuns(t *testing.T) {
	now := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	tm := NewTiming()
	for i := 0; i < 3; i++ {
		tm.Add(Run{ID: "r1", Node: "n", Start: now, End: now.Add(time.Minute), Status: "Succeeded"})
	}
	tm.Add(Run{ID: "r2", Node: "n", Start: now, End: now.Add(time.Minute), Status: "Succeeded"})
	if st := tm.Stats("n"); st.N != 2 {
		t.Errorf("after re-ingesting the same id: n = %d", st.N)
	}
	tm.Add(Run{Node: "n", Start: now, End: now.Add(time.Minute), Status: "Succeeded"}) // no id: kept
	if st := tm.Stats("n"); st.N != 3 {
		t.Errorf("an id-less run was dropped: n = %d", st.N)
	}
}

func TestTimingWeekdayUsesTheBusinessZone(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Ho_Chi_Minh")
	if err != nil {
		t.Skipf("no time zone database: %v", err)
	}
	start := time.Date(2026, 12, 21, 23, 30, 0, 0, time.UTC) // Monday 23:30 UTC = Tuesday 06:30 +7
	tm := NewTiming(loc)
	tm.Add(Run{Node: "n", Start: start, End: start.Add(time.Hour), Status: "Succeeded"})
	if st := tm.Weekday("n", time.Tuesday); st.N != 1 {
		t.Errorf("Tuesday in the business zone = %+v", st)
	}
	utc := NewTiming()
	utc.Add(Run{Node: "n", Start: start, End: start.Add(time.Hour), Status: "Succeeded"})
	if st := utc.Weekday("n", time.Monday); st.N != 1 {
		t.Errorf("Monday in UTC = %+v", st)
	}
}
