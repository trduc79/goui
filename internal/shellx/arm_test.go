package shellx

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const testSub = "aaaaaaaa-1111-2222-3333-444444444444"

type armRec struct {
	Method, Path, Query, Auth string
	Body                      map[string]any
}

// armSvc is a service whose az answers token and subscription questions, and whose
// REST calls go to a local server running handler.
func armSvc(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, rec armRec)) (*Service, *[]armRec, *[][]string) {
	t.Helper()
	var mu sync.Mutex
	var recs []armRec
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := armRec{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization")}
		if b, _ := io.ReadAll(r.Body); len(b) > 0 {
			_ = json.Unmarshal(b, &rec.Body)
		}
		mu.Lock()
		recs = append(recs, rec)
		mu.Unlock()
		handler(w, r, rec)
	}))
	t.Cleanup(ts.Close)
	s, _ := newTestService(t, "az", func(c *Config) { c.NoRest = false })
	s.armBase = ts.URL
	s.now = func() time.Time { return time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC) }
	var azCalls [][]string
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		azCalls = append(azCalls, args)
		switch strings.Join(azPath(args), " ") {
		case "account get-access-token":
			return procResult{Stdout: []byte(fmt.Sprintf(`{"accessToken":"T0K","expires_on":%d}`, s.now().Add(time.Hour).Unix()))}, nil
		case "account show":
			return procResult{Stdout: []byte(`{"id":"` + testSub + `"}`)}, nil
		}
		return procResult{Stdout: []byte(`[{"name":"from-az"}]`)}, nil
	}
	if _, err := s.Ctx(context.Background(), `{"op":"set","kv":{"rg":"rg-data","df":"adf prod"}}`); err != nil {
		t.Fatal(err)
	}
	return s, &recs, &azCalls
}

func TestRESTRunsPagesFiltersAndStaysInMemory(t *testing.T) {
	s, recs, azCalls := armSvc(t, func(w http.ResponseWriter, r *http.Request, rec armRec) {
		if rec.Body["continuationToken"] == nil {
			io.WriteString(w, runsPage1)
		} else {
			io.WriteString(w, runsPage2)
		}
	})
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.runs", "since=6h", "status=Failed", "pipeline=load sales"))
	if err != nil {
		t.Fatal(err)
	}
	if _, rr := rows(t, out); len(rr) != 4 {
		t.Fatalf("rows = %d: %s", len(rr), out)
	}
	if len(*recs) != 2 {
		t.Fatalf("%d REST calls", len(*recs))
	}
	r0 := (*recs)[0]
	if r0.Method != "POST" || r0.Path != "/subscriptions/"+testSub+"/resourceGroups/rg-data/providers/Microsoft.DataFactory/factories/adf%20prod/queryPipelineRuns" ||
		r0.Query != "api-version=2018-06-01" || r0.Auth != "Bearer T0K" {
		t.Errorf("call = %+v", r0)
	}
	if r0.Body["lastUpdatedAfter"] != "2026-03-10T06:00:00Z" || r0.Body["lastUpdatedBefore"] != "2026-03-10T12:00:00Z" {
		t.Errorf("window = %v", r0.Body)
	}
	if b, _ := json.Marshal(r0.Body["filters"]); string(b) != `[{"operand":"Status","operator":"Equals","values":["Failed"]},{"operand":"PipelineName","operator":"Equals","values":["load sales"]}]` {
		t.Errorf("filters = %s", b)
	}
	if (*recs)[1].Body["continuationToken"] != "tok1" {
		t.Errorf("second page body = %v", (*recs)[1].Body)
	}
	// az was asked only for the token and the subscription, never for the data, and
	// the token appears nowhere in the reply.
	for _, c := range *azCalls {
		if p := strings.Join(azPath(c), " "); p != "account get-access-token" && p != "account show" {
			t.Errorf("az ran %v", c)
		}
	}
	if strings.Contains(string(out), "T0K") {
		t.Error("the token is in the reply")
	}
	// The token and subscription are cached across calls.
	if _, err := s.Recipe(context.Background(), recipeArg(t, "adf.health")); err != nil {
		t.Fatal(err)
	}
	tokens := 0
	for _, c := range *azCalls {
		if strings.Join(azPath(c), " ") == "account get-access-token" {
			tokens++
		}
	}
	if tokens != 1 {
		t.Errorf("%d token requests, want 1", tokens)
	}
}

