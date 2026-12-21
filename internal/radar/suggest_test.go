package radar

import (
	"strings"
	"testing"
	"time"
)

func TestPropose(t *testing.T) {
	s, _ := openTemp(t)
	now := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	e := Edge{From: "blob:raw/orders/", To: "sql:dw/dbo.Orders", Kind: EdgeReads}
	sug, isNew, err := Propose(s, now, Suggestion{Kind: "edge", Edge: &e, Why: "observed"})
	if err != nil || !isNew || sug.State != SugPending || sug.Src != "ai" || !strings.HasPrefix(sug.ID, "sg-") {
		t.Fatalf("%+v %v %v", sug, isNew, err)
	}
	again, isNew, err := Propose(s, now.Add(time.Minute), Suggestion{Kind: "edge", Edge: &e})
	if err != nil || isNew || again.ID != sug.ID {
		t.Errorf("duplicate: %+v %v %v", again, isNew, err)
	}
	if list, _ := LoadSuggestions(s); len(list) != 1 {
		t.Errorf("list = %v", list)
	}
	// After a decision the same proposal can be made again.
	again.State = SugAccepted
	if _, err := SaveSuggestion(s, now.Add(2*time.Minute), again); err != nil {
		t.Fatal(err)
	}
	third, isNew, _ := Propose(s, now.Add(3*time.Minute), Suggestion{Kind: "edge", Edge: &e})
	if !isNew || third.ID != sug.ID {
		t.Errorf("after accept: %+v %v", third, isNew)
	}
	// A rejected proposal with the same evidence is not raised again; new
	// evidence is.
	third.State = SugRejected
	if _, err := SaveSuggestion(s, now.Add(4*time.Minute), third); err != nil {
		t.Fatal(err)
	}
	if _, isNew, _ := Propose(s, now.Add(5*time.Minute), Suggestion{Kind: "edge", Edge: &e}); isNew {
		t.Error("a rejected proposal came back with the same evidence")
	}
	if _, isNew, _ := Propose(s, now.Add(6*time.Minute), Suggestion{Kind: "edge", Edge: &e, Why: "new evidence"}); !isNew {
		t.Error("new evidence was not proposed")
	}
	if _, _, err := Propose(s, now, Suggestion{Kind: "edge"}); err == nil {
		t.Error("an empty proposal was accepted")
	}
}

func TestProposeUnknownAndMissing(t *testing.T) {
	inc := Incident{ID: "12", Day: "2026-12-21", Root: "PL_Stage/Copy_Orders", Category: "unknown"}
	sug := ProposeUnknownRule(inc)
	if sug.Kind != "rule" || !strings.Contains(string(sug.Rule), `"^Copy_Orders$"`) || !strings.Contains(sug.Why, "PL_Stage/Copy_Orders") {
		t.Errorf("%+v (%s)", sug, sug.Rule)
	}
	g := NewGraph()
	e := Edge{From: "a", To: "b", Kind: EdgeReads}
	if _, ok := ProposeMissingEdge(g, e); !ok {
		t.Error("an edge missing from the map was not proposed")
	}
	g.AddEdge(e, time.Now())
	if _, ok := ProposeMissingEdge(g, e); ok {
		t.Error("an edge already in the map was proposed")
	}
	// A person removed it: never propose it again.
	g.RemoveEdge("a", EdgeReads, "b", time.Now())
	if _, ok := ProposeMissingEdge(g, e); ok {
		t.Error("a removed edge was proposed again")
	}
	if _, ok := ProposeMissingEdge(g, Edge{From: "", To: "b", Kind: EdgeReads}); ok {
		t.Error("an edge with no source was proposed")
	}
}

func TestSuggestionStore(t *testing.T) {
	s, _ := openTemp(t)
	now := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	sug := Suggestion{ID: "s1", Kind: "edge", Edge: &Edge{From: "a", To: "b", Kind: EdgeReads},
		Why: "the notebook writes b", Src: "ai", Conf: "low", State: SugPending, At: now}
	if _, err := SaveSuggestion(s, now, sug); err != nil {
		t.Fatal(err)
	}
	sug.State = SugAccepted
	sug.At = now.Add(time.Minute)
	if _, err := SaveSuggestion(s, now.Add(time.Minute), sug); err != nil {
		t.Fatal(err)
	}
	list, err := LoadSuggestions(s)
	if err != nil || len(list) != 1 || list[0].State != SugAccepted || list[0].Edge == nil {
		t.Errorf("list = %+v, %v", list, err)
	}
}
