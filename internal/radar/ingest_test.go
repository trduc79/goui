package radar

import (
	"testing"
	"time"
)

func TestIngest(t *testing.T) {
	at := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	g := NewGraph()
	adf := []MapRow{
		{"kind": "pipeline", "name": "PL_Main", "node": "adf:f1/pl:PL_Main", "calls": "PL_Child", "datasets": "ds_in,ds_out"},
		{"kind": "dataset", "name": "ds_in", "node": "adf:f1/ds:ds_in"},
		{"kind": "pipeline", "node": ""}, // ignored
	}
	if n := IngestADF(g, adf, at); n != 2 {
		t.Errorf("used = %d", n)
	}
	for _, e := range [][3]string{
		{"adf:f1/pl:PL_Main", EdgeCalls, "adf:f1/pl:PL_Child"},
		{"adf:f1/ds:ds_in", EdgeReads, "adf:f1/pl:PL_Main"},
		{"adf:f1/ds:ds_out", EdgeReads, "adf:f1/pl:PL_Main"},
	} {
		if !g.HasEdge(e[0], e[1], e[2]) {
			t.Errorf("missing edge %v", e)
		}
	}
	nodes, edges := len(g.Nodes()), len(g.Edges())
	// Idempotent: the same harvest again only moves last_seen.
	IngestADF(g, adf, at.Add(time.Hour))
	if len(g.Nodes()) != nodes || len(g.Edges()) != edges {
		t.Errorf("duplicated: %d/%d -> %d/%d", nodes, edges, len(g.Nodes()), len(g.Edges()))
	}

	obs := []MapRow{{"from": "blob:raw/orders/", "to": "sql:dw/dbo.Orders", "kind": "reads", "src": "run", "conf": "high", "run": "#x"}}
	if n := IngestObserved(g, obs, at); n != 1 {
		t.Errorf("observed used = %d", n)
	}
	IngestObserved(g, obs, at.Add(time.Minute))
	if !g.HasEdge("blob:raw/orders/", EdgeReads, "sql:dw/dbo.Orders") {
		t.Error("the observed edge is missing")
	}
	if len(g.Edges()) != edges+1 {
		t.Errorf("the observed edge was not deduplicated: %d", len(g.Edges()))
	}
	if IngestObserved(g, []MapRow{{"from": "", "to": "x"}}, at) != 0 {
		t.Error("an empty from was used")
	}
	// A node-only row (a Power BI workspace, model or report) is ingested too.
	if IngestObserved(g, []MapRow{{"from": "pbi:model:x/Y", "kind": "node", "name": "Y", "type": "model", "src": "pbi", "conf": "high", "meta": `{"refresh_status":"Completed"}`}}, at) != 1 {
		t.Error("a node row was not ingested")
	}

	if n, ok := g.Node("pbi:model:x/Y"); !ok || n.Name != "Y" || n.Kind != "model" || n.Src != "pbi" || n.Meta["refresh_status"] != "Completed" {
		t.Errorf("node = %+v", n)
	}
	// A PBI node's metadata is replaced, so a refresh value that is gone from
	// the newest row cannot survive.
	IngestObserved(g, []MapRow{{"from": "pbi:model:x/Y", "kind": "node", "name": "Y", "type": "model", "src": "pbi", "conf": "high", "meta": `{"schedule":"Monday"}`}}, at)
	if n, _ := g.Node("pbi:model:x/Y"); n.Meta["refresh_status"] != "" || n.Meta["schedule"] != "Monday" {
		t.Errorf("meta = %v", n.Meta)
	}
}

func TestIngestADFSeparatesReadsFromWrites(t *testing.T) {
	g := NewGraph()
	IngestADF(g, []MapRow{{"kind": "pipeline", "name": "PL_Load",
		"node": "adf:f1/pl:PL_Load", "datasets": "input,output",
		"reads": "input", "writes": "output"}}, time.Now())
	if !g.HasEdge("adf:f1/ds:input", EdgeReads, "adf:f1/pl:PL_Load") ||
		!g.HasEdge("adf:f1/pl:PL_Load", EdgeWrites, "adf:f1/ds:output") {
		t.Fatalf("directed pipeline edges = %+v", g.Edges())
	}
	if g.HasEdge("adf:f1/ds:output", EdgeReads, "adf:f1/pl:PL_Load") {
		t.Fatal("an output dataset was incorrectly treated as an input")
	}
}
