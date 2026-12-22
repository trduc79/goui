package shellx

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMapPBI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answers := map[string]string{
			"/v1.0/myorg/groups":             `{"value":[{"id":"w1","name":"Finance"}]}`,
			"/v1.0/myorg/groups/w1/datasets": `{"value":[{"id":"d1","name":"Sales"}]}`,
			"/v1.0/myorg/groups/w1/datasets/d1/datasources": `{"value":[
			  {"datasourceType":"Sql","connectionDetails":{"server":"SQLPROD01.CORP.LOCAL","database":"Reporting"}},
			  {"datasourceType":"Sql","connectionDetails":{"server":"unknown-host","database":"x"}}]}`,
			"/v1.0/myorg/groups/w1/datasets/d1/refreshSchedule": `{"enabled":true,"days":["Monday"],"times":["05:00"]}`,
			"/v1.0/myorg/groups/w1/datasets/d1/refreshes":       `{"value":[{"endTime":"2026-12-21T05:12:00Z","status":"Completed"}]}`,
			"/v1.0/myorg/groups/w1/reports":                     `{"value":[{"name":"Sales Daily","datasetId":"d1"}]}`,
			"/v1.0/myorg/groups/w1/dashboards":                  `{"value":[{"id":"db1","displayName":"Exec KPIs"}]}`,
		}
		if a, ok := answers[r.URL.Path]; ok {
			w.Write([]byte(a))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	s, _ := newTestService(t, "az", func(c *Config) { c.SQLHosts = testHosts })
	s.pbiBase = srv.URL
	s.toks = map[string]armToken{"https://analysis.windows.net/powerbi/api": {tok: "t", exp: time.Now().Add(time.Hour)}}
	out, err := s.Recipe(context.Background(), recipeArg(t, "map.pbi"))
	if err != nil {
		t.Fatal(err)
	}
	cols, rr := rows(t, out)
	if strings.Join(cols, ",") != "from,to,kind,src,conf,run,name,type,meta" {
		t.Fatalf("cols = %v", cols)
	}
	var model, dashboard bool
	var flat []string
	for _, r := range rr {
		flat = append(flat, fmt.Sprintf("%v|%v|%v", r[0], r[1], r[2]))
		if r[2] != "node" {
			continue
		}
		switch r[0] {
		case "pbi:model:Finance/Sales":
			model = true
			meta := fmt.Sprint(r[8])
			for _, want := range []string{"Monday", "05:00", "Completed", "2026-12-21T05:12:00Z"} {
				if !strings.Contains(meta, want) {
					t.Errorf("model meta lacks %q: %s", want, meta)
				}
			}
		case "pbi:dashboard:Finance/db1":
			dashboard = true
		}
	}
	joined := strings.Join(flat, "\n")
	for _, want := range []string{
		"sql:rpt/Reporting|pbi:model:Finance/Sales|reads",
		"pbi:model:Finance/Sales|pbi:report:Finance/Sales Daily|serves",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in\n%s", want, joined)
		}
	}
	if !model || !dashboard {
		t.Errorf("model = %v, dashboard = %v", model, dashboard)
	}
	for _, bad := range []string{"SQLPROD01", "unknown-host"} {
		if strings.Contains(fmt.Sprint(rr), bad) {
			t.Errorf("a server name crossed the link: %s", bad)
		}
	}
}