func TestRESTListsFollowNextLinkOnlyOnTheSameHost(t *testing.T) {
	var base string
	s, recs, _ := armSvc(t, func(w http.ResponseWriter, r *http.Request, rec armRec) {
		switch {
		case strings.HasSuffix(rec.Path, "/pipelines"):
			fmt.Fprintf(w, `{"value":[{"name":"b","properties":{"activities":[{}],"parameters":{"p":1}}}],"nextLink":"%s/page2?api-version=2018-06-01"}`, base)
		case rec.Path == "/page2":
			io.WriteString(w, `{"value":[{"name":"a","properties":{"folder":{"name":"f"}}}],"nextLink":"https://evil.example/steal"}`)
		default:
			t.Errorf("unexpected %s", rec.Path)
		}
	})
	base = s.armBase
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.pipelines"))
	if err != nil {
		t.Fatal(err)
	}
	_, rr := rows(t, out)
	if len(rr) != 2 || rr[0][0] != "a" || rr[0][1] != "f" || fmt.Sprint(rr[1][2:]) != "[1 p]" {
		t.Errorf("rows = %v", rr)
	}
	if len(*recs) != 2 {
		t.Errorf("%d calls (the foreign nextLink must not be followed)", len(*recs))
	}
}

func TestRESTFallsBackToAz(t *testing.T) {
	// A refusal from the service.
	s, recs, azCalls := armSvc(t, func(w http.ResponseWriter, r *http.Request, rec armRec) { w.WriteHeader(403) })
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.pipelines"))
	if err != nil {
		t.Fatal(err)
	}
	if _, rr := rows(t, out); len(rr) != 1 || rr[0][0] != "from-az" || len(*recs) == 0 {
		t.Errorf("rows = %v, REST calls = %d", rr, len(*recs))
	}
	if got := strings.Join((*azCalls)[len(*azCalls)-1][:3], " "); got != "datafactory pipeline list" {
		t.Errorf("last az call = %v", (*azCalls)[len(*azCalls)-1])
	}
	// No token from az: the az command answers, and REST is never tried.
	s, recs, _ = armSvc(t, func(w http.ResponseWriter, r *http.Request, rec armRec) { io.WriteString(w, `{"value":[]}`) })
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		if strings.Join(azPath(args), " ") == "account get-access-token" {
			return procResult{Exit: 1, Stderr: "please run az login"}, nil
		}
		return procResult{Stdout: []byte(`[{"name":"from-az"}]`)}, nil
	}
	out, err = s.Recipe(context.Background(), recipeArg(t, "adf.pipelines"))
	if err != nil || len(*recs) != 0 || !strings.Contains(string(out), "from-az") {
		t.Errorf("no token: %v, %d REST calls, %s", err, len(*recs), out)
	}
	// The fast path switched off.
	s, recs, azCalls = armSvc(t, func(w http.ResponseWriter, r *http.Request, rec armRec) { io.WriteString(w, `{"value":[]}`) })
	s.cfg.NoRest = true
	if _, err := s.Recipe(context.Background(), recipeArg(t, "adf.pipelines")); err != nil || len(*recs) != 0 || len(*azCalls) != 1 {
		t.Errorf("NoRest: %v %d %d", err, len(*recs), len(*azCalls))
	}
}

