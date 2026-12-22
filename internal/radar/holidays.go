package radar

import (
	"fmt"
	"time"
)

// Holidays is the business calendar (holidays.json, docs/plan-radar.md 6.7): the
// days the company does not work, and the weekend days it does. It is optional:
// a nil calendar is weekends only.
type Holidays struct {
	Days    []string `json:"days,omitempty"`    // YYYY-MM-DD, non-working
	Working []string `json:"working,omitempty"` // YYYY-MM-DD, working even on a weekend
	set     map[string]bool
	work    map[string]bool
}

// Prepare parses and checks the dates. LoadConfig does not validate, so the
// caller calls this after loading.
func (h *Holidays) Prepare() error {
	h.set, h.work = map[string]bool{}, map[string]bool{}
	for _, d := range h.Days {
		if _, err := time.Parse("2006-01-02", d); err != nil {
			return fmt.Errorf("holidays: %q is not YYYY-MM-DD", d)
		}
		h.set[d] = true
	}
	for _, d := range h.Working {
		if _, err := time.Parse("2006-01-02", d); err != nil {
			return fmt.Errorf("holidays: working %q is not YYYY-MM-DD", d)
		}
		h.work[d] = true
	}
	return nil
}

func (h *Holidays) ready() {
	if h != nil && h.set == nil {
		h.set, h.work = map[string]bool{}, map[string]bool{}
		for _, d := range h.Days {
			h.set[d] = true
		}
		for _, d := range h.Working {
			h.work[d] = true
		}
	}
}

// IsHoliday reports whether a day is a listed holiday.
func (h *Holidays) IsHoliday(t time.Time) bool {
	if h == nil {
		return false
	}
	h.ready()
	return h.set[t.Format("2006-01-02")]
}

// IsBusinessDay reports whether work happens on a day: a weekday that is not a
// holiday, or a listed working day.
func (h *Holidays) IsBusinessDay(t time.Time) bool {
	if h != nil {
		h.ready()
		if h.work[t.Format("2006-01-02")] {
			return true
		}
	}
	if t.Weekday() == time.Saturday || t.Weekday() == time.Sunday {
		return false
	}
	return !h.IsHoliday(t)
}

// BusinessDayOfMonth is 1 for the first business day of the month, and so on.
func (h *Holidays) BusinessDayOfMonth(t time.Time) int {
	n := 0
	for d := 1; d <= t.Day(); d++ {
		day := time.Date(t.Year(), t.Month(), d, 12, 0, 0, 0, t.Location())
		if h.IsBusinessDay(day) {
			n++
		}
	}
	return n
}

// NextBusinessDay is the first business day after t (at t's clock time).
func (h *Holidays) NextBusinessDay(t time.Time) time.Time {
	for i := 1; i <= 370; i++ {
		d := t.AddDate(0, 0, i)
		if h.IsBusinessDay(d) {
			return d
		}
	}
	return t.AddDate(0, 0, 1)
}

// PrevBusinessDay is the last business day before t.
func (h *Holidays) PrevBusinessDay(t time.Time) time.Time {
	for i := 1; i <= 370; i++ {
		d := t.AddDate(0, 0, -i)
		if h.IsBusinessDay(d) {
			return d
		}
	}
	return t.AddDate(0, 0, -1)
}
