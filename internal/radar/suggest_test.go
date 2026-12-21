package radar

import (
	"testing"
	"time"
)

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
