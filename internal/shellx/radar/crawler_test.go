package radar

import (
	"testing"
	"time"
)

func TestCrawlerShortCircuitsAndBudgets(t *testing.T) {
	loc := time.UTC
	t0 := time.Date(2026, 12, 21, 4, 0, 0, 0, loc)
	c := NewCrawler([]CrawlItem{
		{Key: "hot", Cadence: Cadence{Every: Cad1d}, Priority: 5},
		{Key: "cold", Cadence: Cadence{Every: Cad1d}, Priority: 1},
		{Key: "five", Cadence: Cadence{Every: Cad5m}, Priority: 3},
	}, t0, loc, 2)
	// The budget keeps the two highest priorities.
	got := c.Tick(t0)
	if len(got) != 2 || got[0].Key != "hot" || got[1].Key != "five" {
		t.Fatalf("first tick = %v", got)
	}
	// Ten minutes later the same two are due again.
	if got := c.Tick(t0.Add(10 * time.Minute)); len(got) != 2 || got[0].Key != "hot" {
		t.Errorf("second tick = %v", got)
	}
	// An update short-circuits "hot" to the 2h sweep and frees its slot.
	c.Seen("hot", t0.Add(10*time.Minute))
	if st, _ := c.State("hot"); !st.Arrived {
		t.Error("hot did not arrive")
	}
	if got := c.Tick(t0.Add(10 * time.Minute)); len(got) != 1 || got[0].Key != "cold" {
		t.Errorf("after seen = %v", got)
	}
	if st, _ := c.State("hot"); st.Checks != 2 {
		t.Errorf("hot was checked %d times, want 2", st.Checks)
	}
	// Overdue keeps checking, more slowly.
	c.Overdue("cold", t0.Add(10*time.Minute))
	if st, _ := c.State("cold"); !st.Overdue {
		t.Error("cold is not overdue")
	}
	// A new window reopens "hot".
	c.Window("hot", t0.Add(24*time.Hour))
	if st, _ := c.State("hot"); st.Arrived || st.Overdue {
		t.Error("the window did not reopen")
	}
	if got := c.Tick(t0.Add(24 * time.Hour)); len(got) == 0 || got[0].Key != "hot" {
		t.Errorf("the reopened window = %v", got)
	}
}
