package radar

import (
	"testing"
	"time"
)

func TestCommitValidate(t *testing.T) {
	good := Commit{ID: "fin", DS: "sql:dw/DW/dw.FactPayments", Every: "1d", By: "06:30", Days: "Mon-Fri", Tier: "critical", Period: "D-1", Grace: "10m"}
	if err := good.Validate(); err != nil {
		t.Errorf("good = %v", err)
	}
	for _, bad := range []Commit{
		{DS: "d", Every: "1d"},
		{ID: "x", Every: "1d"},
		{ID: "x", DS: "d", Every: "2d"},
		{ID: "x", DS: "d", Every: "1d", By: "6:30"},
		{ID: "x", DS: "d", Every: "1d", Days: "Mon-Sat"},
		{ID: "x", DS: "d", Every: "1d", Tier: "urgent"},
		{ID: "x", DS: "d", Every: "1d", Period: "Y"},
		{ID: "x", DS: "d", Every: "1d", Grace: "soon"},
		{ID: "x", DS: "d", Every: "1d", From: "21/12/2026"},
		{ID: "x", DS: "d", Every: "1d", By: "06:3x"},
		{ID: "x", DS: "d", Every: "1d", Grace: "-5m"},
		{ID: "x", DS: "d", Every: "1d", From: "2026-12-21", Until: "2026-12-01"},
		{ID: "x", DS: "d", Every: "1M", BDay: 3, Day: 3},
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
	b := Commit{ID: "m", DS: "d", Every: "1M", BDay: 3}
	if b.Applies(time.Date(2026, 12, 1, 0, 0, 0, 0, loc)) {
		t.Error("1 Dec is not business day 3")
	}
	if !b.Applies(thirdBusinessDay(2026, time.December, 0, 0, loc)) {
		t.Error("the 3rd business day did not apply")
	}
}

func TestCommitCheck(t *testing.T) {
	loc := time.UTC
	c := Commit{ID: "x", DS: "d", Every: "1d", By: "06:30", Grace: "10m"}
	mon := time.Date(2026, 12, 21, 0, 0, 0, 0, loc)
	if got := c.Check(mon.Add(5*time.Hour), DatasetState{State: "fresh"}, loc); got != "met" {
		t.Errorf("early = %s", got)
	}
	if got := c.Check(mon.Add(7*time.Hour), DatasetState{State: "fresh"}, loc); got != "met-late" {
		t.Errorf("late but fresh = %s", got)
	}
	if got := c.Check(mon.Add(5*time.Hour), DatasetState{State: "failed"}, loc); got != "at-risk" {
		t.Errorf("failed before due = %s", got)
	}
	if got := c.Check(mon.Add(6*time.Hour+35*time.Minute), DatasetState{State: "late"}, loc); got != "at-risk" {
		t.Errorf("within grace = %s", got)
	}
	if got := c.Check(mon.Add(6*time.Hour+45*time.Minute), DatasetState{State: "missing"}, loc); got != "missed" {
		t.Errorf("after grace = %s", got)
	}
	if got := c.Check(mon.Add(5*time.Hour), DatasetState{State: "waiting"}, loc); got != "" {
		t.Errorf("waiting = %s", got)
	}
}
