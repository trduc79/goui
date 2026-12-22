package radar

import "testing"

func TestUCColumns(t *testing.T) {
	g := NewColumnGraph()
	n := g.UCColumns([]UCLineageRow{
		{SourceTable: "main.silver.orders", SourceColumn: "Amount", TargetTable: "main.gold.sales", TargetColumn: "net_amount", EntityType: "VIEW"},
		{SourceTable: "main.silver.orders", SourceColumn: "id", TargetTable: "main.gold.sales", TargetColumn: "id", EntityType: "VIEW"},
		{SourceTable: "", SourceColumn: "x", TargetTable: "t", TargetColumn: "y"}, // ignored
	})
	if n != 2 {
		t.Fatalf("n = %d", n)
	}
	if up := g.Upstream("main.gold.sales:net_amount", 0); len(up) != 1 || up[0] != "main.silver.orders:amount" {
		t.Errorf("upstream = %v", up)
	}
	kinds := map[string]string{}
	for _, e := range g.Edges() {
		kinds[e.To] = e.Kind
	}
	if kinds["main.gold.sales:id"] != ColCopy || kinds["main.gold.sales:net_amount"] != ColExpr {
		t.Errorf("kinds = %v", kinds)
	}
	if _, ok := g.Column("main.silver.orders:amount"); !ok {
		t.Error("the source column is not a node")
	}
}
