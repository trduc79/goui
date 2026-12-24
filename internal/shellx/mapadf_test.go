package shellx

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestMapObservedDedupes(t *testing.T) {
	s, _ := recipeSvc(t, map[string]string{
		"datafactory pipeline-run query-by-factory": `{"continuationToken":null,"value":[
		 {"pipelineName":"PL_Load","status":"Succeeded","runStart":"2026-03-10T05:00:00Z","runEnd":"2026-03-10T05:30:00Z","runId":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}]}`,
		"datafactory activity-run query-by-pipeline-run": `[
		 {"pipelineName":"PL_Load","activityName":"Copy_Orders","activityType":"Copy","status":"Succeeded",
		  "activityRunStart":"2026-03-10T05:01:00Z","activityRunEnd":"2026-03-10T05:02:00Z",
		  "input":{"source":{"type":"RestSource","url":"https://api.example/v2/orders?sig=SECRET","linkedServiceName":{"referenceName":"ls_api"}},
		           "sink":{"type":"SqlSink","tableName":"dbo.Orders","linkedServiceName":{"referenceName":"ls_sql"}}}},
		 {"pipelineName":"PL_Load","activityName":"Copy_Orders_2","activityType":"Copy","status":"Succeeded",
		  "activityRunStart":"2026-03-10T05:03:00Z","activityRunEnd":"2026-03-10T05:04:00Z",
		  "input":{"source":{"type":"RestSource","url":"https://api.example/v2/orders","linkedServiceName":{"referenceName":"ls_api"}},
		           "sink":{"type":"SqlSink","tableName":"dbo.Orders","linkedServiceName":{"referenceName":"ls_sql"}}}},
		 {"pipelineName":"PL_Load","activityName":"Copy_Customers","activityType":"Copy","status":"Succeeded",
		  "activityRunStart":"2026-03-10T05:05:00Z","activityRunEnd":"2026-03-10T05:06:00Z",
		  "input":{"source":{"type":"RestSource","url":"https://api.example/v2/orders","linkedServiceName":{"referenceName":"ls_api"}},
		           "sink":{"type":"SqlSink","tableName":"dbo.Customers","linkedServiceName":{"referenceName":"ls_sql"}}}}
		]`,
	})
	out, err := s.Recipe(context.Background(), recipeArg(t, "map.observed"))
	if err != nil {
		t.Fatal(err)
	}
	cols, rr := rows(t, out)
	if strings.Join(cols, ",") != "from,to,kind,src,conf,run" {
		t.Fatalf("cols = %v", cols)
	}
	// The two identical copies are one edge; the customers sink is another.
	if len(rr) != 2 {
		t.Fatalf("rows = %v", rr)
	}
	if rr[0][0] != "api:api.example/v2/orders" || rr[0][1] != "sql:ls_sql/dbo.Orders" || rr[0][2] != "reads" || rr[0][3] != "run" {
		t.Errorf("edge = %v", rr[0])
	}
	if rr[1][1] != "sql:ls_sql/dbo.Customers" {
		t.Errorf("edge = %v", rr[1])
	}
	for _, r := range rr {
		if strings.Contains(fmt.Sprint(r), "SECRET") {
			t.Errorf("a query string leaked: %v", r)
		}
	}
}

func TestMapADFHashSync(t *testing.T) {
	answers := map[string]string{
		"datafactory pipeline list": `[{"name":"PL_Main","activities":[
			{"type":"ExecutePipeline","typeProperties":{"pipeline":{"referenceName":"PL_Child"}}},
			{"type":"Copy","inputs":[{"referenceName":"ds_in"}],"outputs":[{"referenceName":"ds_out"},{"referenceName":"ds_out"}]},
			{"type":"ForEach","typeProperties":{"activities":[
			 {"type":"Copy","inputs":[{"referenceName":"ds_nested"}],"outputs":[{"referenceName":"ds_nested_out"}]},
			 {"type":"ExecutePipeline","typeProperties":{"pipeline":{"referenceName":"PL_Nested"}}}]}}]}]`,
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
	if strings.Join(cols, ",") != "kind,name,node,hash,calls,datasets,reads,writes" {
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
	if p == nil || p[2] != "adf:adf-prod/pl:PL_Main" ||
		p[4] != "PL_Child,PL_Nested" || p[5] != "ds_in,ds_nested,ds_out,ds_nested_out" ||
		p[6] != "ds_in,ds_nested" || p[7] != "ds_out,ds_nested_out" {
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
