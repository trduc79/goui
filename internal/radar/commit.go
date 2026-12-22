package radar

import (
	"fmt"
	"strings"
	"time"
)

// Commit is one promise: "this dataset is there by this time"
// (docs/plan-radar.md 6.10). Commitments cover what someone agreed,
// separately from what history suggests (Cadence).
type Commit struct {
	ID     string   `json:"id"`
	DS     string   `json:"ds"`                // a dataset key or pattern
	Every  string   `json:"every"`             // 5m, 1h, 1d, 1w, 1M
	Days   string   `json:"days,omitempty"`    // Mon-Fri, Mon, ...
	By     string   `json:"by,omitempty"`      // HH:MM (1h also :MM)
	BDay   int      `json:"bday,omitempty"`    // monthly: business day N
	Day    int      `json:"day,omitempty"`     // monthly: calendar day
	MaxGap string   `json:"max_gap,omitempty"` // 5m: the longest allowed gap
	Period string   `json:"period,omitempty"`  // D, D-1, H-1, W-1, M, M-1
	Tier   string   `json:"tier,omitempty"`    // critical, important, watch
	Grace  string   `json:"grace,omitempty"`   // how long after by before it is missed
	Notify []string `json:"notify,omitempty"`  // alert routes (teams, not people)
	Owner  string   `json:"owner,omitempty"`
	Why    string   `json:"why,omitempty"`
	Ref    string   `json:"ref,omitempty"`
	From   string   `json:"from,omitempty"`  // YYYY-MM-DD
	Until  string   `json:"until,omitempty"` // YYYY-MM-DD
}

// CommitFile is commitments.json.
type CommitFile struct {
	Commitments []Commit `json:"commitments"`
}

// Validate checks a commitment before it is used.
func (c Commit) Validate() error {
	if c.ID == "" {
		return fmt.Errorf("a commitment needs an id")
	}
	if c.DS == "" {
		return fmt.Errorf("%s: ds is required", c.ID)
	}
	switch c.Every {
	case Cad5m, Cad1h, Cad1d, Cad1w, Cad1M:
	default:
		return fmt.Errorf("%s: every=%q is not 5m, 1h, 1d, 1w or 1M", c.ID, c.Every)
	}
	if c.By != "" && !(c.Every == Cad1h && minuteOnlyOK(c.By)) && !hhmmOK(c.By) {
		return fmt.Errorf("%s: by=%q is not a HH:MM time", c.ID, c.By)
	}
	if c.Days != "" && !validDays(c.Days) {
		return fmt.Errorf("%s: days=%q is not a weekday set", c.ID, c.Days)
	}
	switch c.Tier {
	case "", "critical", "important", "watch":
	default:
		return fmt.Errorf("%s: tier=%q is not critical, important or watch", c.ID, c.Tier)
	}
	switch c.Period {
	case "", "D", "D-1", "H-1", "W-1", "M", "M-1":
	default:
		return fmt.Errorf("%s: period=%q is not D, D-1, H-1, W-1, M or M-1", c.ID, c.Period)
	}
	if c.Grace != "" {
		d, err := time.ParseDuration(c.Grace)
		if err != nil {
			return fmt.Errorf("%s: grace=%q is not a duration (10m)", c.ID, c.Grace)
		}
		if d < 0 {
			return fmt.Errorf("%s: grace is negative", c.ID)
		}
	}
	if c.MaxGap != "" {
		if c.Every != Cad5m {
			return fmt.Errorf("%s: max_gap is only for 5m commitments", c.ID)
		}
		if _, err := time.ParseDuration(c.MaxGap); err != nil {
			return fmt.Errorf("%s: max_gap=%q is not a duration (15m)", c.ID, c.MaxGap)
		}
	}
	for _, f := range []struct{ name, v string }{{"from", c.From}, {"until", c.Until}} {
		if f.v != "" {
			if _, err := time.Parse("2006-01-02", f.v); err != nil {
				return fmt.Errorf("%s: %s=%q is not YYYY-MM-DD", c.ID, f.name, f.v)
			}
		}
	}
	if c.From != "" && c.Until != "" && c.From > c.Until {
		return fmt.Errorf("%s: from is after until", c.ID)
	}
	if c.BDay < 0 || c.BDay > 31 || c.Day < 0 || c.Day > 31 {
		return fmt.Errorf("%s: bday and day are 0..31", c.ID)
	}
	if c.BDay > 0 && c.Day > 0 {
		return fmt.Errorf("%s: give bday or day, not both", c.ID)
	}
	if c.Every == Cad1M && c.BDay == 0 && c.Day == 0 {
		return fmt.Errorf("%s: a monthly commitment needs bday or day", c.ID)
	}
	return nil
}

