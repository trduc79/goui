package portal

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"goui/internal/audit"
	"goui/internal/jobs"
	"goui/internal/jobstore"
)

func do(h http.Handler, method, target string, body io.Reader) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(method, target, body))
	return rr
}

func decode(t *testing.T, rr *httptest.ResponseRecorder, out any) {
	t.Helper()
	if err := json.Unmarshal(rr.Body.Bytes(), out); err != nil {
		t.Fatalf("decode %q: %v", rr.Body.String(), err)
	}
}

func TestRoutesListOnlyProvidedSources(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, Sources{Status: func() Status { return Status{UptimeSec: 12.5} }})

	rr := do(mux, "GET", "/api", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d", rr.Code)
	}
	var got struct {
		Endpoints []string `json:"endpoints"`
	}
	decode(t, rr, &got)
	if len(got.Endpoints) != 1 || got.Endpoints[0] != "/api/status" {
		t.Fatalf("endpoints = %v", got.Endpoints)
	}
	if rr := do(mux, "GET", "/api/jobs", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("unmounted route code = %d, want 404", rr.Code)
	}
	if rr := do(mux, "GET", "/api/nope", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("api subpath code = %d, want 404", rr.Code)
	}
}

func TestStatusAndMethodCheck(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, Sources{Status: func() Status {
		return Status{Version: "1.2.3", Platform: "windows/amd64", Hub: "running", UptimeSec: 61}
	}})
	rr := do(mux, "GET", "/api/status", nil)
	var st Status
	decode(t, rr, &st)
	if st.Version != "1.2.3" || st.Hub != "running" || st.UptimeSec != 61 {
		t.Fatalf("status = %+v", st)
	}
	if rr := do(mux, "POST", "/api/status", nil); rr.Code != http.StatusMethodNotAllowed || rr.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("post = %d allow %q", rr.Code, rr.Header().Get("Allow"))
	}
}

func TestJobsAreNeverNull(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, Sources{Jobs: func() []jobstore.Record { return nil }})
	rr := do(mux, "GET", "/api/jobs", nil)
	if strings.TrimSpace(rr.Body.String()) != "[]" {
		t.Fatalf("empty jobs = %q, want []", rr.Body.String())
	}
}

func TestHistoryLimitIsClamped(t *testing.T) {
	var got int
	mux := http.NewServeMux()
	Register(mux, Sources{History: func(n int) []jobstore.Record {
		got = n
		return []jobstore.Record{{ID: 9, State: jobs.Done}}
	}})
	cases := []struct {
		query string
		want  int
	}{
		{"", defaultLimit},
		{"?limit=10", 10},
		{"?limit=99999", maxLimit},
		{"?limit=0", 1},
		{"?limit=abc", defaultLimit},
	}
	for _, c := range cases {
		do(mux, "GET", "/api/history"+c.query, nil)
		if got != c.want {
			t.Errorf("%q: limit = %d, want %d", c.query, got, c.want)
		}
	}
}

func TestLogs(t *testing.T) {
	var gotSource string
	var gotLines int
	mux := http.NewServeMux()
	Register(mux, Sources{Logs: func(source string, lines int) ([]string, error) {
		gotSource, gotLines = source, lines
		if source == "bad" {
			return nil, errors.New(`unknown log source "bad"`)
		}
		return []string{"one", "two"}, nil
	}})
	rr := do(mux, "GET", "/api/logs", nil)
	if gotSource != "hub" || gotLines != defaultLines {
		t.Fatalf("defaults = %q, %d", gotSource, gotLines)
	}
	var out struct {
		Source string   `json:"source"`
		Lines  []string `json:"lines"`
	}
	decode(t, rr, &out)
	if out.Source != "hub" || len(out.Lines) != 2 {
		t.Fatalf("logs = %+v", out)
	}
	do(mux, "GET", "/api/logs?source=host&lines=5", nil)
	if gotSource != "host" || gotLines != 5 {
		t.Fatalf("query = %q, %d", gotSource, gotLines)
	}
	if rr := do(mux, "GET", "/api/logs?source=bad", nil); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad source code = %d", rr.Code)
	}
}