func TestRESTEndpointsAndEscaping(t *testing.T) {
	var paths []string
	s, _, _ := armSvc(t, func(w http.ResponseWriter, r *http.Request, rec armRec) {
		paths = append(paths, rec.Method+" "+strings.TrimPrefix(rec.Path, "/subscriptions/"+testSub))
		if rec.Method == "GET" && strings.Contains(rec.Path, "/pipelineruns/") {
			io.WriteString(w, `{"pipelineName":"p","status":"Failed","runStart":"2026-03-09T10:00:00Z","runEnd":"2026-03-09T10:20:00Z","runId":"11111111-2222-3333-4444-555555555555"}`)
			return
		}
		if rec.Method == "GET" && strings.HasSuffix(rec.Path, "/pipelines/a%20b") {
			io.WriteString(w, `{"name":"a b","properties":{"activities":[{"name":"x","type":"Copy"}]}}`)
			return
		}
		io.WriteString(w, `{"value":[]}`)
	})
	run := func(name string, args ...string) {
		t.Helper()
		if _, err := s.Recipe(context.Background(), recipeArg(t, name, args...)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	id := "11111111-2222-3333-4444-555555555555"
	run("adf.factories")
	run("adf.factories", "rg=other rg")
	run("adf.triggers")
	run("adf.linked")
	run("adf.datasets")
	run("adf.ir")
	run("adf.trigger-runs")
	run("adf.run", id)
	run("adf.acts", id)
	run("adf.pipeline", "a b")
	base := "/resourceGroups/rg-data/providers/Microsoft.DataFactory/factories/adf%20prod"
	want := []string{
		"GET /providers/Microsoft.DataFactory/factories",
		"GET /resourceGroups/other%20rg/providers/Microsoft.DataFactory/factories",
		"GET " + base + "/triggers", "GET " + base + "/linkedservices", "GET " + base + "/datasets", "GET " + base + "/integrationRuntimes",
		"POST " + base + "/queryTriggerRuns",
		"GET " + base + "/pipelineruns/" + id,
		"GET " + base + "/pipelineruns/" + id, "POST " + base + "/pipelineruns/" + id + "/queryActivityruns",
		"GET " + base + "/pipelines/a%20b",
	}
	if strings.Join(paths, "\n") != strings.Join(want, "\n") {
		t.Errorf("paths:\n%s\nwant:\n%s", strings.Join(paths, "\n"), strings.Join(want, "\n"))
	}
}

func TestRESTSubscriptionFromContext(t *testing.T) {
	var got []string
	s, _, azCalls := armSvc(t, func(w http.ResponseWriter, r *http.Request, rec armRec) {
		got = append(got, rec.Path)
		io.WriteString(w, `{"value":[]}`)
	})
	// A name is resolved by az once; an id is used as it is.
	s.ctx.Set(map[string]string{"sub": "My Subscription"})
	for i := 0; i < 2; i++ {
		if _, err := s.Recipe(context.Background(), recipeArg(t, "adf.triggers")); err != nil {
			t.Fatal(err)
		}
	}
	shows := 0
	for _, c := range *azCalls {
		if strings.Join(azPath(c), " ") == "account show" {
			shows++
			if !strings.Contains(strings.Join(c, " "), "--subscription My Subscription") {
				t.Errorf("account show = %v", c)
			}
		}
	}
	if shows != 1 {
		t.Errorf("%d account show calls, want 1", shows)
	}
	s.ctx.Set(map[string]string{"sub": "bbbbbbbb-1111-2222-3333-444444444444"})
	if _, err := s.Recipe(context.Background(), recipeArg(t, "adf.triggers")); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got[len(got)-1], "/subscriptions/bbbbbbbb-1111-2222-3333-444444444444/") {
		t.Errorf("last path = %s", got[len(got)-1])
	}
}

func TestRecipeChangedMode(t *testing.T) {
	s, _, _ := armSvc(t, func(w http.ResponseWriter, r *http.Request, rec armRec) {
		io.WriteString(w, runsPage2)
	})
	call := func(changed bool) map[string]any {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"name": "adf.runs", "args": []string{"since=6h"}, "changed": changed})
		out, err := s.Recipe(context.Background(), string(b))
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(out, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	first := call(true)
	rows1 := len(first["rows"].([]any))
	if rows1 == 0 || first["same"] != nil {
		t.Fatalf("first call: %v", first)
	}
	second := call(true)
	if r, _ := second["rows"].([]any); len(r) != 0 || int(second["same"].(float64)) != rows1 {
		t.Fatalf("second call: %v", second)
	}
	// Without the flag everything comes back.
	if r := call(false)["rows"].([]any); len(r) != rows1 {
		t.Errorf("no flag: %d rows", len(r))
	}
}
