package shellx

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"goui/internal/shellx/radar"
)

func TestMapSQL(t *testing.T) {
	s, _ := newTestService(t, "az,sql", func(c *Config) { c.SQLHosts = testHosts })
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		if strings.Join(azPath(args), " ") == "datafactory pipeline list" {
			return procResult{Stdout: []byte(`[{"name":"PL_Load","activities":[
			 {"type":"StoredProcedure","typeProperties":{"storedProcedureName":"dbo.usp_Load"}},
			 {"type":"Copy"},
			 {"type":"StoredProcedure","typeProperties":{"storedProcedureName":"dbo.usp_Load"}}]}]`)}, nil
		}
		return procResult{Exit: 1, Stderr: "unexpected az call"}, nil
	}
	var got sqlInput
	queries := 0
	s.runSQL = func(ctx context.Context, in sqlInput) (procResult, error) {
		got = in
		queries++
		return procResult{Stdout: []byte(`{"cols":["sch","name","rd","wr","ins"],"rows":[["dbo","Control",1,0,0],["dbo","FactPayments",0,1,0],["dbo","Orders",0,0,1]],"more":false}`)}, nil
	}
	out, err := s.Recipe(context.Background(), recipeArg(t, "map.sql", "host=rpt", "rg=rg-data", "df=adf-prod"))
	if err != nil {
		t.Fatal(err)
	}
	cols, rr := rows(t, out)
	if strings.Join(cols, ",") != "from,to,kind,src,conf,run" {
		t.Fatalf("cols = %v", cols)
	}
	var reads, writes []string
	for _, r := range rr {
		e := r[0].(string) + "->" + r[1].(string)
		if r[2] == "reads" {
			reads = append(reads, e)
		} else {
			writes = append(writes, e)
		}
	}
	if strings.Join(reads, " ") != "sql:rpt/dbo.Control->sql:rpt/proc:dbo.usp_Load" {
		t.Errorf("reads = %v", reads)
	}
	if strings.Join(writes, " ") != "sql:rpt/proc:dbo.usp_Load->sql:rpt/dbo.FactPayments sql:rpt/proc:dbo.usp_Load->sql:rpt/dbo.Orders" {
		t.Errorf("writes = %v", writes)
	}
	// The procedure is queried once even though two activities call it.
	if queries != 1 || strings.Join(got.Params, ",") != "dbo.usp_Load" {
		t.Errorf("queries = %d, params = %v", queries, got.Params)
	}
	if err := s.ctx.Set(map[string]string{"rg": "rg-data", "df": "adf-prod"}); err != nil {
		t.Fatal(err)
	}
	jobs := &RadarJobs{S: s, MapSQLHost: "rpt"}
	events, err := jobs.Run(context.Background(), radar.JobMapSQL)
	if err != nil || len(events) != 3 {
		t.Fatalf("watched SQL map = %+v, %v", events, err)
	}
	var edge struct {
		Kind string            `json:"kind"`
		Row  map[string]string `json:"row"`
	}
	if err := json.Unmarshal([]byte(events[0].Line), &edge); err != nil ||
		events[0].Kind != "map" || edge.Kind != "observed" ||
		edge.Row["from"] != "sql:rpt/dbo.Control" || edge.Row["kind"] != "reads" {
		t.Fatalf("watched SQL read edge = %+v, %v", events[0], err)
	}
}
