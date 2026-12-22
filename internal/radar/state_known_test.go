package radar

import (
	"testing"
	"time"
)

func TestAsKnownThen(t *testing.T) {
	loc := time.UTC
	c := Cadence{Every: Cad1d, Usual: "05:15", Late: "06:00"}
	happened := time.Date(2026, 12, 21, 5, 10, 0, 0, loc)
	known := time.Date(2026, 12, 21, 9, 0, 0, 0, loc) // the drive only delivered it at 09:00
	ev := []Event{{T: happened, Seen: known, Period: "2026-12-21"}}

	// What was true at 07:00: the data had arrived.
	if st := StateAt(ev, c, time.Date(2026, 12, 21, 7, 0, 0, 0, loc), loc); st.State != "fresh" || st.Last != "2026-12-21" {
		t.Errorf("as of T = %+v", st)
	}
	// What Radar showed at 07:00: it did not know yet.
	if st := StateAtAsKnown(ev, c, time.Date(2026, 12, 21, 7, 0, 0, 0, loc), loc); st.State == "fresh" {
		t.Errorf("as known then = %+v (it knew already)", st)
	}
	// What it showed at 09:30: now it knows, and says when it learned.
	st := StateAtAsKnown(ev, c, time.Date(2026, 12, 21, 9, 30, 0, 0, loc), loc)
	if st.State != "fresh" || st.LastAt != "2026-12-21 09:00" {
		t.Errorf("after it knew = %+v", st)
	}
	// An event with no seen time falls back to its t in both modes.
	plain := []Event{{T: happened, Period: "2026-12-21"}}
	a := StateAt(plain, c, known, loc)
	b := StateAtAsKnown(plain, c, known, loc)
	if a != b {
		t.Errorf("no seen time: %+v vs %+v", a, b)
	}
}
