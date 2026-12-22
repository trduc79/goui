package radar

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestEvaluateCommitmentsUsesEvidenceAndDedupesTransitions(t *testing.T) {
	api, err := NewAPI(t.TempDir(), "tok")
	if err != nil {
		t.Fatal(err)
	}

	defer api.Close()
	config := CommitFile{Commitments: []Commit{{ID: "orders-daily",
		DS: "sql:dw/orders", Every: Cad1d, By: "06:00",
		Grace: "10m", Tier: "critical"}}}
	if err := SaveConfig(filepath.Join(api.store.Dir(), "config", "commitments.json"), config); err != nil {
		t.Fatal(err)
	}

	day := time.Date(2026, 12, 22, 6, 16, 0, 0, time.UTC)
	if alerts, err := api.EvaluateCommitments(day, time.UTC); err != nil || len(alerts) != 0 {
		t.Fatalf("no evidence must not imply a miss: %+v, %v", alerts, err)
	}
	add := func(seq int64, when time.Time, period string) {
		t.Helper()
		u := Event{DS: "sql:dw/orders", T: when, Seen: when.Add(time.Minute),
			Period: period, Kind: EvUpdate, How: "probe.fs", Prec: "m"}
		line, err := json.Marshal(u)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := api.IngestBatch("remote-a", []WatchEvent{{
			Seq: seq, At: u.Seen, Kind: "update", Ref: u.DS, Line: string(line),
		}}); err != nil {
			t.Fatal(err)
		}
	}
	add(1, day.AddDate(0, 0, -1).Add(-21*time.Minute), "2026-12-21")
	alerts, err := api.EvaluateCommitments(day, time.UTC)
	if err != nil || len(alerts) != 1 || alerts[0].Kind != "missed" {
		t.Fatalf("missed = %+v, %v", alerts, err)
	}
	if alerts, err := api.EvaluateCommitments(day.Add(time.Minute), time.UTC); err != nil || len(alerts) != 0 {
		t.Fatalf("duplicate miss = %+v, %v", alerts, err)
	}
	add(2, day.Add(2*time.Minute), "2026-12-22")
	alerts, err = api.EvaluateCommitments(day.Add(4*time.Minute), time.UTC)
	if err != nil || len(alerts) != 1 || alerts[0].Kind != "landed" {
		t.Fatalf("landed = %+v, %v", alerts, err)
	}
	if alerts, err := api.EvaluateCommitments(day.Add(5*time.Minute), time.UTC); err != nil || len(alerts) != 0 {
		t.Fatalf("duplicate landed = %+v, %v", alerts, err)
	}
}

func TestEvaluateCommitmentsUsesBusinessZone(t *testing.T) {
	api, err := NewAPI(t.TempDir(), "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	config := CommitFile{Commitments: []Commit{{ID: "orders-daily",
		DS: "sql:dw/orders", Every: Cad1d, By: "06:00", Grace: "10m", Tier: "critical"}}}
	if err := SaveConfig(filepath.Join(api.store.Dir(), "config", "commitments.json"), config); err != nil {
		t.Fatal(err)
	}
	zone := time.FixedZone("business", -5*60*60)
	yesterday := time.Date(2026, 12, 21, 6, 0, 0, 0, zone)
	u := Event{DS: "sql:dw/orders", T: yesterday, Seen: yesterday.Add(time.Minute),
		Period: "2026-12-21", Kind: EvUpdate, How: "probe.fs", Prec: "m"}
	line, err := json.Marshal(u)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := api.IngestBatch("remote-a", []WatchEvent{{
		Seq: 1, At: u.Seen, Kind: "update", Ref: u.DS, Line: string(line),
	}}); err != nil {
		t.Fatal(err)
	}
	if alerts, err := api.EvaluateCommitments(time.Date(2026, 12, 22, 6, 9, 0, 0, zone), zone); err != nil || len(alerts) != 1 || alerts[0].Kind != "at-risk" {
		t.Fatalf("before local due plus grace: %+v, %v", alerts, err)
	}
	alerts, err := api.EvaluateCommitments(time.Date(2026, 12, 22, 6, 11, 0, 0, zone).UTC(), zone)
	if err != nil || len(alerts) != 1 || alerts[0].Period != "2026-12-22" || alerts[0].Kind != "missed" {
		t.Fatalf("after local due plus grace: %+v, %v", alerts, err)
	}
}

func TestEvaluateCommitmentsTenWorkingDaysNoFalseMisses(t *testing.T) {
	api, err := NewAPI(t.TempDir(), "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	config := CommitFile{Commitments: []Commit{{ID: "orders-daily",
		DS: "sql:dw/orders", Every: Cad1d, Days: "Mon-Fri", By: "06:00",
		Grace: "10m", Tier: "critical"}}}
	if err := SaveConfig(filepath.Join(api.store.Dir(), "config", "commitments.json"), config); err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 12, 21, 6, 0, 0, 0, time.UTC)
	seq := int64(0)
	add := func(at time.Time) {
		t.Helper()
		u := Event{DS: "sql:dw/orders", T: at, Seen: at.Add(time.Minute),
			Period: at.Format("2006-01-02"), Kind: EvUpdate, How: "probe.fs", Prec: "s"}
		line, err := json.Marshal(u)
		if err != nil {
			t.Fatal(err)
		}
		seq++
		if _, err := api.IngestBatch("remote-a", []WatchEvent{{
			Seq: seq, At: u.Seen, Kind: "update", Ref: u.DS, Line: string(line),
		}}); err != nil {
			t.Fatal(err)
		}
	}
	add(day.AddDate(0, 0, -3).Add(-5 * time.Minute))
	misses := 0
	for i, working := 0, 0; working < 10; i++ {
		d := day.AddDate(0, 0, i)
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		expectedMiss := working%3 == 0
		if !expectedMiss {
			add(d.Add(-5 * time.Minute))
		}
		at := d.Add(11 * time.Minute)
		alerts, err := api.EvaluateCommitments(at, time.UTC)
		if err != nil {
			t.Fatal(err)
		}
		gotMiss := 0
		for _, alert := range alerts {
			if alert.Kind == "missed" {
				gotMiss++
				if alert.At.Sub(d.Add(10*time.Minute)) > 15*time.Minute {
					t.Fatalf("miss for %s fired too late: %s", d, alert.At)
				}
			}
		}
		if (gotMiss == 1) != expectedMiss {
			t.Fatalf("%s: expected miss %t, got %+v", d, expectedMiss, alerts)
		}
		if alerts, err := api.EvaluateCommitments(at.Add(time.Minute), time.UTC); err != nil || len(alerts) != 0 {
			t.Fatalf("%s: duplicate transition %+v, %v", d, alerts, err)
		}
		misses += gotMiss
		working++
	}
	if misses != 4 {
		t.Fatalf("ten working days yielded %d misses, want 4", misses)
	}
}
