package radar

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWatchEventIngestAcknowledgesAndRecoversAfterRestart(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	api, err := NewAPI(dir, "tok")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(api.Handler())
	post := func(source, token string, events ...WatchEvent) (int, string) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"source": source, "events": events})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest("POST", server.URL+"/api/radar/events", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Radar-Token", token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, string(out)
	}
	packet := func(seq int64, run, state string) WatchEvent {
		line, _ := json.Marshal(watchPacket{Run: run, Pipeline: "PL_Orders", State: state,
			Chain: []string{"PL_Orders/Copy"}, Category: "copy.sink.dup", Sig: "abc123",
			Out: "ds via ls sql:dw/dbo.Orders"})
		return WatchEvent{Seq: seq, At: at, Kind: "packet", Ref: run, Line: string(line)}
	}
	if code, _ := post("remote-a", "", packet(7, "run-1", "failed")); code != http.StatusForbidden {
		t.Fatalf("ingest without token = %d", code)
	}
	if code, body := post("remote-a", "tok", packet(7, "run-1", "failed"), packet(8, "run-2", "failed")); code != 200 || !strings.Contains(body, `"upto":8`) || !strings.Contains(body, `"accepted":2`) {
		t.Fatalf("ingest = %d %s", code, body)
	}
	inc := api.inc.List("")
	if len(inc) != 1 || inc[0].State != IncOpen || len(inc[0].Members) != 2 || inc[0].Root != "PL_Orders/Copy" {
		t.Fatalf("grouped incident = %+v", inc)
	}
	if code, body := post("remote-a", "tok", packet(7, "run-1", "failed"), packet(8, "run-2", "failed")); code != 200 || !strings.Contains(body, `"accepted":0`) {
		t.Fatalf("retry = %d %s", code, body)
	}
	if code, _ := post("remote-a", "tok", WatchEvent{Seq: 9, At: at.Add(time.Minute), Kind: "recovered", Ref: "run-1"}); code != 200 {
		t.Fatalf("first recovery = %d", code)
	}
	if state := api.inc.List("")[0].State; state != IncOpen {
		t.Fatalf("first recovery closed other failure: %s", state)
	}
	server.Close()
	if err := api.Close(); err != nil {
		t.Fatal(err)
	}
	api, err = NewAPI(dir, "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	server = httptest.NewServer(api.Handler())
	defer server.Close()
	if code, body := post("remote-a", "tok",
		WatchEvent{Seq: 9, At: at.Add(time.Minute), Kind: "recovered", Ref: "run-1"},
		WatchEvent{Seq: 10, At: at.Add(2 * time.Minute), Kind: "recovered", Ref: "run-2"}); code != 200 || !strings.Contains(body, `"upto":10`) || !strings.Contains(body, `"accepted":1`) {
		t.Fatalf("restart retry = %d %s", code, body)
	}
	if state := api.inc.List("")[0].State; state != IncRecovered {
		t.Fatalf("incident not recovered: %s", state)
	}
	if code, body := post("remote-a", "tok", WatchEvent{Seq: 11, At: at, Kind: "map", Ref: "adf:f1/pl:Load",
		Line: `{"kind":"adf","row":{"kind":"pipeline","node":"adf:f1/pl:Load","reads":"source","writes":"target"}}`}); code != 200 || !strings.Contains(body, `"accepted":1`) {
		t.Fatalf("map event = %d %s", code, body)
	}
	sess, err := api.session()
	if err != nil {
		t.Fatal(err)
	}
	if !sess.Graph.HasEdge("adf:f1/ds:source", EdgeReads, "adf:f1/pl:Load") ||
		!sess.Graph.HasEdge("adf:f1/pl:Load", EdgeWrites, "adf:f1/ds:target") {
		t.Fatalf("map event did not update graph: %+v", sess.Graph.Edges())
	}
	if code, body := post("remote-a", "tok", WatchEvent{Seq: 12, At: at, Kind: "run", Ref: "run-3"}); code != 200 || !strings.Contains(body, `"ignored":1`) {
		t.Fatalf("unhandled run event = %d %s", code, body)
	}
	runLine, err := json.Marshal(Run{ID: "run-4", Node: "adf:f1/pl:Load",
		Start: at, End: at.Add(90 * time.Second), Status: "Succeeded"})
	if err != nil {
		t.Fatal(err)
	}
	if code, body := post("remote-a", "tok", WatchEvent{Seq: 13, At: at, Kind: "run", Ref: "run-4", Line: string(runLine)}); code != 200 || !strings.Contains(body, `"upto":13`) {
		t.Fatalf("structured run event = %d %s", code, body)
	}
	sess, err = api.session()
	if err != nil {
		t.Fatal(err)
	}
	if stats := sess.Timing.Stats("adf:f1/pl:Load"); stats.N != 1 || stats.P50 != 90 {
		t.Fatalf("run history not persisted: %+v", stats)
	}
}

