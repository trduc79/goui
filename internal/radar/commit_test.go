package radar

import (
	"testing"
	"time"
)

func TestCommitValidate(t *testing.T) {
	for _, good := range []Commit{
		{ID: "fin", DS: "sql:dw/DW/dw.FactPayments", Every: "1d", By: "06:30", Days: "Mon-Fri", Tier: "critical", Period: "D-1", Grace: "10m"},
		{ID: "m", DS: "d", Every: "1M", BDay: 3, By: "09:00"},
		{ID: "h", DS: "d", Every: "1h", By: ":20"},
		{ID: "r", DS: "d", Every: "5m", MaxGap: "15m"},
	} {
		if err := good.Validate(); err != nil {
			t.Errorf("%s: %v", good.ID, err)
		}
	}
	for _, bad := range []Commit{
		{DS: "d", Every: "1d"},
		{ID: "x", Every: "1d"},
		{ID: "x", DS: "d", Every: "2d"},
		{ID: "x", DS: "d", Every: "1d", By: "6:30"},
		{ID: "x", DS: "d", Every: "1d", By: "06:3x"},
		{ID: "x", DS: "d", Every: "1h", By: ":2x"},
		{ID: "x", DS: "d", Every: "1d", Days: "Mon-Sat"},
		{ID: "x", DS: "d", Every: "1d", Tier: "urgent"},
		{ID: "x", DS: "d", Every: "1d", Period: "Y"},
		{ID: "x", DS: "d", Every: "1d", Grace: "soon"},
		{ID: "x", DS: "d", Every: "1d", Grace: "-5m"},
		{ID: "x", DS: "d", Every: "1d", From: "21/12/2026"},
		{ID: "x", DS: "d", Every: "1d", From: "2026-12-21", Until: "2026-12-01"},
		{ID: "x", DS: "d", Every: "1M", BDay: 3, Day: 3},
		{ID: "x", DS: "d", Every: "1M"},                // needs bday or day
		{ID: "x", DS: "d", Every: "1d", MaxGap: "15m"}, // only for 5m
		{ID: "x", DS: "d", Every: "5m", MaxGap: "soon"},
	} {
		if err := bad.Validate(); err == nil {
			t.Errorf("accepted: %+v", bad)
		}
	}
}

func TestCommitAppliesAndDue(t *testing.T) {
	loc := time.UTC
	c := Commit{ID: "x", DS: "d", Every: "1d", By: "06:30", Days: "Mon-Fri"}
	sat := time.Date(2026, 12, 19, 12, 0, 0, 0, loc)
	if _, ok := c.DueOn(sat, loc); ok {
		t.Error("a weekend day is due")
	}
	mon := time.Date(2026, 12, 21, 12, 0, 0, 0, loc)
	due, ok := c.DueOn(mon, loc)
	if !ok || due.Hour() != 6 || due.Minute() != 30 {
		t.Errorf("due = %v %v", due, ok)
	}
	// A weekly promise with no day is a Monday one.
	w := Commit{ID: "w", DS: "d", Every: "1w", By: "05:05"}
	if w.Applies(time.Date(2026, 12, 22, 0, 0, 0, 0, loc)) {
		t.Error("weekly applied on a Tuesday")
	}
	if !w.Applies(mon) {
		t.Error("weekly did not apply on Monday")
	}
	// Monthly follows its business day.
	b := Commit{ID: "m", DS: "d", Every: "1M", BDay: 3}
	if b.Applies(time.Date(2026, 12, 1, 0, 0, 0, 0, loc)) {
		t.Error("1 Dec is not business day 3")
	}
	if !b.Applies(thirdBusinessDay(2026, time.December, 0, 0, loc)) {
		t.Error("the 3rd business day did not apply")
	}
}

func TestCommitPeriod(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 21, 7, 0, 0, 0, loc)
	c := Commit{ID: "x", DS: "d", Every: "1d", By: "06:30", Period: "D-1"}
	if req := c.requiredPeriod(now, loc); req != "2026-12-20" {
		t.Errorf("required = %s", req)
	}
	// Fresh data for the 19th does not satisfy the 20th promise.
	if got := c.Check(now, DatasetState{State: "fresh", Last: "2026-12-19", LastAt: "2026-12-20 05:00"}, loc); got != "missed" {
		t.Errorf("stale period = %s", got)
	}
	// The 20th arrived at 05:14, due on the 21st at 06:30: met.
	if got := c.Check(now, DatasetState{State: "fresh", Last: "2026-12-20", LastAt: "2026-12-21 05:14"}, loc); got != "met" {
		t.Errorf("on time = %s", got)
	}
	// The same data arriving at 07:10 is met late.
	if got := c.Check(now.Add(time.Hour), DatasetState{State: "fresh", Last: "2026-12-20", LastAt: "2026-12-21 07:10"}, loc); got != "met-late" {
		t.Errorf("late arrival = %s", got)
	}
}

