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
			"/v1.0/myorg/groups/w1/reports": `{"value":[{"name":"Sales Daily","datasetId":"d1"}]}`,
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
	// The token comes from az; the test puts it in the helper's cache directly.
	s.toks = map[string]armToken{"https://analysis.windows.net/powerbi/api": {tok: "t", exp: time.Now().Add(time.Hour)}}
	out, err := s.Recipe(context.Background(), recipeArg(t, "map.pbi"))
	if err != nil {
		t.Fatal(err)
	}
	cols, rr := rows(t, out)
	if strings.Join(cols, ",") != "from,to,kind,src,conf,run,name,type,meta" {
		t.Fatalf("cols = %v", cols)
	}
	var got []string
	for _, r := range rr {
		got = append(got, fmt.Sprintf("%v|%v|%v|%v|%v", r[0], r[1], r[2], r[6], r[7]))
	}
	want := []string{
		"pbi:ws:Finance||node|Finance|workspace",
		"pbi:model:Finance/Sales||node|Sales|model",
		"sql:rpt/Reporting|pbi:model:Finance/Sales|reads||",
		"pbi:report:Finance/Sales Daily||node|Sales Daily|report",
		"pbi:model:Finance/Sales|pbi:report:Finance/Sales Daily|serves||",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, bad := range []string{"SQLPROD01", "unknown-host"} {
		if strings.Contains(fmt.Sprint(rr), bad) {
			t.Errorf("a server name crossed the link: %s", bad)
		}
	}
}