func TestWatchEventIngestRejectsInvalidBatchBeforeWriting(t *testing.T) {
	api, err := NewAPI(t.TempDir(), "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	bad := WatchEvent{Seq: 1, At: time.Now(), Kind: "packet", Ref: "run-1",
		Line: `{"run":"run-2","pipeline":"P","state":"failed"}`}
	body, _ := json.Marshal(map[string]any{"source": "remote-a", "events": []WatchEvent{bad}})
	req := httptest.NewRequest("POST", "/api/radar/events", bytes.NewReader(body))
	req.Header.Set("X-Radar-Token", "tok")
	res := httptest.NewRecorder()
	api.Handler().ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest || api.ingest.cursors["remote-a"] != 0 || len(api.inc.List("")) != 0 {
		t.Fatalf("invalid packet changed state: %d %s", res.Code, res.Body.String())
	}
	body, _ = json.Marshal(map[string]any{"source": "remote-a", "events": []WatchEvent{{
		Seq: 1, At: time.Now(), Kind: "map", Ref: "node-1",
		Line: `{"kind":"observed","row":{"from":"node-1","kind":"reads"}}`,
	}}})
	req = httptest.NewRequest("POST", "/api/radar/events", bytes.NewReader(body))
	req.Header.Set("X-Radar-Token", "tok")
	res = httptest.NewRecorder()
	api.Handler().ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest || api.ingest.cursors["remote-a"] != 0 {
		t.Fatalf("invalid map advanced cursor: %d %s", res.Code, res.Body.String())
	}
	body, _ = json.Marshal(map[string]any{"source": "remote-a", "events": []WatchEvent{{
		Seq: 1, At: time.Now(), Kind: "run", Ref: "run-1",
		Line: `{"id":"run-2","node":"adf:f1/pl:Load","start":"2026-12-21T05:00:00Z","status":"Succeeded"}`,
	}}})
	req = httptest.NewRequest("POST", "/api/radar/events", bytes.NewReader(body))
	req.Header.Set("X-Radar-Token", "tok")
	res = httptest.NewRecorder()
	api.Handler().ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest || api.ingest.cursors["remote-a"] != 0 {
		t.Fatalf("mismatched run advanced cursor: %d %s", res.Code, res.Body.String())
	}
}

func TestWatchDatasetUpdatePersistsOnlyValidatedEvidence(t *testing.T) {
	api, err := NewAPI(t.TempDir(), "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	at := time.Date(2026, 12, 21, 6, 0, 0, 0, time.UTC)
	update := Event{DS: "sql:dw/orders", T: at.Add(-time.Minute), Seen: at,
		Period: "2026-12-21", Kind: EvUpdate, How: "probe.fs", Prec: "m", N: 100}
	line, err := json.Marshal(update)
	if err != nil {
		t.Fatal(err)
	}
	invalid := WatchEvent{Seq: 1, At: at, Kind: "update", Ref: "sql:dw/other", Line: string(line)}
	if _, err := api.IngestBatch("remote-a", []WatchEvent{invalid}); !errors.Is(err, ErrInvalidEventBatch) {
		t.Fatalf("mismatched update accepted: %v", err)
	}
	valid := WatchEvent{Seq: 1, At: at, Kind: "update", Ref: update.DS, Line: string(line)}
	if receipt, err := api.IngestBatch("remote-a", []WatchEvent{valid}); err != nil || receipt.Upto != 1 {
		t.Fatalf("update ingest = %+v, %v", receipt, err)
	}
	sess, err := api.session()
	if err != nil {
		t.Fatal(err)
	}
	events := sess.Updates[update.DS]
	if len(events) != 1 || events[0].Period != update.Period || events[0].How != update.How || events[0].N != 100 {
		t.Fatalf("update evidence = %+v", events)
	}
}
