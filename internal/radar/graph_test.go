package radar

import (
	"fmt"
	"reflect"
	"testing"
	"time"
)

func TestGraphUpsertMovesLastSeen(t *testing.T) {
	g := NewGraph()
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	t1 := t0.Add(24 * time.Hour)
	g.UpsertNode(Node{Key: "sql:dw/dbo.Orders", Name: "Orders", Kind: "sql"}, t0)
	g.UpsertNode(Node{Key: "sql:dw/dbo.Orders", Name: "stg.Orders", Layer: "staging"}, t1)
	n, ok := g.Node("sql:dw/dbo.Orders")
	if !ok || n.Name != "stg.Orders" || n.Kind != "sql" || n.Layer != "staging" {
		t.Errorf("node = %+v", n)
	}
	if !n.First.Equal(t0) || !n.Last.Equal(t1) {
		t.Errorf("times: first %v last %v", n.First, n.Last)
	}
	g.AddEdge(Edge{From: "a", To: "b", Kind: EdgeReads, Src: "def"}, t0)
	g.AddEdge(Edge{From: "a", To: "b", Kind: EdgeReads, Conf: "high"}, t1)
	if es := g.Edges(); len(es) != 1 || es[0].Conf != "high" || es[0].Src != "def" || !es[0].Last.Equal(t1) {
		t.Errorf("edges = %+v", es)
	}
}

func TestGraphUpstreamDownstream(t *testing.T) {
	g := NewGraph()
	now := time.Now()
	for _, e := range [][2]string{{"src", "raw"}, {"raw", "stg"}, {"stg", "gold"}, {"raw", "gold2"}} {
		g.AddEdge(Edge{From: e[0], To: e[1], Kind: EdgeReads}, now)
	}
	up := g.Upstream("gold", 0)
	if fmt.Sprint(up) != "[raw src stg]" {
		t.Errorf("upstream = %v", up)
	}
	if up := g.Upstream("gold", 1); fmt.Sprint(up) != "[stg]" {
		t.Errorf("depth 1 = %v", up)
	}
	down := g.Downstream("raw", 0)
	if fmt.Sprint(down) != "[gold gold2 stg]" {
		t.Errorf("downstream = %v", down)
	}
	if !g.RemoveEdge("raw", EdgeReads, "stg") {
		t.Error("remove failed")
	}
	if g.RemoveEdge("raw", EdgeReads, "stg") {
		t.Error("removed twice")
	}
	if up := g.Upstream("gold", 0); fmt.Sprint(up) != "[stg]" {
		t.Errorf("after remove = %v", up)
	}
}

func TestGraphScope(t *testing.T) {
	g := NewGraph()
	now := time.Now()
	for _, e := range [][2]string{{"api", "raw"}, {"raw", "stg"}, {"stg", "fact"}, {"fact", "model"}, {"model", "report"}} {
		g.AddEdge(Edge{From: e[0], To: e[1], Kind: EdgeReads}, now)
	}
	if got := fmt.Sprint(g.Scope([]string{"fact"}, false)); got != "[api fact raw stg]" {
		t.Errorf("scope = %s", got)
	}
	// Downstream also adds what the member feeds.
	if got := fmt.Sprint(g.Scope([]string{"fact"}, true)); got != "[api fact model raw report stg]" {
		t.Errorf("scope downstream = %s", got)
	}
	if got := fmt.Sprint(g.Scope([]string{"stg"}, false)); got != "[api raw stg]" {
		t.Errorf("stg scope = %s", got)
	}
	// A member not in the map is kept.
	if got := fmt.Sprint(g.Scope([]string{"not-yet"}, false)); got != "[not-yet]" {
		t.Errorf("unknown member = %s", got)
	}
}

func TestGraphZeroValueCyclesAndBadEdges(t *testing.T) {
	var g Graph // the zero value must work
	now := time.Now()
	g.AddEdge(Edge{From: "a", To: "b", Kind: EdgeReads}, now)
	g.AddEdge(Edge{From: "b", To: "a", Kind: EdgeReads}, now)
	g.AddEdge(Edge{From: "a", To: "a", Kind: EdgeReads}, now)
	g.AddEdge(Edge{From: "", To: "b", Kind: EdgeReads}, now) // ignored
	g.AddEdge(Edge{From: "a", To: "b"}, now)                 // no kind: ignored
	if n := len(g.Edges()); n != 3 {
		t.Errorf("edges = %d", n)
	}
	// A cycle terminates, a self edge adds nothing, and a negative depth means no limit.
	if got := fmt.Sprint(g.Upstream("a", 0)); got != "[b]" {
		t.Errorf("upstream = %s", got)
	}
	if got := fmt.Sprint(g.Downstream("b", -1)); got != "[a]" {
		t.Errorf("downstream = %s", got)
	}
}

