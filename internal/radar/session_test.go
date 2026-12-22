package radar

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSessionReadsAFolder(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	g := NewGraph()
	g.UpsertNode(Node{Key: "sql:dw/dbo.Orders", Name: "Orders"}, now)
	g.UpsertNode(Node{Key: "blob:raw/orders/", Name: "raw orders"}, now)
	g.AddEdge(Edge{From: "blob:raw/orders/", To: "sql:dw/dbo.Orders", Kind: EdgeReads}, now)
	if err := SaveGraph(s, g, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append("runs", now, Run{Node: "sql:dw/dbo.Orders", Start: now.Add(-time.Hour), End: now.Add(-30 * time.Minute), Status: "Succeeded"}); err != nil {
		t.Fatal(err)
	}
	if err := SaveConfig(filepath.Join(dir, "config", "commitments.json"), CommitFile{Commitments: []Commit{{ID: "c", DS: "sql:dw/dbo.Orders", Every: "1d"}}}); err != nil {
		t.Fatal(err)
	}
	s.Close()

	sess, err := OpenSession(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := sess.Find("orders", 10); len(got) != 2 {
		t.Errorf("find = %v", got)
	}
	if up := sess.Lineage("sql:dw/dbo.Orders", true, 0); len(up) != 1 || up[0] != "blob:raw/orders/" {
		t.Errorf("upstream = %v", up)
	}
	if len(sess.Commitments) != 1 || sess.Timing.Stats("sql:dw/dbo.Orders").N != 1 {
		t.Errorf("commitments %v, timing %+v", sess.Commitments, sess.Timing.Stats("sql:dw/dbo.Orders"))
	}
	rep := sess.ETA("sql:dw/dbo.Orders", now.Add(time.Hour), now)
	if rep.ETA == "" || rep.Slack == nil {
		t.Errorf("eta = %+v", rep)
	}
}