func postControl(h http.Handler, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/api/control", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestControl(t *testing.T) {
	var action string
	mux := http.NewServeMux()
	Register(mux, Sources{Control: func(a string) (any, error) {
		action = a
		if a == "explode" {
			return nil, errors.New("hub is not running")
		}
		return "stopped", nil
	}})
	rr := postControl(mux, `{"action":"hub-stop"}`, nil)
	if rr.Code != http.StatusOK || action != "hub-stop" {
		t.Fatalf("control = %d, action %q", rr.Code, action)
	}
	var out struct {
		Action string `json:"action"`
		Result any    `json:"result"`
	}
	decode(t, rr, &out)
	if out.Action != "hub-stop" || out.Result != "stopped" {
		t.Fatalf("reply = %+v", out)
	}
	if rr := do(mux, "GET", "/api/control", nil); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("get code = %d", rr.Code)
	}
	// A browser form can post text/plain cross-origin: refuse it, and refuse a
	// foreign Origin, but accept the page's own origin.
	if rr := postControl(mux, `{"action":"hub-stop"}`, map[string]string{"Content-Type": "text/plain"}); rr.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain code = %d", rr.Code)
	}
	if rr := postControl(mux, `{"action":"hub-stop"}`, map[string]string{"Origin": "http://evil.example"}); rr.Code != http.StatusForbidden {
		t.Fatalf("foreign origin code = %d", rr.Code)
	}
	if rr := postControl(mux, `{"action":"hub-stop"}`, map[string]string{"Origin": "http://example.com"}); rr.Code != http.StatusOK {
		t.Fatalf("same origin code = %d", rr.Code)
	}
	if rr := postControl(mux, `not json`, nil); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad json code = %d", rr.Code)
	}
	if rr := postControl(mux, `{}`, nil); rr.Code != http.StatusBadRequest {
		t.Fatalf("missing action code = %d", rr.Code)
	}
	rr = postControl(mux, `{"action":"explode"}`, nil)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "hub is not running") {
		t.Fatalf("failed action = %d %q", rr.Code, rr.Body.String())
	}
}

