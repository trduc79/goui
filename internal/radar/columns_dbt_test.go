package radar

import (
	"strings"
	"testing"
)

func TestDBTColumns(t *testing.T) {
	manifest := []byte(`{"nodes":{
	 "model.p.raw_orders":{"name":"raw_orders","resource_type":"model","schema":"raw","database":"dw",
	   "depends_on":{"nodes":[]}},
	 "model.p.stg_orders":{"name":"stg_orders","resource_type":"model","schema":"stg","database":"dw",
	   "depends_on":{"nodes":["model.p.raw_orders"]}}
	}}`)
	catalog := []byte(`{"nodes":{
	 "model.p.raw_orders":{"metadata":{"schema":"raw","name":"raw_orders","database":"dw"},
	   "columns":{"id":{"name":"id"},"amount":{"name":"amount"}}},
	 "model.p.stg_orders":{"metadata":{"schema":"stg","name":"stg_orders","database":"dw"},
	   "columns":{"id":{"name":"id"},"amount":{"name":"amount"},"extra":{"name":"extra"}}}
	}}`)
	g := NewColumnGraph()
	n, err := g.DBTColumns(manifest, catalog)
	if err != nil {
		t.Fatal(err)
	}
	// id and amount exist on both, extra only on the child.
	if n != 2 {
		t.Fatalf("edges = %d", n)
	}
	if up := g.Upstream("stg.stg_orders:id", 0); len(up) != 1 || up[0] != "raw.raw_orders:id" {
		t.Errorf("upstream = %v", up)
	}
	if _, ok := g.Column("stg.stg_orders:extra"); !ok {
		t.Error("the catalog column is not a node")
	}
	if _, ok := g.Column("stg.stg_orders:extra2"); ok {
		t.Error("an unknown column exists")
	}
	// A bad file is an error, not an empty map.
	if _, err := g.DBTColumns([]byte("{"), catalog); err == nil || !strings.Contains(err.Error(), "manifest") {
		t.Errorf("bad manifest = %v", err)
	}
}
