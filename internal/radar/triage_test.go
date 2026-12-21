package radar

import (
	"strings"
	"testing"
	"time"
)

func TestTriageOneCauseOneIncidentAndAlert(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 21, 5, 0, 0, 0, loc) // Monday, before 06:30
	g := NewGraph()
	g.AddEdge(Edge{From: "blob:raw/orders/", To: "sql:dw/stg.Orders", Kind: EdgeReads}, now)
	g.AddEdge(Edge{From: "sql:dw/stg.Orders", To: "sql:dw/dw.FactPayments", Kind: EdgeReads}, now)
	commits := []Commit{
		{ID: "fin", DS: "sql:dw/dw.FactPayments", Every: "1d", By: "06:30", Tier: "critical"},
		{ID: "other", DS: "sql:dw/dw.Other", Every: "1d", By: "06:30"},
	}
	tg := NewTriage(&Incidents{}, commits, g)
	p := TriagePacket{Run: "#a1", At: now, Category: "lease", Sig: "abc12345", Root: "PL_Stage/Copy", Dataset: "blob:raw/orders/", Message: "lease"}

	inc, alerts := tg.Apply(p, now, loc)
	if inc.ID != "abc12345-2026-12-21" || inc.State != IncOpen || inc.Impact != 3 {
		t.Errorf("incident = %+v", inc)
	}
	if len(alerts) != 1 || alerts[0].Kind != "at-risk" || alerts[0].Commit != "fin" || alerts[0].Tier != "critical" {
		t.Fatalf("alerts = %+v", alerts)
	}
	if !strings.Contains(alerts[0].Text, "AT-RISK") || !strings.Contains(alerts[0].Text, "06:30") {
		t.Errorf("text = %q", alerts[0].Text)
	}
	// The same cause again: the incident updates, the alert does not repeat
	// (the keys are marked once they are sent).
	tg.SeedAlerts(alerts)
	inc, alerts = tg.Apply(p, now.Add(5*time.Minute), loc)
	if len(alerts) != 0 || len(inc.Members) != 1 || inc.Impact != 3 {
		t.Errorf("again: %+v %+v", inc, alerts)
	}
	// Another signature is another incident.
	inc2, _ := tg.Apply(TriagePacket{Run: "#b2", At: now, Category: "auth", Sig: "feed0001"}, now, loc)
	if inc2.ID == inc.ID || inc2.Impact != 0 {
		t.Errorf("second = %+v", inc2)
	}
	if n := len(tg.Incidents.List("")); n != 2 {
		t.Errorf("incidents = %d", n)
	}
}

func TestTriageMissedAfterTheDueTime(t *testing.T) {
	loc := time.UTC
	commits := []Commit{{ID: "fin", DS: "fact", Every: "1d", By: "06:30", Grace: "10m", Tier: "critical"}}
	tg := NewTriage(&Incidents{}, commits, nil)
	p := TriagePacket{Run: "#a1", At: time.Date(2026, 12, 21, 5, 0, 0, 0, loc), Category: "lease", Sig: "abc", Dataset: "fact"}
	// Before the due time: at-risk.
	if _, alerts := tg.Apply(p, time.Date(2026, 12, 21, 5, 0, 0, 0, loc), loc); len(alerts) != 1 || alerts[0].Kind != "at-risk" {
		t.Errorf("early = %+v", alerts)
	}
	// A fresh loop after 06:40: missed, with its own key.
	tg2 := NewTriage(&Incidents{}, commits, nil)
	if _, alerts := tg2.Apply(p, time.Date(2026, 12, 21, 6, 45, 0, 0, loc), loc); len(alerts) != 1 || alerts[0].Kind != "missed" {
		t.Errorf("late = %+v", alerts)
	}
}

func TestSaveAlerts(t *testing.T) {
	s, _ := openTemp(t)
	at := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	tg := NewTriage(&Incidents{}, nil, nil)
	alerts := []Alert{{Key: "k", Kind: "at-risk", Text: "x"}, {Key: "k2", Kind: "missed", Text: "y"}}
	if err := tg.SaveAlerts(s, at, alerts); err != nil {
		t.Fatal(err)
	}
	n := 0
	if err := s.Replay("alerts", func([]byte) error { n++; return nil }); err != nil || n != 2 {
		t.Errorf("n = %d, %v", n, err)
	}
	if !tg.Raised("k") || !tg.Raised("k2") {
		t.Error("the saved keys were not marked")
	}
}

func TestTriageRestartDoesNotReAlert(t *testing.T) {
	s, _ := openTemp(t)
	loc := time.UTC
	now := time.Date(2026, 12, 21, 5, 0, 0, 0, loc)
	commits := []Commit{{ID: "fin", DS: "fact", Every: "1d", By: "06:30", Tier: "critical"}}
	p := TriagePacket{Run: "#a1", At: now, Category: "lease", Sig: "abc", Dataset: "fact"}

	tg1, err := LoadTriage(s, &Incidents{}, commits, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, alerts := tg1.Apply(p, now, loc)
	if len(alerts) != 1 {
		t.Fatalf("alerts = %+v", alerts)
	}
	if err := tg1.SaveAlerts(s, now, alerts); err != nil {
		t.Fatal(err)
	}
	// A new process: the raised keys come back from the alert log.
	tg2, err := LoadTriage(s, &Incidents{}, commits, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, again := tg2.Apply(p, now.Add(time.Minute), loc); len(again) != 0 {
		t.Errorf("after a restart = %+v", again)
	}
}

func TestTriagePatternAndImpactUnion(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 21, 5, 0, 0, 0, loc)
	commits := []Commit{
		{ID: "a", DS: "sql:dw/dw.fin.*", Every: "1d", By: "06:30", Tier: "critical"},
		{ID: "b", DS: "other", Every: "1d", By: "06:30", Tier: "critical"},
	}
	tg := NewTriage(&Incidents{}, commits, nil)
	p := TriagePacket{Run: "#a1", At: now, Category: "lease", Sig: "s1", Dataset: "sql:dw/dw.fin.FactPayments"}
	inc, alerts := tg.Apply(p, now, loc)
	if len(alerts) != 1 || alerts[0].Commit != "a" {
		t.Fatalf("a pattern commitment did not match: %+v", alerts)
	}
	// The same incident later fails a dataset the second commitment covers:
	// the impact is the union (3 + 3), not the last packet's.
	p2 := p
	p2.Dataset, p2.Run = "other", "#a2"
	inc, alerts = tg.Apply(p2, now.Add(time.Minute), loc)
	if len(alerts) != 1 || alerts[0].Commit != "b" {
		t.Fatalf("second = %+v", alerts)
	}
	if inc.Impact != 6 {
		t.Errorf("impact = %v, want 6", inc.Impact)
	}
}