func TestShortPath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("no home folder")
	}
	in := filepath.Join(home, "goui", "metrics")
	want := "~" + in[len(strings.TrimRight(home, `\/`)):]
	if got := ShortPath(in); got != want {
		t.Fatalf("ShortPath(%q) = %q, want %q", in, got, want)
	}
	if got := ShortPath(home); got != "~" {
		t.Fatalf("ShortPath(home) = %q", got)
	}
	if got := ShortPath(home + `\`); got != "~" {
		t.Fatalf("ShortPath(home+) = %q", got)
	}
	// A sibling whose name starts with the home name is not under home.
	sibling := strings.TrimRight(home, `\/`) + "Other\\x"
	if got := ShortPath(sibling); got != sibling {
		t.Fatalf("ShortPath(%q) = %q", sibling, got)
	}
	// Non-path text is left alone.
	if got := ShortPath("built in"); got != "built in" {
		t.Fatalf("ShortPath = %q", got)
	}
}

func TestLoopback(t *testing.T) {
	for _, addr := range []string{"localhost:8787", "127.0.0.1:1", "[::1]:9", "127.5.5.5:80"} {
		if !Loopback(addr) {
			t.Errorf("Loopback(%q) = false", addr)
		}
	}
	for _, addr := range []string{":8787", "0.0.0.0:8787", "192.168.1.2:8787", "example.com:80", "bad"} {
		if Loopback(addr) {
			t.Errorf("Loopback(%q) = true", addr)
		}
	}
}

func TestJobsAllowHeader(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, Sources{
		Jobs:   func() []jobstore.Record { return nil },
		Submit: func(map[string]any) (any, error) { return nil, nil },
	})
	rr := do(mux, "PUT", "/api/jobs", nil)
	if rr.Code != http.StatusMethodNotAllowed || !strings.Contains(rr.Header().Get("Allow"), "POST") {
		t.Fatalf("put = %d allow %q", rr.Code, rr.Header().Get("Allow"))
	}
}

func TestNewServesPage(t *testing.T) {
	h := New(Sources{})
	rr := do(h, "GET", "/", nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "goui portal") {
		t.Fatalf("page = %d %q", rr.Code, rr.Body.String()[:60])
	}
	if rr := do(h, "GET", "/nope", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("unknown path = %d", rr.Code)
	}
}

func postJSON(h http.Handler, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestSubmitAndCancel(t *testing.T) {
	var submitted map[string]any
	var canceled uint64
	mux := http.NewServeMux()
	Register(mux, Sources{
		Submit: func(a map[string]any) (any, error) {
			submitted = a
			if a["tool"] == "bad" {
				return nil, errors.New("unknown tool")
			}
			return map[string]any{"job_id": 7, "state": "running"}, nil
		},
		Cancel: func(id uint64) (any, error) {
			canceled = id
			return map[string]any{"job_id": id}, nil
		},
	})
	rr := postJSON(mux, "/api/jobs", `{"tool":"echo","arguments":{"x":1}}`)
	if rr.Code != http.StatusOK || submitted["tool"] != "echo" {
		t.Fatalf("submit = %d %+v", rr.Code, submitted)
	}
	var out map[string]any
	decode(t, rr, &out)
	if out["job_id"].(float64) != 7 {
		t.Fatalf("submit reply = %+v", out)
	}
	if rr := postJSON(mux, "/api/jobs/42/cancel", `{}`); rr.Code != http.StatusOK || canceled != 42 {
		t.Fatalf("cancel = %d, id %d", rr.Code, canceled)
	}
	if rr := postJSON(mux, "/api/jobs/abc/cancel", `{}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad id = %d", rr.Code)
	}
	if rr := postJSON(mux, "/api/jobs", `{"tool":"bad"}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("failed submit = %d", rr.Code)
	}
	if rr := postJSON(mux, "/api/jobs", `null`); rr.Code != http.StatusBadRequest {
		t.Fatalf("null body = %d", rr.Code)
	}
	if rr := postJSON(mux, "/api/jobs", `{"tool":"echo"}{"x":1}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("trailing body = %d", rr.Code)
	}
	// A mutation from a foreign page is refused.
	req := httptest.NewRequest("POST", "/api/jobs", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://evil.example")
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("foreign origin = %d", rr.Code)
	}
}

func TestTokenAuth(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	h := TokenAuth("s3cret", ok)
	if rr := do(h, "GET", "/api/jobs", nil); rr.Code != http.StatusNoContent {
		t.Fatalf("read without token = %d", rr.Code)
	}
	if rr := do(h, "POST", "/api/control", strings.NewReader("{}")); rr.Code != http.StatusUnauthorized {
		t.Fatalf("post without token = %d", rr.Code)
	}
	withToken := func(auth string) int {
		req := httptest.NewRequest("POST", "/api/control", strings.NewReader("{}"))
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr.Code
	}
	if code := withToken("Bearer wrong"); code != http.StatusUnauthorized {
		t.Fatalf("wrong token = %d", code)
	}
	if code := withToken("Basic s3cret"); code != http.StatusUnauthorized {
		t.Fatalf("wrong scheme = %d", code)
	}
	// The scheme is case-insensitive and the credential may be padded.
	if code := withToken("bearer  s3cret "); code != http.StatusNoContent {
		t.Fatalf("lowercase scheme = %d", code)
	}
	if code := withToken("Bearer s3cret"); code != http.StatusNoContent {
		t.Fatalf("right token = %d", code)
	}
	// No token, or a blank one, means no check.
	for _, tok := range []string{"", "   "} {
		if rr := do(TokenAuth(tok, ok), "POST", "/api/control", strings.NewReader("{}")); rr.Code != http.StatusNoContent {
			t.Fatalf("token %q = %d", tok, rr.Code)
		}
	}
}

