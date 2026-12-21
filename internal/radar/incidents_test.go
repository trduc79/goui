package radar

import (
	"testing"
	"time"
)

func TestIncidentStore(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	in := &Incidents{}
	in.Put(Incident{ID: "12", Day: "2026-12-21", Sig: "aa", Category: "copy.sink.dup", State: IncOpen, First: now, Last: now})
	if _, err := SaveIncident(s, now, in.List("")[0]); err != nil {
		t.Fatal(err)
	}
	cur, _ := in.Get("12")
	acked, err := Transition(cur, "ack", "duc", "on it", "", now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SaveIncident(s, now.Add(time.Minute), acked); err != nil {
		t.Fatal(err)
	}
	noted, err := Transition(acked, "note", "duc", "found the dup batch", "", now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SaveIncident(s, now.Add(2*time.Minute), noted); err != nil {
		t.Fatal(err)
	}
	resolved, err := Transition(noted, "resolve", "duc", "deduped and reran", "DATA-1234", now.Add(3*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SaveIncident(s, now.Add(3*time.Minute), resolved); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	back, err := LoadIncidents(s2)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := back.Get("12")
	if !ok || got.State != IncResolved || got.Jira != "DATA-1234" || len(got.Notes) != 3 {
		t.Fatalf("got = %+v", got)
	}
	if got.Notes[0].Kind != "ack" || got.Notes[2].Kind != "resolve" || got.Notes[2].Text != "deduped and reran" {
		t.Errorf("notes = %+v", got.Notes)
	}
	if day := back.List("2026-12-21"); len(day) != 1 || day[0].ID != "12" {
		t.Errorf("list = %v", day)
	}
	if day := back.List("2026-12-20"); len(day) != 0 {
		t.Errorf("another day = %v", day)
	}
	// A note on a resolved incident is refused for ack, and an unknown op.
	if _, err := Transition(got, "ack", "x", "", "", now); err == nil {
		t.Error("ack after resolve was accepted")
	}
	if _, err := Transition(got, "close", "x", "", "", now); err == nil {
		t.Error("an unknown op was accepted")
	}
}