func TestGraphLastSeenNeverMovesBack(t *testing.T) {
	g := NewGraph()
	later := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	earlier := later.Add(-24 * time.Hour)
	g.UpsertNode(Node{Key: "x", Name: "X"}, later)
	g.UpsertNode(Node{Key: "x", Layer: "raw"}, earlier)
	n, _ := g.Node("x")
	if !n.Last.Equal(later) || n.Name != "X" || n.Layer != "raw" {
		t.Errorf("node = %+v", n)
	}
	g.AddEdge(Edge{From: "x", To: "y", Kind: EdgeReads}, later)
	g.AddEdge(Edge{From: "x", To: "y", Kind: EdgeReads, Conf: "high"}, earlier)
	es := g.Edges()
	if len(es) != 1 || !es[0].Last.Equal(later) || es[0].Conf != "high" {
		t.Errorf("edge = %+v", es)
	}
}

func TestGraphRemoveKeepsBothIndexes(t *testing.T) {
	g := NewGraph()
	now := time.Now()
	g.AddEdge(Edge{From: "a", To: "b", Kind: EdgeReads}, now)
	g.AddEdge(Edge{From: "a", To: "c", Kind: EdgeReads}, now)
	if !g.RemoveEdge("a", EdgeReads, "b") {
		t.Fatal("remove failed")
	}
	if got := fmt.Sprint(g.Downstream("a", 0)); got != "[c]" {
		t.Errorf("downstream = %s", got)
	}
	if got := fmt.Sprint(g.Upstream("b", 0)); got != "[]" {
		t.Errorf("upstream of the removed target = %s", got)
	}
	if len(g.out["a"]) != 1 || len(g.in["b"]) != 0 {
		t.Errorf("index: out %v in %v", g.out["a"], g.in["b"])
	}
}

func TestGraphRoundTripThroughStore(t *testing.T) {
	s, _ := openTemp(t)
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	g := NewGraph()
	g.UpsertNode(Node{Key: "sql:dw/dbo.Orders", Name: "Orders", Kind: "sql", Layer: "staging", Src: "def", Conf: "high"}, t0)
	g.UpsertNode(Node{Key: "blob:raw/orders/", Name: "raw/orders"}, t0.Add(time.Hour))
	g.AddEdge(Edge{From: "blob:raw/orders/", To: "sql:dw/dbo.Orders", Kind: EdgeReads, Src: "run", Conf: "high"}, t0.Add(2*time.Hour))
	if err := SaveGraph(s, g, t0.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	back, err := LoadGraph(s)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.Nodes(), g.Nodes()) {
		t.Errorf("nodes:\n got %+v\nwant %+v", back.Nodes(), g.Nodes())
	}
	if !reflect.DeepEqual(back.Edges(), g.Edges()) {
		t.Errorf("edges:\n got %+v\nwant %+v", back.Edges(), g.Edges())
	}
	// Saving again appends the same records: the replay must not duplicate.
	if err := SaveGraph(s, back, t0.Add(4*time.Hour)); err != nil {
		t.Fatal(err)
	}
	again, err := LoadGraph(s)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Nodes()) != len(g.Nodes()) || len(again.Edges()) != len(g.Edges()) {
		t.Errorf("duplicated: %d nodes, %d edges", len(again.Nodes()), len(again.Edges()))
	}
}

func TestScopeAtUsesTheMapOfThatTime(t *testing.T) {
	g := NewGraph()
	jan := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mar := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	apr := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	feb := time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC)
	g.AddEdge(Edge{From: "a", To: "b", Kind: EdgeReads}, jan)
	g.AddEdge(Edge{From: "a", To: "b", Kind: EdgeReads}, feb) // harvested again
	g.AddEdge(Edge{From: "b", To: "c", Kind: EdgeReads}, mar)
	g.AddEdge(Edge{From: "d", To: "c", Kind: EdgeReads}, mar)
	// In February only a->b existed, and nothing fed c yet.
	if got := fmt.Sprint(g.ScopeAt([]string{"c"}, false, feb)); got != "[c]" {
		t.Errorf("in February = %s", got)
	}
	if got := fmt.Sprint(g.ScopeAt([]string{"a"}, true, feb)); got != "[a b]" {
		t.Errorf("downstream in February = %s", got)
	}
	// In April a->b and b->c were confirmed again; d->c was not, so its
	// last_seen is before April and the map as of April does not have it.
	g.AddEdge(Edge{From: "a", To: "b", Kind: EdgeReads}, apr)
	g.AddEdge(Edge{From: "b", To: "c", Kind: EdgeReads}, apr)
	if got := fmt.Sprint(g.ScopeAt([]string{"c"}, false, apr)); got != "[a b c]" {
		t.Errorf("in April = %s", got)
	}
	if up := g.UpstreamAt("c", 0, apr); fmt.Sprint(up) != "[a b]" {
		t.Errorf("stale d->c counted: %v", up)
	}
}

