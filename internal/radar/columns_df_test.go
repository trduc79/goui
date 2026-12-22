package radar

import (
	"testing"
)

func TestDataFlowColumns(t *testing.T) {
	g := NewColumnGraph()
	n := g.DataFlowColumns(`
source(output(OrderID as integer, Amount as decimal, Currency as string)) ~> srcOrders
derivedColumn1 derive(AmountUSD = Amount * rate, Status = iif(Amount > 0, 'ok', 'bad')) ~> derive
aggregate1 aggregate(groupBy(Currency), Total = sum(AmountUSD)) ~> agg
join1 join(Currency == Currency, joinType: 'inner') ~> joined
`, "df1")
	// derive: AmountUSD <- Amount, rate (2), Status <- Amount (1);
	// aggregate: Currency copied (1), Total <- AmountUSD aggregated (1);
	// join: two filter edges.
	if n != 7 {
		t.Fatalf("edges = %d", n)
	}
	if up := g.Upstream("df:df1/derive:amountusd", 0); len(up) != 2 {
		t.Errorf("derive upstream = %v", up)
	}
	// The aggregate's column traces back through the derive to the source.
	if up := g.Upstream("df:df1/agg:total", 0); len(up) != 3 {
		t.Errorf("aggregate upstream = %v", up)
	}
	kinds := map[string]string{}
	for _, e := range g.Edges() {
		kinds[e.To] = e.Kind
	}
	if kinds["df:df1/agg:total"] != ColAgg {
		t.Errorf("kinds = %v", kinds)
	}
	if kinds["df:df1/joined:currency"] != ColFilter {
		t.Errorf("join kinds = %v", kinds)
	}
}