func hhmmOK(s string) bool {
	if len(s) != 5 {
		return false
	}
	_, err := time.Parse("15:04", s) // strict: "06:3x" is not a time
	return err == nil
}

// minuteOnlyOK is the hourly form ":20" (minute 20 of every hour).
func minuteOnlyOK(s string) bool {
	return len(s) == 3 && s[0] == ':' && s[1] >= '0' && s[1] <= '5' && s[2] >= '0' && s[2] <= '9'
}

// AppliesOn is Applies with a business calendar (nil: weekends only).
func (c Commit) AppliesOn(day time.Time, cal *Holidays) bool {
	d := day.Format("2006-01-02")
	if c.From != "" && d < c.From {
		return false
	}
	if c.Until != "" && d > c.Until {
		return false
	}
	if !dayAllowed(day.Weekday(), c.Days) {
		return false
	}
	switch c.Every {
	case Cad1w:
		if c.Days == "" && day.Weekday() != time.Monday {
			return false // a weekly promise with no day is a Monday one
		}
	case Cad1M:
		if c.BDay > 0 {
			if cal != nil {
				if !cal.IsBusinessDay(day) {
					return false
				}
				return cal.BusinessDayOfMonth(day) == c.BDay
			}
			if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
				return false
			}
			return businessDayOfMonth(day) == c.BDay
		}
		if c.Day > 0 {
			return day.Day() == c.Day
		}
		return false
	}
	return true
}

// Applies says whether the promise is for that day.
func (c Commit) Applies(day time.Time) bool { return c.AppliesOn(day, nil) }

// DueOnWith is DueOn with a business calendar.
func (c Commit) DueOnWith(day time.Time, loc *time.Location, cal *Holidays) (time.Time, bool) {
	if loc == nil {
		loc = time.UTC
	}
	if !c.AppliesOn(day.In(loc), cal) {
		return time.Time{}, false
	}
	by := c.By
	if by == "" {
		by = "06:00"
	}
	if strings.HasPrefix(by, ":") {
		by = "00" + by
	}
	return onClock(day.In(loc), by, loc), true
}

// DueOn is the due time on a day, or false when the promise is not for it.
func (c Commit) DueOn(day time.Time, loc *time.Location) (time.Time, bool) {
	return c.DueOnWith(day, loc, nil)
}

// minute is the minute past the hour a commitment is due at.
func (c Commit) minute() int {
	if minuteOnlyOK(c.By) {
		return int(c.By[1]-'0')*10 + int(c.By[2]-'0')
	}
	if hhmmOK(c.By) {
		t, _ := time.Parse("15:04", c.By)
		return t.Minute()
	}
	return 0
}

// requiredPeriod is the period that must be there now: the current one for D,
// the previous one for D-1/H-1/W-1/M-1.
func (c Commit) requiredPeriod(now time.Time, loc *time.Location) string {
	t := now.In(loc)
	switch c.Every {
	case Cad5m:
		if c.Period == "H-1" {
			t = t.Add(-time.Hour)
		}
		return periodOf(t, Cad5m)
	case Cad1h:
		if c.Period == "H-1" {
			t = t.Add(-time.Hour)
		}
		return periodOf(t, Cad1h)
	case Cad1w:
		if c.Period == "W-1" {
			t = t.AddDate(0, 0, -7)
		}
		return periodOf(t, Cad1w)
	case Cad1M:
		if c.Period == "M-1" {
			t = t.AddDate(0, -1, 0)
		}
		return periodOf(t, Cad1M)
	}
	if c.Period == "D-1" {
		t = t.AddDate(0, 0, -1)
	}
	return periodOf(t, Cad1d)
}

