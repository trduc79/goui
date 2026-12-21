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

// The portal mounted beside the MCP server sees the live queue and can submit
// and cancel jobs through it.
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
