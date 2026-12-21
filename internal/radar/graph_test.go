package radar

import (
	"fmt"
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
