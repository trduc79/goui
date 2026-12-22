package radar

import (
	"testing"
	"time"
)

func TestHolidays(t *testing.T) {
	loc := time.UTC
	h := &Holidays{Days: []string{"2026-12-25"}, Working: []string{"2026-12-26"}}
	if err := h.Prepare(); err != nil {
		t.Fatal(err)
	}
	fri := time.Date(2026, 12, 25, 9, 0, 0, 0, loc) // a Friday holiday
	if !h.IsHoliday(fri) || h.IsBusinessDay(fri) {
		t.Errorf("the holiday is a business day")
	}
	sat := time.Date(2026, 12, 26, 9, 0, 0, 0, loc) // a Saturday that works
	if !h.IsBusinessDay(sat) {
		t.Errorf("the working Saturday is not a business day")
	}
	mon := time.Date(2026, 12, 28, 9, 0, 0, 0, loc)
	if !h.IsBusinessDay(mon) {
		t.Errorf("a normal Monday is not a business day")
	}
	// Next skips the weekend and the holiday; prev skips back over it.
	if got := h.NextBusinessDay(time.Date(2026, 12, 24, 0, 0, 0, 0, loc)); got.Format("2006-01-02") != "2026-12-26" {
		t.Errorf("next from Thursday = %v (the working Saturday comes first)", got)
	}
	if got := h.NextBusinessDay(time.Date(2026, 12, 25, 0, 0, 0, 0, loc)); got.Format("2006-01-02") != "2026-12-26" {
		t.Errorf("next from the holiday = %v", got)
	}
	if got := h.PrevBusinessDay(mon); got.Format("2006-01-02") != "2026-12-26" {
		t.Errorf("prev from Monday = %v", got)
	}
	// Business day of month counts only the business days.
	if n := h.BusinessDayOfMonth(mon); n != 20 {
		t.Errorf("business day of 28 Dec = %d", n)
	}
	// A nil calendar is weekends only.
	var none *Holidays
	if none.IsBusinessDay(sat) || !none.IsBusinessDay(mon) {
		t.Errorf("nil calendar is wrong")
	}
	// A bad date is refused.
	if err := (&Holidays{Days: []string{"25/12/2026"}}).Prepare(); err == nil {
		t.Error("a bad date was accepted")
	}
}
