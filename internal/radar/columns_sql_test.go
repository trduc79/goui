package radar

import (
	"fmt"
	"testing"
)

func TestSQLColumns(t *testing.T) {
	g := NewColumnGraph()
	n := g.SQLColumns(`
-- load orders
INSERT INTO [dbo].[Orders] ([OrderId], [Amount], [Dup])
SELECT s.[order_id], SUM(s.amount), 'x' FROM [stg].[RawOrders] s;

MERGE INTO dbo.FactPayments AS t
USING stg.Payments AS s
ON t.Id = s.Id
WHEN MATCHED THEN UPDATE SET t.Amount = s.[amount], t.Status = 'ok'
WHEN NOT MATCHED THEN INSERT (Id, Amount) VALUES (s.id, s.amount);`, "usp_Load")
	// 2 from the insert-select (the literal has no source column) + 3 from the
	// merge (one update from a column, one update from a literal skipped, two
	// inserted).
	if n != 5 {
		t.Fatalf("edges = %d", n)
	}
	if up := g.Upstream("dbo.orders:orderid", 0); fmt.Sprint(up) != "[stg.raworders:order_id]" {
		t.Errorf("upstream = %v", up)
	}
	if up := g.Upstream("dbo.orders:amount", 0); fmt.Sprint(up) != "[stg.raworders:amount]" {
		t.Errorf("upstream = %v", up)
	}
	if up := g.Upstream("dbo.factpayments:amount", 0); len(up) != 1 {
		t.Errorf("merge upstream = %v", up)
	}
	if up := g.Upstream("dbo.factpayments:status", 0); len(up) != 0 {
		t.Errorf("a literal became a column: %v", up)
	}
	// The kinds are typed: a plain column is copy, an expression is expr.
	kinds := map[string]string{}
	for _, e := range g.Edges() {
		kinds[e.To] = e.Kind
	}
	if kinds["dbo.orders:orderid"] != ColCopy || kinds["dbo.orders:amount"] != ColExpr {
		t.Errorf("kinds = %v", kinds)
	}
	// Comments are removed: a column named in a comment adds nothing.
	before := len(g.Edges())
	g.SQLColumns("-- INSERT INTO x (a) SELECT b FROM y", "p")
	if len(g.Edges()) != before {
		t.Error("a comment was parsed")
	}
}
