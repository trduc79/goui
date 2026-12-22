package shellx

import (
	"context"
	"strings"
	"testing"

	"goui/internal/shellx/radar"
)

func TestBlobProber(t *testing.T) {
	s, _ := newTestService(t, "az", func(c *Config) {
		c.BlobAllow = []BlobScope{{Account: "acct", Container: "raw", Prefix: "orders"}}
	})
	called := 0
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		called++
		if strings.Join(azPath(args), " ") != "storage blob list" {
			return procResult{Exit: 1, Stderr: "unexpected"}, nil
		}
		return procResult{Stdout: []byte(`[{"name":"orders/a.csv","size":10,"modified":"2026-12-21T05:00:00Z","lease":"unlocked"}]`)}, nil
	}
	p := BlobProber{S: s}
	pr := radar.Probe{ID: "p1", DS: "blob:acct/raw/orders/", Kind: "blob", Target: "lake", Prefix: "orders", Time: "blob.last_modified"}
	obs, err := p.Probe(context.Background(), pr, radar.Target{Alias: "lake", Kind: "blob", Root: "acct/raw"}, "")
	if err != nil || len(obs) != 1 || obs[0].Key != "orders/a.csv" || obs[0].Size != 10 || called != 1 {
		t.Errorf("obs = %+v, err %v, calls %d", obs, err, called)
	}
	// Outside the allowlist: refused before az.
	if _, err := p.Probe(context.Background(), pr, radar.Target{Alias: "lake", Kind: "blob", Root: "acct/other"}, ""); err == nil || called != 1 {
		t.Errorf("not refused: %v (calls %d)", err, called)
	}
}

func TestSQLProber(t *testing.T) {
	s, _ := newTestService(t, "sql", func(c *Config) { c.SQLHosts = testHosts })
	var got sqlInput
	s.runSQL = func(ctx context.Context, in sqlInput) (procResult, error) {
		got = in
		return procResult{Stdout: []byte(`{"cols":["latest","n"],"rows":[["2026-12-21T05:00:00",51234]],"more":false}`)}, nil
	}
	p := SQLProber{S: s}
	pr := radar.Probe{ID: "p2", DS: "sql:rpt/dbo.Orders", Kind: "sql", Target: "dw", Table: "dbo.Orders", Time: "col.max:LoadTs"}
	obs, err := p.Probe(context.Background(), pr, radar.Target{Alias: "dw", Kind: "sql", Root: "rpt"}, "")
	if err != nil || len(obs) != 1 || obs[0].Size != 51234 || obs[0].T.IsZero() {
		t.Errorf("obs = %+v, err %v", obs, err)
	}
	if !strings.Contains(got.Query, "MAX([LoadTs])") || !strings.Contains(got.Query, "FROM [dbo].[Orders]") || got.Host.Server != "sqlprod01.corp.local" {
		t.Errorf("query = %+v", got)
	}
	// A time rule that is not col.max is refused.
	pr.Time = "fs.arrived"
	if _, err := p.Probe(context.Background(), pr, radar.Target{Alias: "dw", Root: "rpt"}, ""); err == nil {
		t.Error("a bad time rule was accepted")
	}
}
