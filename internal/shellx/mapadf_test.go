package shellx

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestMapADFHashSync(t *testing.T) {
	answers := map[string]string{
		"datafactory pipeline list": `[{"name":"PL_Main","activities":[
			{"type":"ExecutePipeline","typeProperties":{"pipeline":{"referenceName":"PL_Child"}}},
			{"type":"Copy","inputs":[{"referenceName":"ds_in"}],"outputs":[{"referenceName":"ds_out"},{"referenceName":"ds_out"}]}]}]`,
		"datafactory dataset list":        `[{"name":"ds_in"},{"name":"ds_out"}]`,
		"datafactory linked-service list": `[{"name":"ls_sql"}]`,
		"datafactory trigger list":        `[{"name":"tr_daily"}]`,
	}
	s, _ := recipeSvc(t, answers)
	out, err := s.Recipe(context.Background(), recipeArg(t, "map.adf"))
	if err != nil {
		t.Fatal(err)
	}
	cols, rr := rows(t, out)
	if strings.Join(cols, ",") != "kind,name,node,hash,calls,datasets" {
		t.Fatalf("cols = %v", cols)
	}
	if len(rr) != 5 {
		t.Fatalf("rows = %v", rr)
	}
	byName := map[string][]any{}
	for _, r := range rr {
		byName[fmt.Sprint(r[1])] = r
	}
	p := byName["PL_Main"]
	if p == nil || p[2] != "adf:adf-prod/pl:PL_Main" || p[4] != "PL_Child" || p[5] != "ds_in,ds_out" {
		t.Errorf("pipeline = %v", p)
	}
	if h := fmt.Sprint(byName["ds_in"][3]); len(h) != 8 {
		t.Errorf("hash = %q", h)
	}
	if byName["tr_daily"][2] != "adf:adf-prod/tr:tr_daily" {
		t.Errorf("trigger = %v", byName["tr_daily"])
	}
	// The same input gives the same hashes: that is what the sync relies on.
	out2, err := s.Recipe(context.Background(), recipeArg(t, "map.adf"))
	if err != nil {
		t.Fatal(err)
	}
	_, rr2 := rows(t, out2)
	if fmt.Sprint(rr2) != fmt.Sprint(rr) {
		t.Errorf("not deterministic:\n%v\n%v", rr, rr2)
	}
}
