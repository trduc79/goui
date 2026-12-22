package radar

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHistoryBoundsAndAsKnownAt(t *testing.T) {
	api, err := NewAPI(t.TempDir(), "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	at := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		start := at.Add(time.Duration(i) * time.Minute)
		if _, err := api.store.Append("runs", start, Run{ID: string(rune('a' + i)), Node: "adf:orders", Start: start, Status: "Succeeded"}); err != nil {
			t.Fatal(err)
		}
		if _, err := api.store.Append("updates", start, Event{DS: "sql:orders", T: start,
			Seen: start.Add(2 * time.Minute), Period: "2026-12-22", Kind: EvUpdate, How: "probe.fs", Prec: "s"}); err != nil {
			t.Fatal(err)
		}
	}
	get := func(query string) (int, struct {
		Runs    []Run   `json:"runs"`
		Updates []Event `json:"updates"`
	}) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/radar/history?"+query, nil)
		r.Header.Set("X-Radar-Token", "tok")
		w := httptest.NewRecorder()
		api.Handler().ServeHTTP(w, r)
		var result struct {
			Runs    []Run   `json:"runs"`
			Updates []Event `json:"updates"`
		}
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return w.Code, result
	}
	code, result := get("limit=2")
	if code != http.StatusOK || len(result.Runs) != 2 || len(result.Updates) != 2 ||
		!result.Runs[0].Start.Equal(at.Add(2*time.Minute)) ||
		!result.Updates[0].Seen.Equal(at.Add(4*time.Minute)) {
		t.Fatalf("newest bounded history: code %d, %+v", code, result)
	}
	code, result = get("node=sql%3Aorders&at=2026-12-22T06%3A03%3A00Z")
	if code != http.StatusOK || len(result.Runs) != 0 || len(result.Updates) != 2 {
		t.Fatalf("as-known-at update history: code %d, %+v", code, result)
	}
	if code, _ := get("limit=101"); code != http.StatusBadRequest {
		t.Fatalf("accepted invalid limit: %d", code)
	}
	if code, _ := get("at=invalid"); code != http.StatusBadRequest {
		t.Fatalf("accepted invalid time: %d", code)
	}
}
