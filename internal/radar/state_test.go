package radar

import (
	"testing"
	"time"
)

func day(y int, m time.Month, d, h, min int, loc *time.Location) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, loc)
}

func TestStateAtDaily(t *testing.T) {
	loc := time.UTC
	c := Cadence{Every: Cad1d, Usual: "05:15", Late: "06:00"}
	events := []Event{
		{T: day(2026, 12, 19, 5, 14, loc), Period: "2026-12-19"},
		{T: day(2026, 12, 20, 5, 20, loc), Period: "2026-12-20"},
	}
	// 05:00 on the 21st: the 21st is not due yet, so the period is the 20th, which arrived.
	if st := StateAt(events, c, day(2026, 12, 21, 5, 0, loc), loc); st.State != "fresh" || st.Period != "2026-12-20" || st.Last != "2026-12-20" {
		t.Errorf("before usual = %+v", st)
	}
	// 06:30: the 21st was due at 05:15, late at 06:00, and is not there.
	if st := StateAt(events, c, day(2026, 12, 21, 6, 30, loc), loc); st.State != "late" || st.Period != "2026-12-21" || st.Late != 30 {
		t.Errorf("late = %+v", st)
	}
	// The end of the day: missing.
	if st := StateAt(events, c, day(2026, 12, 21, 23, 59, loc), loc); st.State != "missing" {
		t.Errorf("missing = %+v", st)
	}
	// A fail for the current period is red...
	failed := append(append([]Event(nil), events...), Event{T: day(2026, 12, 21, 5, 13, loc), Period: "2026-12-21", Kind: EvFail})
	if st := StateAt(failed, c, day(2026, 12, 21, 6, 30, loc), loc); st.State != "failed" {
		t.Errorf("failed = %+v", st)
	}
	// ...and a later update clears it.
	ok := append(failed, Event{T: day(2026, 12, 21, 6, 40, loc), Period: "2026-12-21"})
	if st := StateAt(ok, c, day(2026, 12, 21, 7, 0, loc), loc); st.State != "fresh" {
		t.Errorf("recovered = %+v", st)
	}
	// Nothing ever arrived: waiting before the late time.
	if st := StateAt(nil, c, day(2026, 12, 21, 5, 30, loc), loc); st.State != "waiting" {
		t.Errorf("waiting = %+v", st)
	}
	// A restate of an old period does not count as today's data.
	restated := append(append([]Event(nil), events...), Event{T: day(2026, 12, 21, 6, 10, loc), Period: "2026-12-18", Kind: EvRestate})
	if st := StateAt(restated, c, day(2026, 12, 21, 6, 30, loc), loc); st.State != "late" {
		t.Errorf("restate = %+v", st)
	}
}

func TestStateAtFiveMinutes(t *testing.T) {
	loc := time.UTC
	c := Cadence{Every: Cad5m}
	base := day(2026, 12, 21, 8, 0, loc)
	ev := []Event{{T: base, Period: "2026-12-21T08:00"}}
	if st := StateAt(ev, c, base.Add(8*time.Minute), loc); st.State != "fresh" {
		t.Errorf("8 min = %+v", st)
	}
	if st := StateAt(ev, c, base.Add(10*time.Minute), loc); st.State != "late" || st.Late != 0 {
		t.Errorf("10 min = %+v", st)
	}
	if st := StateAt(ev, c, base.Add(30*time.Minute), loc); st.State != "missing" {
		t.Errorf("30 min = %+v", st)
	}
	if st := StateAt(nil, c, base, loc); st.State != "unknown" {
		t.Errorf("none = %+v", st)
	}
	// A future event is not used.
	if st := StateAt([]Event{{T: base.Add(time.Hour), Period: "2026-12-21T09:00"}}, c, base, loc); st.State != "unknown" {
		t.Errorf("future = %+v", st)
	}
}

func TestStateAtWeekendAndWeekly(t *testing.T) {
	loc := time.UTC
	daily := Cadence{Every: Cad1d, Usual: "05:15", Days: "Mon-Fri"}
	// Friday 18 Dec arrived; on Saturday 19 Dec the current period is still Friday's.
	ev := []Event{{T: day(2026, 12, 18, 5, 15, loc), Period: "2026-12-18"}}
	if st := StateAt(ev, daily, day(2026, 12, 19, 10, 0, loc), loc); st.State != "fresh" || st.Period != "2026-12-18" {
		t.Errorf("weekend = %+v", st)
	}
	// Monday 21 Dec at 06:00 is due and late (usual 05:15, late 06:00).
	if st := StateAt(ev, daily, day(2026, 12, 21, 6, 30, loc), loc); st.State != "late" || st.Period != "2026-12-21" {
		t.Errorf("monday = %+v", st)
	}

	weekly := Cadence{Every: Cad1w, Weekday: "Mon", Usual: "05:05"}
	wev := []Event{{T: day(2026, 12, 14, 5, 5, loc), Period: "2026-W51"}}
	if st := StateAt(wev, weekly, day(2026, 12, 21, 6, 0, loc), loc); st.State != "waiting" {
		t.Errorf("weekly waiting = %+v", st)
	}
	if st := StateAt(wev, weekly, day(2026, 12, 21, 8, 0, loc), loc); st.State != "late" {
		t.Errorf("weekly late = %+v", st)
	}
}

func TestStateAtMonthly(t *testing.T) {
	loc := time.UTC
	c := Cadence{Every: Cad1M, BDay: 3, Usual: "09:00", Late: "12:00"}
	// November's data arrived on its 3rd business day; on 1 Dec nothing is due yet.
	nov := thirdBusinessDay(2026, time.November, 9, 0, loc)
	ev := []Event{{T: nov, Period: nov.Format("2006-01")}}
	if st := StateAt(ev, c, day(2026, 12, 1, 10, 0, loc), loc); st.State != "fresh" || st.Period != "2026-11" {
		t.Errorf("1 Dec = %+v", st)
	}
	dec3 := thirdBusinessDay(2026, time.December, 9, 0, loc) // Thursday 3 Dec
	if st := StateAt(ev, c, dec3.Add(4*time.Hour), loc); st.State != "late" || st.Period != "2026-12" {
		t.Errorf("after 12:00 = %+v", st)
	}
}