// dueForPeriod is when the required period is promised: the first applicable
// day at or after the period's day (for D-1, the day after the period).
func (c Commit) dueForPeriod(req string, loc *time.Location, cal *Holidays) (time.Time, bool) {
	if loc == nil {
		loc = time.UTC
	}
	var day time.Time
	switch c.Every {
	case Cad5m:
		return time.Time{}, false // max_gap decides
	case Cad1h:
		d, err := time.ParseInLocation("2006-01-02T15", req, loc)
		if err != nil {
			return time.Time{}, false
		}
		due := time.Date(d.Year(), d.Month(), d.Day(), d.Hour(), c.minute(), 0, 0, loc)
		if c.Period == "H-1" {
			due = due.Add(time.Hour)
		}
		return due, true
	case Cad1w:
		var y, w int
		if _, err := fmt.Sscanf(req, "%d-W%d", &y, &w); err != nil {
			return time.Time{}, false
		}
		day = mondayOfISOWeek(y, w, loc)
		if c.Period == "W-1" {
			day = day.AddDate(0, 0, 7)
		}
	case Cad1M:
		d, err := time.ParseInLocation("2006-01", req, loc)
		if err != nil {
			return time.Time{}, false
		}
		day = d
		if c.Period == "M-1" {
			day = day.AddDate(0, 1, 0)
		}
	default:
		d, err := time.ParseInLocation("2006-01-02", req, loc)
		if err != nil {
			return time.Time{}, false
		}
		day = d
		if c.Period == "D-1" {
			day = day.AddDate(0, 0, 1)
		}
	}
	for i := 0; i < 40; i++ { // the first applicable day (weekends, bday)
		if due, ok := c.DueOnWith(day, loc, cal); ok {
			return due, true
		}
		day = day.AddDate(0, 0, 1)
	}
	return time.Time{}, false
}

// mondayOfISOWeek is the Monday of ISO week w of year y.
func mondayOfISOWeek(y, w int, loc *time.Location) time.Time {
	jan4 := time.Date(y, 1, 4, 0, 0, 0, 0, loc)
	since := (int(jan4.Weekday()) + 6) % 7 // days since Monday
	return jan4.AddDate(0, 0, -since+7*(w-1))
}

// arrivalTime is when the newest recorded update really arrived (LastAt is
// local "YYYY-MM-DD HH:MM").
func arrivalTime(st DatasetState, loc *time.Location) (time.Time, bool) {
	if st.LastAt == "" {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation("2006-01-02 15:04", st.LastAt, loc)
	return t, err == nil
}

func arrivedAfter(st DatasetState, due time.Time, loc *time.Location) bool {
	at, ok := arrivalTime(st, loc)
	return ok && at.After(due)
}

// CheckWith is Check with a business calendar.
func (c Commit) CheckWith(now time.Time, st DatasetState, loc *time.Location, cal *Holidays) string {
	if loc == nil {
		loc = time.UTC
	}
	grace := time.Duration(0)
	if c.Grace != "" {
		grace, _ = time.ParseDuration(c.Grace)
	}
	// A 5-minute promise is a gap, not a clock time.
	if c.Every == Cad5m && c.MaxGap != "" {
		maxGap, _ := time.ParseDuration(c.MaxGap)
		last, ok := arrivalTime(st, loc)
		if !ok {
			return "at-risk"
		}
		gap := now.Sub(last)
		switch {
		case gap > maxGap+grace:
			return "missed"
		case gap > maxGap:
			return "at-risk"
		default:
			return "met"
		}
	}

	req := c.requiredPeriod(now, loc)
	if st.State == "fresh" && st.Last != "" && st.Last >= req {
		if due, ok := c.dueForPeriod(req, loc, cal); ok && arrivedAfter(st, due, loc) {
			return "met-late"
		}
		return "met"
	}
	due, hasDue := c.dueForPeriod(req, loc, cal)
	switch {
	case hasDue && !now.Before(due.Add(grace)):
		return "missed"
	case st.State == "failed" || st.State == "missing" || st.State == "late":
		return "at-risk"
	case hasDue && now.Before(due):
		return "" // waiting: nothing is wrong yet
	}
	return "at-risk"
}

// Check says how the promise stands at now, given the dataset's state:
// "" (nothing to say yet), met, met-late, at-risk or missed.
func (c Commit) Check(now time.Time, st DatasetState, loc *time.Location) string {
	return c.CheckWith(now, st, loc, nil)
}