func TestCommitHolidays(t *testing.T) {
	loc := time.UTC
	cal := &Holidays{Days: []string{"2026-12-03"}}
	if err := cal.Prepare(); err != nil {
		t.Fatal(err)
	}
	c := Commit{ID: "m", DS: "d", Every: "1M", BDay: 3, By: "09:00"}
	dec3 := time.Date(2026, 12, 3, 12, 0, 0, 0, loc)
	dec2 := time.Date(2026, 12, 2, 12, 0, 0, 0, loc)
	dec4 := time.Date(2026, 12, 4, 12, 0, 0, 0, loc)
	// 3 Dec 2026 is the 3rd business day of the month; it is a holiday in cal.
	if !c.AppliesOn(dec3, nil) {
		t.Error("3 Dec should be business day 3 without a calendar")
	}
	if c.AppliesOn(dec3, cal) {
		t.Error("3 Dec is a holiday")
	}
	if !c.AppliesOn(dec4, cal) {
		t.Error("4 Dec should be business day 3 with the holiday")
	}
	// The due time shifts with the calendar.
	if _, ok := c.DueOnWith(dec3, loc, cal); ok {
		t.Error("a holiday is due")
	}
	if due, ok := c.DueOnWith(dec4, loc, cal); !ok || due.Hour() != 9 {
		t.Errorf("4 Dec due = %v %v", due, ok)
	}
	// The triage loop uses its calendar for the at-risk/missed decision.
	tg := NewTriage(&Incidents{}, []Commit{{ID: "m", DS: "d", Every: "1M", BDay: 3, By: "09:00", Tier: "critical"}}, nil)
	tg.Calendar = cal
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, loc)
	if _, alerts := tg.Apply(TriagePacket{Run: "#a", At: now, Sig: "h1", Dataset: "d"}, now, loc); len(alerts) != 0 {
		t.Errorf("a holiday should not alert: %+v", alerts)
	}
	// The day itself must be a business day: a holiday after the Nth one must
	// not count as that Nth one.
	c2 := Commit{ID: "m2", DS: "d", Every: "1M", BDay: 2, By: "09:00"}
	if c2.AppliesOn(dec3, cal) {
		t.Error("the holiday counted as business day 2")
	}
	if !c2.AppliesOn(dec2, cal) {
		t.Error("2 Dec should be business day 2")
	}
	// A miss is still raised on a later day that does not match the promise.
	tg2 := NewTriage(&Incidents{}, []Commit{{ID: "m", DS: "d", Every: "1M", BDay: 3, By: "09:00", Tier: "critical"}}, nil)
	inc, alerts := tg2.Apply(TriagePacket{Run: "#b", At: time.Date(2026, 12, 4, 10, 0, 0, 0, loc), Sig: "h2", Dataset: "d"}, time.Date(2026, 12, 4, 10, 0, 0, 0, loc), loc)
	if len(alerts) != 1 || alerts[0].Kind != "missed" || inc.Impact == 0 {
		t.Errorf("the miss on a later day: %+v %+v", alerts, inc)
	}
}

func TestCommitCheck(t *testing.T) {
	loc := time.UTC
	c := Commit{ID: "x", DS: "d", Every: "1d", By: "06:30", Grace: "10m"}
	mon := time.Date(2026, 12, 21, 0, 0, 0, 0, loc)
	fresh := func(hhmm string) DatasetState {
		return DatasetState{State: "fresh", Last: "2026-12-21", LastAt: "2026-12-21 " + hhmm}
	}
	if got := c.Check(mon.Add(5*time.Hour), fresh("05:00"), loc); got != "met" {
		t.Errorf("early = %s", got)
	}
	if got := c.Check(mon.Add(7*time.Hour), fresh("07:10"), loc); got != "met-late" {
		t.Errorf("late but fresh = %s", got)
	}
	if got := c.Check(mon.Add(5*time.Hour), DatasetState{State: "failed", Last: "2026-12-20"}, loc); got != "at-risk" {
		t.Errorf("failed before due = %s", got)
	}
	if got := c.Check(mon.Add(6*time.Hour+35*time.Minute), DatasetState{State: "late", Last: "2026-12-20"}, loc); got != "at-risk" {
		t.Errorf("within grace = %s", got)
	}
	if got := c.Check(mon.Add(6*time.Hour+45*time.Minute), DatasetState{State: "missing", Last: "2026-12-20"}, loc); got != "missed" {
		t.Errorf("after grace = %s", got)
	}
	if got := c.Check(mon.Add(5*time.Hour), DatasetState{State: "waiting"}, loc); got != "" {
		t.Errorf("waiting = %s", got)
	}
	// A due just after midnight is still judged later in the morning.
	n := Commit{ID: "n", DS: "d", Every: "1d", By: "00:30"}
	if got := n.Check(mon.Add(5*time.Hour), DatasetState{State: "late", Last: "2026-12-20"}, loc); got != "missed" {
		t.Errorf("after midnight = %s", got)
	}
}

func TestCommitHourlyAndFiveMinutes(t *testing.T) {
	loc := time.UTC
	h := Commit{ID: "h", DS: "d", Every: "1h", By: ":20"}
	now := time.Date(2026, 12, 21, 5, 25, 0, 0, loc)
	due, ok := h.dueForPeriod(h.requiredPeriod(now, loc), loc, nil)
	if !ok || due.Hour() != 5 || due.Minute() != 20 {
		t.Errorf("hourly due = %v %v", due, ok)
	}
	st := DatasetState{State: "fresh", Last: periodOf(now, Cad1h), LastAt: "2026-12-21 05:10"}
	if got := h.Check(now, st, loc); got != "met" {
		t.Errorf("hourly = %s", got)
	}

	f := Commit{ID: "f", DS: "d", Every: "5m", MaxGap: "15m", Grace: "10m"}
	st = DatasetState{State: "fresh", LastAt: now.Add(-10 * time.Minute).Format("2006-01-02 15:04")}
	if got := f.Check(now, st, loc); got != "met" {
		t.Errorf("10m gap = %s", got)
	}
	st.LastAt = now.Add(-20 * time.Minute).Format("2006-01-02 15:04")
	if got := f.Check(now, st, loc); got != "at-risk" {
		t.Errorf("20m gap = %s", got)
	}
	st.LastAt = now.Add(-40 * time.Minute).Format("2006-01-02 15:04")
	if got := f.Check(now, st, loc); got != "missed" {
		t.Errorf("40m gap = %s", got)
	}
}