func TestTokenAuthOverPortal(t *testing.T) {
	var acted bool
	h := TokenAuth("t", New(Sources{Control: func(string) (any, error) { acted = true; return "ok", nil }}))
	if rr := do(h, "GET", "/", nil); rr.Code != http.StatusOK {
		t.Fatalf("page without token = %d", rr.Code)
	}
	post := func(tok string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/control", strings.NewReader(`{"action":"hub-status"}`))
		req.Header.Set("Content-Type", "application/json")
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}
	if rr := post(""); rr.Code != http.StatusUnauthorized || acted {
		t.Fatalf("unauthenticated action = %d, acted %v", rr.Code, acted)
	}
	if rr := post("t"); rr.Code != http.StatusOK || !acted {
		t.Fatalf("authenticated action = %d, acted %v", rr.Code, acted)
	}
}

func TestPluginCheckAndToggle(t *testing.T) {
	var set []string
	mux := http.NewServeMux()
	Register(mux, Sources{
		Plugins: func() []Plugin { return []Plugin{{Name: "edge", Disabled: true}} },
		PluginCheck: func() []PluginCheck {
			return []PluginCheck{{Name: "edge", Program: "edge.exe", HubRunning: true, HubPort: 9222}}
		},
		PluginSet: func(name string, enabled bool) error {
			switch name {
			case "nope":
				return fmt.Errorf("%w: no such plugin", ErrNotFound)
			case "io":
				return errors.New("disk full")
			}
			set = append(set, fmt.Sprintf("%s=%v", name, enabled))
			return nil
		},
	})
	rr := do(mux, "GET", "/api/plugins/check", nil)
	var cs []PluginCheck
	decode(t, rr, &cs)
	if len(cs) != 1 || cs[0].Name != "edge" || !cs[0].HubRunning || cs[0].HubPort != 9222 {
		t.Fatalf("checks = %+v", cs)
	}
	rr = postJSON(mux, "/api/plugins/edge/enable", `{}`)
	if rr.Code != http.StatusOK || len(set) != 1 || set[0] != "edge=true" {
		t.Fatalf("enable = %d %v", rr.Code, set)
	}
	rr = postJSON(mux, "/api/plugins/edge/disable", `{}`)
	if rr.Code != http.StatusOK || len(set) != 2 || set[1] != "edge=false" {
		t.Fatalf("disable = %d %v", rr.Code, set)
	}
	if rr := postJSON(mux, "/api/plugins/nope/disable", `{}`); rr.Code != http.StatusNotFound {
		t.Fatalf("unknown plugin = %d, want 404", rr.Code)
	}
	if rr := postJSON(mux, "/api/plugins/io/disable", `{}`); rr.Code != http.StatusInternalServerError {
		t.Fatalf("store error = %d, want 500", rr.Code)
	}
	// A foreign page cannot toggle a plugin.
	req := httptest.NewRequest("POST", "/api/plugins/edge/disable", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://evil.example")
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("foreign origin = %d", rr.Code)
	}
}

