package radar

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"goui/internal/notify"
)

func TestAPI(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	// Seed an incident and a graph before the hub starts.
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SaveIncident(st, now, Incident{ID: "12", Day: "2026-12-21", Category: "copy.sink.dup", State: IncOpen, First: now, Last: now}); err != nil {
		t.Fatal(err)
	}
	g := NewGraph()
	g.UpsertNode(Node{Key: "sql:dw/dbo.Orders", Name: "Orders"}, now)
	if err := SaveGraph(st, g, now); err != nil {
		t.Fatal(err)
	}
	cg := NewColumnGraph()
	cg.CopyMappings("raw", "stg", []ColumnMapping{{Source: "amount", Sink: "Amount"}}, "def", "high")
	if err := SaveColumns(st, cg, now); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveSuggestion(st, now, Suggestion{ID: "s1", Kind: "edge", Edge: &Edge{From: "a", To: "b", Kind: EdgeReads},
		Why: "test", Src: "ai", Conf: "low", State: SugPending, At: now}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	api, err := NewAPI(dir, "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	fake := &notify.Fake{}
	api.SetNotifier(fake)
	srv := httptest.NewServer(api.Handler())
	defer srv.Close()

	req := func(method, path, body string) (int, string) {
		t.Helper()
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		r, _ := http.NewRequest(method, srv.URL+path, rd)
		r.Header.Set("X-Radar-Token", "tok")
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		return res.StatusCode, string(b)
	}

	// The token guards everything.
	if res, err := http.Get(srv.URL + "/api/radar/health"); err != nil {
		t.Fatal(err)
	} else if res.StatusCode != http.StatusForbidden {
		t.Errorf("without the token = %d", res.StatusCode)
		res.Body.Close()
	} else {
		res.Body.Close()
	}
	if code, body := req("GET", "/api/radar/health", ""); code != 200 || !strings.Contains(body, `"ok":true`) {
		t.Errorf("health = %d %s", code, body)
	}
	if _, body := req("GET", "/api/radar/map/find?q=orders", ""); !strings.Contains(body, "sql:dw/dbo.Orders") {
		t.Errorf("find = %s", body)
	}
	// The column graph: the whole set, then one column's trace.
	if _, body := req("GET", "/api/radar/map/columns?ds=stg", ""); !strings.Contains(body, `"id":"stg:Amount"`) {
		t.Errorf("columns = %s", body)
	}
	if _, body := req("GET", "/api/radar/map/columns?id=stg:Amount", ""); !strings.Contains(body, `"upstream":["raw:amount"]`) {
		t.Errorf("trace = %s", body)
	}
	if code, _ := req("GET", "/api/radar/map/columns?id=nope", ""); code != 404 {
		t.Errorf("unknown column = %d", code)
	}
	// The morning brief of the seeded incident's day.
	if _, body := req("GET", "/api/radar/brief?day=2026-12-21", ""); !strings.Contains(body, "# Radar brief") || !strings.Contains(body, "#12") {
		t.Errorf("brief = %s", body)
	}
	if _, body := req("GET", "/api/radar/brief?day=2020-01-01", ""); !strings.Contains(body, "No incidents") {
		t.Errorf("empty brief = %s", body)
	}
	if _, body := req("GET", "/api/radar/incidents?day=2026-12-21", ""); !strings.Contains(body, `"id":"12"`) {
		t.Errorf("incidents = %s", body)
	}
	if code, body := req("POST", "/api/radar/incidents/12/ack", `{"text":"on it","who":"me"}`); code != 200 || !strings.Contains(body, `"state":"acknowledged"`) {
		t.Errorf("ack = %d %s", code, body)
	}
	if _, body := req("POST", "/api/radar/incidents/12/note", `{"text":"found it","who":"me"}`); !strings.Contains(body, `"kind":"note"`) {
		t.Errorf("note = %s", body)
	}
	if code, _ := req("POST", "/api/radar/incidents/99/ack", `{}`); code != 404 {
		t.Errorf("unknown incident = %d", code)
	}

	// Config writes are validated and audited.
	if code, body := req("POST", "/api/radar/config/commitments", `{"value":{"commitments":[{"id":"c","ds":"d","every":"1d","by":"06:30","tier":"critical"}]},"reason":"first","who":"me"}`); code != 200 {
		t.Errorf("config = %d %s", code, body)
	}
	if _, body := req("GET", "/api/radar/config/commitments", ""); !strings.Contains(body, `"id":"c"`) {
		t.Errorf("get config = %s", body)
	}
	changes, _ := os.ReadFile(filepath.Join(dir, "config", "changes.jsonl"))
	if !strings.Contains(string(changes), `"reason":"first"`) || !strings.Contains(string(changes), `"claimed_by":"me"`) || !strings.Contains(string(changes), `"who":`) {
		t.Errorf("audit = %s", changes)
	}
	if code, _ := req("POST", "/api/radar/config/commitments", `{"value":{}}`); code != 400 {
		t.Errorf("without a reason = %d", code)
	}
	// The typed value is validated, not only the JSON.
	if code, _ := req("POST", "/api/radar/config/commitments", `{"value":{"commitments":[{"id":"x","ds":"d"}]},"reason":"bad"}`); code != 400 {
		t.Errorf("an invalid commitment = %d", code)
	}
	if code, _ := req("GET", "/api/radar/config/nope", ""); code != 404 {
		t.Errorf("unknown config = %d", code)
	}

	// Concurrent notes: the hub serializes them and none is lost.
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r, _ := http.NewRequest("POST", srv.URL+"/api/radar/incidents/12/note", strings.NewReader(fmt.Sprintf(`{"text":"n%d"}`, i)))
			r.Header.Set("X-Radar-Token", "tok")
			res, err := http.DefaultClient.Do(r)
			if err != nil {
				errs <- err
				return
			}
			res.Body.Close()
			if res.StatusCode != 200 {
				errs <- fmt.Errorf("note %d: status %d", i, res.StatusCode)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	api.mu.Lock()
	cur, ok := api.inc.Get("12")
	api.mu.Unlock()
	if !ok || len(cur.Notes) != 10 {
		t.Errorf("concurrent notes: %+v", cur.Notes)
	}
	seen := map[string]bool{}
	for _, n := range cur.Notes {
		seen[n.Text] = true
	}
	for i := 0; i < 8; i++ {
		if !seen[fmt.Sprintf("n%d", i)] {
			t.Errorf("note n%d was lost", i)
		}
	}

	// A suggested edge is reviewed: accept puts it in the map and the audit.
	if _, body := req("GET", "/api/radar/suggestions?pending=1", ""); !strings.Contains(body, `"id":"s1"`) {
		t.Errorf("suggestions = %s", body)
	}
	if code, body := req("POST", "/api/radar/suggestions/s1/accept", `{"reason":"looks right","who":"me"}`); code != 200 || !strings.Contains(body, `"state":"accepted"`) {
		t.Errorf("accept = %d %s", code, body)
	}
	if code, _ := req("POST", "/api/radar/suggestions/s1/accept", `{}`); code != 400 {
		t.Errorf("accept twice = %d", code)
	}
	if code, _ := req("POST", "/api/radar/suggestions/nope/reject", `{}`); code != 404 {
		t.Errorf("unknown suggestion = %d", code)
	}
	changes2, _ := os.ReadFile(filepath.Join(dir, "config", "changes.jsonl"))
	if !strings.Contains(string(changes2), `"file":"suggestions.json"`) {
		t.Errorf("the suggestion decision is not audited: %s", changes2)
	}
	// A proposal can be filed through the API too.
	if code, body := req("POST", "/api/radar/suggestions", `{"edge":{"from":"x","to":"y","kind":"reads"},"why":"test"}`); code != 201 || !strings.Contains(body, `"new":true`) {
		t.Errorf("propose = %d %s", code, body)
	}
	if code, body := req("POST", "/api/radar/suggestions", `{"edge":{"from":"x","to":"y","kind":"reads"},"why":"test"}`); code != 200 || !strings.Contains(body, `"new":false`) {
		t.Errorf("propose twice = %d %s", code, body)
	}
	if code, _ := req("POST", "/api/radar/suggestions", `{}`); code != 400 {
		t.Errorf("empty proposal = %d", code)
	}

	// Harvested rows land through the hub.
	if code, body := req("POST", "/api/radar/map/ingest", `{"kind":"adf","rows":[{"kind":"pipeline","name":"PL_Main","node":"adf:f1/pl:PL_Main","calls":"PL_Child","datasets":"ds_in"}]}`); code != 200 || !strings.Contains(body, `"used":1`) {
		t.Errorf("ingest = %d %s", code, body)
	}
	if _, body := req("GET", "/api/radar/map/lineage?node=adf:f1/pl:PL_Main&dir=up", ""); !strings.Contains(body, "adf:f1/ds:ds_in") {
		t.Errorf("ingested lineage = %s", body)
	}
	if code, _ := req("POST", "/api/radar/map/ingest", `{"kind":"nope","rows":[{}]}`); code != 400 {
		t.Errorf("bad kind = %d", code)
	}
	if code, _ := req("POST", "/api/radar/map/ingest", `{"kind":"adf","rows":[]}`); code != 400 {
		t.Errorf("empty rows = %d", code)
	}

	// Time travel: the accepted edge did not exist at the fixture time, and
	// does exist at a later one.
	if _, body := req("GET", "/api/radar/map/lineage?node=b&dir=up", ""); !strings.Contains(body, `"a"`) {
		t.Errorf("lineage now = %s", body)
	}
	if _, body := req("GET", "/api/radar/map/lineage?node=b&dir=up&at=2026-12-21T08:00:00Z", ""); strings.TrimSpace(body) != "[]" && strings.TrimSpace(body) != "null" {
		t.Errorf("lineage before the edge = %s", body)
	}

	// The triage loop through the hub: one packet, one incident, one alert,
	// and no second alert for the same cause.
	tri := `{"run":"#a1","at":"2026-12-21T05:00:00Z","cat":"lease","sig":"triage1","dataset":"d"}`
	if code, body := req("POST", "/api/radar/triage", tri); code != 200 || !strings.Contains(body, `"id":"triage1-2026-12-21"`) || !strings.Contains(body, `"alerts":[{`) {
		t.Errorf("triage = %d %s", code, body)
	}
	// The tier word (AT-RISK vs MISSED) depends on the wall clock against the
	// 06:30 due time; the tier logic is covered by the CheckWith tests. What
	// matters here is that the packet produced one toast with its cause.
	if len(fake.Got) != 1 || !strings.Contains(fake.Got[0].Text, "cause: lease failure") {
		t.Errorf("the toast = %+v", fake.Got)
	}
	if _, body := req("POST", "/api/radar/triage", tri); strings.Contains(body, `"alerts":[{`) {
		t.Errorf("the alert repeated: %s", body)
	}
	if len(fake.Got) != 1 {
		t.Errorf("the toast repeated: %+v", fake.Got)
	}
	if code, _ := req("POST", "/api/radar/triage", `{}`); code != 400 {
		t.Errorf("empty packet = %d", code)
	}

	// The alert log the triage loop wrote.
	if _, body := req("GET", "/api/radar/alerts", ""); !strings.Contains(body, `"commitment":"c"`) || !strings.Contains(body, `"kind":"`) {
		t.Errorf("alerts = %s", body)
	}

	// The incident changes are in the log, not only in memory.
	api.Close()
	st2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	in, err := LoadIncidents(st2)
	st2.Close()
	if err != nil {
		t.Fatal(err)
	}
	got, ok := in.Get("12")
	if !ok || got.State != IncAcked || len(got.Notes) != 10 {
		t.Errorf("reloaded = %+v", got)
	}
	st3, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	g3, err := LoadGraph(st3)
	st3.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := g3.edges[edgeID("a", EdgeReads, "b")]; !ok {
		t.Error("the accepted edge is not in the map")
	}
}
