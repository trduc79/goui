package radar

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHeartbeatPersistsAcrossHubRestart(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	api, err := NewAPI(dir, "tok")
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := api.IngestBatch("helper-a", []WatchEvent{{
		Seq: 1, At: at, Kind: "heartbeat",
	}})
	if err != nil || receipt.Upto != 1 || receipt.Accepted != 1 {
		t.Fatalf("heartbeat was not acknowledged: %+v, %v", receipt, err)
	}
	if err := api.Close(); err != nil {
		t.Fatal(err)
	}
	api, err = NewAPI(dir, "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	r := httptest.NewRequest(http.MethodGet, "/api/radar/health", nil)
	r.Header.Set("X-Radar-Token", "tok")
	w := httptest.NewRecorder()
	api.Handler().ServeHTTP(w, r)
	var health struct {
		Heartbeats map[string]time.Time `json:"heartbeats"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &health) != nil ||
		!health.Heartbeats["helper-a"].Equal(at) {
		t.Fatalf("restart lost heartbeat: %d %s", w.Code, w.Body.String())
	}
	if _, err := api.IngestBatch("helper-a", []WatchEvent{{
		Seq: 2, At: at.Add(time.Minute), Kind: "heartbeat", Line: "untrusted",
	}}); err == nil {
		t.Fatal("heartbeat with payload was accepted")
	}
}
