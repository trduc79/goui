package mcp

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goui/internal/radar"
)

func incidentTool(t *testing.T) tool {
	t.Helper()
	for _, tool := range radarTools() {
		if tool.Name == "radar_incident" {
			return tool
		}
	}
	t.Fatal("radar_incident not registered")
	return tool{}
}

func TestRadarProbeTestRequiresID(t *testing.T) {
	for _, registered := range radarTools() {
		if registered.Name != "radar_probe_test" {
			continue
		}
		if _, err := registered.call(args{}); err == nil || !strings.Contains(err.Error(), "give an id") {
			t.Fatalf("missing probe id error = %v", err)
		}
		return
	}
	t.Fatal("radar_probe_test not registered")
}

func TestRadarTriageToolsRejectMissingInputs(t *testing.T) {
	for _, registered := range radarTriageTools() {
		if registered.Name == "dbx_runs" {
			continue
		}
		if _, err := registered.call(args{}); err == nil || !strings.Contains(err.Error(), "give ") {
			t.Errorf("%s missing input error = %v", registered.Name, err)
		}
	}
}

func TestRadarIncidentRead(t *testing.T) {
	dir, err := os.MkdirTemp(".", "radar-incident-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("GOUI_RADAR_DIR", dir)
	st, err := radar.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	at := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	old := radar.Incident{ID: "sig-2026-12-21", Day: "2026-12-21", Sig: "sig", State: radar.IncResolved, Root: "source", First: at.Add(-24 * time.Hour)}
	cur := radar.Incident{ID: "sig-2026-12-22", Day: "2026-12-22", Sig: "sig", Category: "copy", State: radar.IncOpen, Root: "source", Impact: 3, Members: []string{"run-1"}, First: at, Last: at}
	for _, inc := range []radar.Incident{old, cur} {
		if _, err := radar.SaveIncident(st, at, inc); err != nil {
			t.Fatal(err)
		}
	}
	graph := radar.NewGraph()
	graph.UpsertNode(radar.Node{Key: "source"}, at)
	graph.UpsertNode(radar.Node{Key: "report"}, at)
	graph.AddEdge(radar.Edge{From: "source", To: "report", Kind: radar.EdgeReads}, at)
	if err := radar.SaveGraph(st, graph, at); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	config, _ := json.Marshal(radar.CommitFile{Commitments: []radar.Commit{{ID: "report-due", DS: "report", Tier: "critical"}}})
	if err := os.WriteFile(filepath.Join(dir, "config", "commitments.json"), config, 0o600); err != nil {
		t.Fatal(err)
	}

	tool := incidentTool(t)
	if got := tool.InputSchema["required"].([]string); len(got) != 1 || got[0] != "incident" {
		t.Fatalf("required input = %v", got)
	}
	read := func() map[string]any {
		t.Helper()
		result, err := tool.call(args{"incident": cur.ID})
		if err != nil {
			t.Fatal(err)
		}
		return result.(map[string]any)
	}
	packet := read() // OpenRead must work while the hub holds the writer lock.
	if got := packet["incident"].(radar.Incident); got.State != radar.IncOpen || got.Members[0] != "run-1" {
		t.Fatalf("incident = %+v", got)
	}
	if got := packet["history"].([]radar.Incident); len(got) != 1 || got[0].ID != old.ID {
		t.Fatalf("signature history = %+v", got)
	}
	if got := packet["downstream"].([]string); len(got) != 2 || got[0] != "source" || got[1] != "report" {
		t.Fatalf("downstream = %v", got)
	}
	if got := packet["commitments"].([]radar.Commit); len(got) != 1 || got[0].ID != "report-due" {
		t.Fatalf("commitments = %+v", got)
	}

	cur.State = radar.IncAcked
	cur.Notes = []radar.Note{{At: at.Add(time.Minute), Who: "operator", Kind: "ack"}}
	if _, err := radar.SaveIncident(st, at.Add(time.Minute), cur); err != nil {
		t.Fatal(err)
	}
	if got := read()["incident"].(radar.Incident); got.State != radar.IncAcked || len(got.Notes) != 1 {
		t.Fatalf("read returned stale incident = %+v", got)
	}
}

func TestRadarIncidentUnknownAndUnavailable(t *testing.T) {
	tool := incidentTool(t)
	t.Setenv("GOUI_RADAR_DIR", "")
	for _, tc := range []struct {
		input args
		want  string
	}{
		{args{}, "incident: give the id"},
		{args{"incident": "missing"}, "set GOUI_RADAR_DIR"},
	} {
		if _, err := tool.call(tc.input); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("call(%v) error = %v, want %q", tc.input, err, tc.want)
		}
	}
	dir, err := os.MkdirTemp(".", "radar-incident-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("GOUI_RADAR_DIR", dir)
	if _, err := tool.call(args{"incident": "missing"}); err == nil || !strings.Contains(err.Error(), `no incident "missing"`) {
		t.Fatalf("unknown incident error = %v", err)
	}
}

func TestRadarMCPWritesThroughActiveHub(t *testing.T) {
	dir := t.TempDir()
	at := time.Now().UTC()
	st, err := radar.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	inc := radar.Incident{ID: "incident-1", Day: at.Format("2006-01-02"), State: radar.IncOpen, First: at, Last: at}
	if _, err := radar.SaveIncident(st, at, inc); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	api, err := radar.NewAPI(dir, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	srv := httptest.NewServer(api.Handler())
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOUI_RADAR_ADDR", u.Host)
	t.Setenv("GOUI_RADAR_TOKEN", "test-token")
	t.Setenv("GOUI_RADAR_DIR", dir)
	tools := make(map[string]tool)
	for _, registered := range radarTools() {
		tools[registered.Name] = registered
	}
	for _, tc := range []struct {
		name  string
		input args
		state string
	}{
		{"radar_ack", args{"incident": inc.ID, "text": "investigating"}, radar.IncAcked},
		{"radar_note", args{"incident": inc.ID, "text": "found cause"}, radar.IncAcked},
		{"radar_resolve", args{"incident": inc.ID, "text": "fixed", "jira": "OPS-1"}, radar.IncResolved},
	} {
		got, err := tools[tc.name].call(tc.input)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if next := got.(radar.Incident); next.State != tc.state {
			t.Fatalf("%s: state = %s, want %s", tc.name, next.State, tc.state)
		}
	}
	got, err := tools["radar_propose"].call(args{"from": "source", "to": "report", "why": "observed lineage", "confidence": "high"})
	if err != nil {
		t.Fatal(err)
	}
	if !got.(map[string]any)["new"].(bool) {
		t.Fatal("expected a new proposal")
	}
	suggestions, err := radar.LoadSuggestions(api.Store())
	if err != nil || len(suggestions) != 1 || suggestions[0].State != radar.SugPending {
		t.Fatalf("pending suggestions = %+v, error = %v", suggestions, err)
	}
	t.Setenv("GOUI_RADAR_TOKEN", "wrong")
	if _, err := tools["radar_note"].call(args{"incident": inc.ID, "text": "blocked"}); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("wrong token error = %v", err)
	}
	t.Setenv("GOUI_RADAR_TOKEN", "")
	if _, err := tools["radar_note"].call(args{"incident": inc.ID, "text": "blocked"}); err == nil || !strings.Contains(err.Error(), "GOUI_RADAR_TOKEN") {
		t.Fatalf("missing token error = %v", err)
	}
	t.Setenv("GOUI_RADAR_TOKEN", "test-token")
	t.Setenv("GOUI_RADAR_ADDR", "example.com:8788")
	if _, err := tools["radar_note"].call(args{"incident": inc.ID, "text": "blocked"}); err == nil || !strings.Contains(err.Error(), "localhost") {
		t.Fatalf("nonlocal hub error = %v", err)
	}
}
