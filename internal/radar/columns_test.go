package radar

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestColumnCopyMappings(t *testing.T) {
	g := NewColumnGraph()
	n := g.CopyMappings("blob:raw/orders/", "sql:dw/dbo.Orders", []ColumnMapping{
		{Source: "total_amount", Sink: "Amount"},
		{Source: "order_id", Sink: "OrderId"},
		{Source: "", Sink: "ignored"},
	}, "def", "high")
	if n != 2 {
		t.Errorf("n = %d", n)
	}
	if up := g.Upstream("sql:dw/dbo.Orders:Amount", 0); fmt.Sprint(up) != "[blob:raw/orders/:total_amount]" {
		t.Errorf("upstream = %v", up)
	}
	if down := g.Downstream("blob:raw/orders/:total_amount", 0); fmt.Sprint(down) != "[sql:dw/dbo.Orders:Amount]" {
		t.Errorf("downstream = %v", down)
	}
	if es := g.Edges(); len(es) != 2 || es[0].Kind != ColCopy || es[0].Src != "def" {
		t.Errorf("edges = %+v", es)
	}
	if cs := g.Columns("sql:dw/dbo.Orders"); len(cs) != 2 {
		t.Errorf("columns = %v", cs)
	}
}

func TestDAXRefs(t *testing.T) {
	got := DAXRefs(`[Revenue] = SUM(Sales[NetAmountUSD]) + 'Date'[Year] - [Prior Revenue]`)
	want := "[Revenue], Sales[NetAmountUSD], Date[Year], [Prior Revenue]"
	if strings.Join(got, ", ") != want {
		t.Errorf("refs = %v, want %s", got, want)
	}
	if got := DAXRefs("now()"); len(got) != 0 {
		t.Errorf("no refs expected: %v", got)
	}
}

func TestColumnGraphPersists(t *testing.T) {
	s, _ := openTemp(t)
	cg := NewColumnGraph()
	cg.CopyMappings("raw", "stg", []ColumnMapping{{Source: "a", Sink: "A"}}, "def", "high")
	cg.AddMeasure("m", "Rev", "SUM(T[X])")
	if err := SaveColumns(s, cg, time.Now()); err != nil {
		t.Fatal(err)
	}
	back, err := LoadColumns(s)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Columns("")) != len(cg.Columns("")) || len(back.Edges()) != len(cg.Edges()) {
		t.Errorf("round trip: %d/%d columns, %d/%d edges", len(back.Columns("")), len(cg.Columns("")), len(back.Edges()), len(cg.Edges()))
	}
	if up := back.Upstream("stg:A", 0); fmt.Sprint(up) != "[raw:a]" {
		t.Errorf("upstream = %v", up)
	}
}

func TestColumnMeasure(t *testing.T) {
	g := NewColumnGraph()
	if n := g.AddMeasure("pbi:model:Finance/Sales", "Revenue", `SUM(Sales[NetAmountUSD]) * [Rate]`); n != 2 {
		t.Errorf("n = %d", n)
	}
	mid := "pbi:model:Finance/Sales/[Revenue]"
	if up := g.Upstream(mid, 0); fmt.Sprint(up) != "[pbi:model:Finance/Sales/Sales:NetAmountUSD pbi:model:Finance/Sales/[Rate]]" {
		t.Errorf("upstream = %v", up)
	}
	for _, e := range g.Edges() {
		if e.Kind != ColMeasure || e.Expr == "" || e.To != mid {
			t.Errorf("edge = %+v", e)
		}
	}
	// AddEdge is idempotent.
	before := len(g.Edges())
	g.AddMeasure("pbi:model:Finance/Sales", "Revenue", `SUM(Sales[NetAmountUSD]) * [Rate]`)
	if len(g.Edges()) != before {
		t.Errorf("duplicated: %d -> %d", before, len(g.Edges()))
	}
}
