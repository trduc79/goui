package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"goui/internal/jobs"
	"goui/internal/jobstore"
	"goui/internal/portal"
)

// Input sent through the mounted portal reaches a running, input-safe tool and
// lands in the audit log.
func TestQueuePortalInput(t *testing.T) {
	t.Setenv("GOUI_AUDIT_FILE", filepath.Join(t.TempDir(), "audit.jsonl"))
	reg := map[string]tool{
		"feed": {Name: "feed", runInput: func(a args, in <-chan jobs.Input) (any, error) {
			var lines []string
			for i := range in {
				lines = append(lines, i.Data)
				if len(lines) == 2 {
					break
				}
			}
			return strings.Join(lines, ","), nil
		}},
	}
	q := testQueue(t, 1, reg)
	mux := portal.New(q.portalSources(ServeOptions{}))
	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		return rr
	}
	rr := post("/api/jobs", `{"tool":"feed"}`)
	if rr.Code != 200 {
		t.Fatalf("submit = %d %s", rr.Code, rr.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	id := uint64(out["job_id"].(float64))
	for _, line := range []string{"one", "two"} {
		if rr := post(fmt.Sprintf("/api/jobs/%d/input", id), fmt.Sprintf(`{"input":%q}`, line)); rr.Code != 200 {
			t.Fatalf("input %s = %d %s", line, rr.Code, rr.Body.String())
		}
	}
	res, err := q.byID[id].Wait(context.Background())
	if err != nil || res != "one,two" {
		t.Fatalf("wait = %v, %v", res, err)
	}
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest("GET", "/api/audit", nil))
	var entries []struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &entries); err != nil {
		t.Fatal(err)
	}
	var actions []string
	for _, e := range entries {
		actions = append(actions, e.Action)
	}
	want := "job.submit,job.input,job.input"
	if strings.Join(actions, ",") != want {
		t.Fatalf("audit = %v, want %s", actions, want)
	}
}

func TestQueuePortalSources(t *testing.T) {
	t.Setenv("GOUI_AUDIT_FILE", filepath.Join(t.TempDir(), "audit.jsonl"))
	release := make(chan struct{})
	reg := map[string]tool{
		"block": {Name: "block", run: func(args) (any, error) { <-release; return "ok", nil }},
	}
	q := testQueue(t, 2, reg)
	mux := portal.New(q.portalSources(ServeOptions{}))

	get := func(path string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest("GET", path, nil))
		return rr
	}
	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		return rr
	}

	if rr := get("/api/jobs"); strings.TrimSpace(rr.Body.String()) != "[]" {
		t.Fatalf("empty jobs = %q", rr.Body.String())
	}
	rr := post("/api/jobs", `{"tool":"block","name":"hold"}`)
	if rr.Code != 200 {
		t.Fatalf("submit = %d %s", rr.Code, rr.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	id := uint64(out["job_id"].(float64))

	var rs []jobstore.Record
	if err := json.Unmarshal(get("/api/jobs").Body.Bytes(), &rs); err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 || rs[0].ID != id || rs[0].State != jobs.Running || rs[0].Name != "hold" {
		t.Fatalf("jobs = %+v", rs)
	}
	if rr := post(fmt.Sprintf("/api/jobs/%d/cancel", id), `{}`); rr.Code != 200 {
		t.Fatalf("cancel = %d %s", rr.Code, rr.Body.String())
	}
	close(release)
	_, _ = q.byID[id].Wait(context.Background())
}