func TestGraphSnapshotPlusTailEqualsFullReplay(t *testing.T) {
	s, _ := openTemp(t)
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	g := NewGraph()
	g.UpsertNode(Node{Key: "a", Name: "A"}, t0)
	g.UpsertNode(Node{Key: "b", Name: "B"}, t0)
	g.AddEdge(Edge{From: "a", To: "b", Kind: EdgeReads}, t0)
	if err := SaveGraph(s, g, t0); err != nil {
		t.Fatal(err)
	}
	// Changes after the snapshot.
	g.UpsertNode(Node{Key: "c", Name: "C"}, t0.Add(time.Hour))
	g.AddEdge(Edge{From: "b", To: "c", Kind: EdgeReads}, t0.Add(time.Hour))
	g.RemoveEdge("a", EdgeReads, "b", t0.Add(time.Hour))
	if err := SaveGraph(s, g, t0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	back, err := LoadGraph(s)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.Nodes(), g.Nodes()) || !reflect.DeepEqual(back.Edges(), g.Edges()) || !reflect.DeepEqual(back.Tombstones(), g.Tombstones()) {
		t.Errorf("snapshot+tail differs:\n nodes %+v\n edges %+v\n removed %+v", back.Nodes(), back.Edges(), back.Tombstones())
	}
	// The second save appended deltas: 3 node records (a, b, c) and 3 edge
	// records (a->b, b->c, the tombstone), not the whole graph twice.
	if n := countRecords(t, s, "map-nodes"); n != 3 {
		t.Errorf("node records = %d, want 3", n)
	}
	if n := countRecords(t, s, "map-edges"); n != 3 {
		t.Errorf("edge records = %d, want 3", n)
	}
	// Nothing changed: a save appends no records.
	if err := SaveGraph(s, back, t0.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n := countRecords(t, s, "map-nodes"); n != 3 {
		t.Errorf("an unchanged save appended: %d", n)
	}
}

func countRecords(t *testing.T, s *Store, kind string) int {
	t.Helper()
	n := 0
	if err := s.Replay(kind, func([]byte) error { n++; return nil }); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestGraphSaveBackdatedCrossesAMonth(t *testing.T) {
	s, _ := openTemp(t)
	dec := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	jan := time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC)
	g := NewGraph()
	g.UpsertNode(Node{Key: "a", Name: "A"}, jan)
	if err := SaveGraph(s, g, jan); err != nil {
		t.Fatal(err)
	}
	g.UpsertNode(Node{Key: "b", Name: "B"}, dec) // backdated across a month boundary
	if err := SaveGraph(s, g, dec); err != nil {
		t.Fatal(err)
	}
	back, err := LoadGraph(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := back.Node("b"); !ok {
		t.Error("the backdated record was lost (the older snapshot or position won)")
	}
}

func TestGraphRemovalSurvivesRestart(t *testing.T) {
	s, _ := openTemp(t)
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	g := NewGraph()
	g.AddEdge(Edge{From: "a", To: "b", Kind: EdgeReads}, t0)
	g.AddEdge(Edge{From: "a", To: "c", Kind: EdgeReads}, t0)
	if !g.RemoveEdge("a", EdgeReads, "b", t0.Add(time.Hour)) {
		t.Fatal("remove failed")
	}
	if err := SaveGraph(s, g, t0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	back, err := LoadGraph(s)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(back.Downstream("a", 0)); got != "[c]" {
		t.Errorf("a removed edge came back: %s", got)
	}
	if tb := back.Tombstones(); len(tb) != 1 || !tb[0].Removed {
		t.Errorf("tombstones = %+v", tb)
	}
}

func TestLoadKeepsEarliestFirstSeen(t *testing.T) {
	s, _ := openTemp(t)
	t1 := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	t0 := t1.Add(-time.Hour)
	for _, n := range []Node{
		{Key: "x", Name: "X", First: t1, Last: t1},
		{Key: "x", Layer: "raw", First: t0, Last: t0}, // an older record replayed later
	} {
		if _, err := s.Append("map-nodes", t1, n); err != nil {
			t.Fatal(err)
		}
	}
	g, err := LoadGraph(s)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := g.Node("x")
	if !n.First.Equal(t0) || !n.Last.Equal(t1) || n.Name != "X" || n.Layer != "raw" {
		t.Errorf("node = %+v", n)
	}
}