func TestEveryMutationIsAudited(t *testing.T) {
	var got []string
	mux := http.NewServeMux()
	Register(mux, Sources{
		Control: func(a string) (any, error) {
			if a == "hub-stop" {
				return "stopped", nil
			}
			return nil, errors.New("bad action")
		},
		Submit:    func(map[string]any) (any, error) { return map[string]any{"job_id": 1}, nil },
		Cancel:    func(id uint64) (any, error) { return map[string]any{"job_id": id}, nil },
		PluginSet: func(string, bool) error { return nil },
		Audit:     func(e audit.Entry) { got = append(got, fmt.Sprintf("%s:%s:%s", e.Action, e.Target, e.Outcome)) },
	})
	postControl(mux, `{"action":"hub-stop"}`, nil)
	postControl(mux, `{"action":"explode"}`, nil)
	postJSON(mux, "/api/jobs", `{"tool":"echo"}`)
	postJSON(mux, "/api/jobs/7/cancel", `{}`)
	postJSON(mux, "/api/plugins/edge/disable", `{}`)
	postJSON(mux, "/api/plugins/edge/enable", `{}`)
	want := []string{
		"hub-stop::ok",
		"explode::bad action",
		"job.submit:echo:ok",
		"job.cancel:7:ok",
		"plugin.disable:edge:ok",
		"plugin.enable:edge:ok",
	}
	if len(got) != len(want) {
		t.Fatalf("audit = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("audit[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestAuditEndpoint(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, Sources{AuditLog: func(limit int) []audit.Entry {
		if limit != 5 {
			t.Errorf("limit = %d, want 5", limit)
		}
		return []audit.Entry{{Action: "hub-stop", Outcome: "ok"}}
	}})
	rr := do(mux, "GET", "/api/audit?limit=5", nil)
	var es []audit.Entry
	decode(t, rr, &es)
	if len(es) != 1 || es[0].Action != "hub-stop" {
		t.Fatalf("audit = %+v", es)
	}
}

func TestRejectedMutationsAreAudited(t *testing.T) {
	var got []string
	mux := http.NewServeMux()
	Register(mux, Sources{
		Submit: func(map[string]any) (any, error) { return nil, nil },
		Cancel: func(uint64) (any, error) { return nil, nil },
		Audit:  func(e audit.Entry) { got = append(got, e.Action) },
	})
	// Wrong content type is refused before the handler runs, but recorded.
	req := httptest.NewRequest("POST", "/api/jobs", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "text/plain")
	mux.ServeHTTP(httptest.NewRecorder(), req)
	// A malformed id and a null body are recorded by their handlers.
	postJSON(mux, "/api/jobs/abc/cancel", `{}`)
	postJSON(mux, "/api/jobs", `null`)
	want := []string{"rejected", "job.cancel", "job.submit"}
	if len(got) != len(want) {
		t.Fatalf("audit = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("audit = %v, want %v", got, want)
		}
	}
}

func TestInputEndpoint(t *testing.T) {
	var gotID uint64
	var gotData string
	var audits []string
	mux := http.NewServeMux()
	Register(mux, Sources{
		Input: func(id uint64, data string) (any, error) {
			gotID, gotData = id, data
			if data == "bad" {
				return nil, errors.New("job 7 does not accept input")
			}
			return map[string]any{"accepted": true}, nil
		},
		Audit: func(e audit.Entry) { audits = append(audits, e.Action) },
	})
	rr := postJSON(mux, "/api/jobs/7/input", `{"input":"hello"}`)
	if rr.Code != http.StatusOK || gotID != 7 || gotData != "hello" {
		t.Fatalf("input = %d, %d %q", rr.Code, gotID, gotData)
	}
	if rr := postJSON(mux, "/api/jobs/7/input", `{"input":"bad"}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("refused input = %d", rr.Code)
	}
	if rr := postJSON(mux, "/api/jobs/abc/input", `{"input":"x"}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad id = %d", rr.Code)
	}
	if rr := postJSON(mux, "/api/jobs/7/input", `{}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("missing input = %d", rr.Code)
	}
	// Every request, accepted or not, is audited exactly once.
	if len(audits) != 4 {
		t.Fatalf("audit = %v, want 4 entries", audits)
	}
	for _, a := range audits {
		if a != "job.input" {
			t.Fatalf("audit = %v", audits)
		}
	}
}

func TestSessionsAndDisk(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, Sources{
		Sessions: func() []Session {
			return []Session{{Kind: "hub", Title: "hub", State: "running", Detail: "1 queued"}}
		},
		Disk: func() Disk {
			return Disk{Dir: "recv", Items: []DiskItem{{Job: 3, ID: "abc", State: "done", Rows: 10, Bytes: 2048}}}
		},
	})
	rr := do(mux, "GET", "/api/sessions", nil)
	var ss []Session
	decode(t, rr, &ss)
	if len(ss) != 1 || ss[0].State != "running" || ss[0].Detail != "1 queued" {
		t.Fatalf("sessions = %+v", ss)
	}
	rr = do(mux, "GET", "/api/disk", nil)
	var dk Disk
	decode(t, rr, &dk)
	if dk.Dir != "recv" || len(dk.Items) != 1 || dk.Items[0].Job != 3 || dk.Items[0].Bytes != 2048 {
		t.Fatalf("disk = %+v", dk)
	}
	for _, path := range []string{"/api/sessions", "/api/disk"} {
		if rr := do(mux, "POST", path, nil); rr.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST %s = %d", path, rr.Code)
		}
	}
}

func TestSessionsAndDiskEmpty(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, Sources{
		Sessions: func() []Session { return nil },
		Disk:     func() Disk { return Disk{} },
	})
	rr := do(mux, "GET", "/api/sessions", nil)
	if strings.TrimSpace(rr.Body.String()) != "[]" {
		t.Fatalf("empty sessions = %q, want []", rr.Body.String())
	}
	rr = do(mux, "GET", "/api/disk", nil)
	var dk Disk
	decode(t, rr, &dk)
	if dk.Items == nil || len(dk.Items) != 0 {
		t.Fatalf("empty disk = %+v (items must be an empty array, not null)", dk)
	}
}

func TestAlerts(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, Sources{Alerts: func() []Alert {
		return []Alert{{Level: "error", Text: "a job failed"}}
	}})
	rr := do(mux, "GET", "/api/alerts", nil)
	var as []Alert
	decode(t, rr, &as)
	if len(as) != 1 || as[0].Level != "error" || as[0].Text != "a job failed" {
		t.Fatalf("alerts = %+v", as)
	}
	// No alerts is an empty array, not null.
	mux = http.NewServeMux()
	Register(mux, Sources{Alerts: func() []Alert { return nil }})
	rr = do(mux, "GET", "/api/alerts", nil)
	if strings.TrimSpace(rr.Body.String()) != "[]" {
		t.Fatalf("empty alerts = %q", rr.Body.String())
	}
}

func TestRadar(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, Sources{Radar: func() Radar {
		return Radar{URL: "http://x", Incidents: []map[string]any{{"id": "12"}}, Columns: 2, Edges: 1}
	}})
	rr := do(mux, "GET", "/api/radar", nil)
	var d Radar
	decode(t, rr, &d)
	if d.URL != "http://x" || len(d.Incidents) != 1 || d.Columns != 2 || d.Edges != 1 {
		t.Fatalf("radar = %+v", d)
	}
	if d.Alerts == nil {
		t.Fatal("alerts must be an empty array, not null")
	}
}

func TestPluginsAndMetrics(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, Sources{
		Plugins: func() []Plugin {
			return []Plugin{{Name: "edge", Commands: []string{"nav"}, Capabilities: []Capability{{Name: "tabs", Risk: "low"}}}}
		},
		Metrics: func() any { return map[string]any{"sources": []int{1, 2}} },
	})
	rr := do(mux, "GET", "/api/plugins", nil)
	var ps []Plugin
	decode(t, rr, &ps)
	if len(ps) != 1 || ps[0].Name != "edge" || ps[0].Capabilities[0].Name != "tabs" {
		t.Fatalf("plugins = %+v", ps)
	}
	rr = do(mux, "GET", "/api/metrics", nil)
	var m map[string]any
	decode(t, rr, &m)
	if len(m["sources"].([]any)) != 2 {
		t.Fatalf("metrics = %+v", m)
	}
}
