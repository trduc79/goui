package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goui/internal/radar"
)

func TestRadarCLIConfigUsesHubWriter(t *testing.T) {
	dir := t.TempDir()
	api, err := radar.NewAPI(dir, "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	srv := httptest.NewServer(api.Handler())
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	export := filepath.Join(t.TempDir(), "export.json")
	if err := cmdRadarClient([]string{"config", "export", "commitments",
		"-addr", addr, "-token", "tok", "-file", export}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(export); err != nil || !strings.Contains(string(b), "commitments") {
		t.Fatalf("export = %q, %v", b, err)
	}
	if err := os.WriteFile(export, []byte(`{"commitments":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmdRadarClient([]string{"config", "import", "commitments",
		"-addr", addr, "-token", "tok", "-file", export, "-reason", "reviewed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "config", "changes.jsonl")); err != nil {
		t.Fatalf("hub did not audit import: %v", err)
	}
	if err := cmdRadarClient([]string{"config", "import", "commitments",
		"-addr", addr, "-token", "bad", "-file", export, "-reason", "reviewed"}); err == nil {
		t.Fatal("invalid hub token was accepted")
	}
}

func TestRadarCLIReadRoutesAndValidation(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Radar-Token") != "tok" {
			t.Error("missing hub token")
		}

		paths = append(paths, r.URL.String())
		w.Write([]byte("{}\n"))
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	for _, args := range [][]string{
		{"find", "-addr", addr, "-token", "tok", "sales orders"},
		{"eta", "-addr", addr, "-token", "tok", "-due", "2026-12-23T07:00:00Z", "report:a"},
		{"map", "down", "-addr", addr, "-token", "tok", "-depth", "2", "sql:dw/orders"},
	} {
		if err := cmdRadarClient(args); err != nil {
			t.Fatal(err)
		}
	}
	if len(paths) != 3 || !strings.Contains(paths[0], "q=sales+orders") ||
		!strings.Contains(paths[1], "target=report%3Aa") ||
		!strings.Contains(paths[2], "dir=down") {
		t.Fatalf("incorrect hub routes: %v", paths)
	}
	if err := cmdRadarClient([]string{"map", "up", "-addr", addr, "-token", "tok",
		"-depth", "0", "node"}); err == nil {
		t.Fatal("invalid depth was sent")
	}
	if err := cmdRadarClient([]string{"find", "-addr", "example.com:8788",
		"-token", "tok", "node"}); err == nil {
		t.Fatal("non-localhost hub was accepted")
	}
	if len(paths) != 3 {
		t.Fatal("invalid requests reached hub")
	}
}

func TestRadarCommandIsDispatched(t *testing.T) {
	old := os.Args
	os.Args = []string{"goui", "radar", "unknown"}
	defer func() { os.Args = old }()
	err := run()
	if err == nil || !strings.Contains(err.Error(), "radar: unknown command") {
		t.Fatalf("radar dispatch: %v", err)
	}
}

func TestRadarCLIIncidentUsesHubWriter(t *testing.T) {
	dir := t.TempDir()
	at := time.Now().UTC()
	st, err := radar.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	inc := radar.Incident{ID: "cli-incident", Day: at.Format("2006-01-02"), State: radar.IncOpen, First: at, Last: at}
	if _, err := radar.SaveIncident(st, at, inc); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	api, err := radar.NewAPI(dir, "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	srv := httptest.NewServer(api.Handler())
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	for _, args := range [][]string{
		{"incident", "list", "-addr", addr, "-token", "tok", "-day", inc.Day},
		{"incident", "ack", "-addr", addr, "-token", "tok", inc.ID},
		{"incident", "note", "-addr", addr, "-token", "tok", "-text", "investigating", inc.ID},
		{"incident", "resolve", "-addr", addr, "-token", "tok", "-text", "fixed", "-jira", "OPS-1", inc.ID},
	} {
		if err := cmdRadarClient(args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	incidents, err := radar.LoadIncidents(api.Store())
	if err != nil {
		t.Fatal(err)
	}
	got, ok := incidents.Get(inc.ID)
	if !ok || got.State != radar.IncResolved || got.Jira != "OPS-1" || len(got.Notes) != 3 {
		t.Fatalf("incident after CLI writes = %+v, exists = %v", got, ok)
	}
	for _, args := range [][]string{
		{"incident", "note", "-addr", addr, "-token", "tok", inc.ID},
		{"incident", "ack", "-addr", addr, "-token", "bad", inc.ID},
		{"incident", "list", "-addr", addr, "-token", "tok", "-day", "2026-99-01"},
	} {
		if err := cmdRadarClient(args); err == nil {
			t.Fatalf("invalid request accepted: %v", args)
		}
	}
}
