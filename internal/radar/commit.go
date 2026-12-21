package radar

import (
	"fmt"
	"time"
)

// Commit is one promise: "this dataset is there by this time"
// (docs/plan-radar.md 6.10). Commitments cover what someone agreed,
// separately from what history suggests (Cadence).
type Commit struct {
	ID     string   `json:"id"`
	DS     string   `json:"ds"`               // a dataset key or pattern
	Every  string   `json:"every"`            // 5m, 1h, 1d, 1w, 1M
	Days   string   `json:"days,omitempty"`   // Mon-Fri, Mon, ...
	By     string   `json:"by,omitempty"`     // HH:MM
	BDay   int      `json:"bday,omitempty"`   // monthly: business day N
	Day    int      `json:"day,omitempty"`    // monthly: calendar day
	MaxGap string   `json:"max_gap,omitempty"` // 5m: the longest allowed gap
	Period string   `json:"period,omitempty"` // D, D-1, H-1, W-1, M, M-1
	Tier   string   `json:"tier,omitempty"`   // critical, important, watch
	Grace  string   `json:"grace,omitempty"`  // how long after by before it is missed
	Notify []string `json:"notify,omitempty"` // alert routes (teams, not people)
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
	if c.By != "" && !hhmmOK(c.By) {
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
	if c.From != "" && c.Until != "" && c.From > c.Until {
		return fmt.Errorf("%s: from is after until", c.ID)
	}
	if c.BDay > 0 && c.Day > 0 {
		return fmt.Errorf("%s: give bday or day, not both", c.ID)
	}
	for _, f := range []struct{ name, v string }{{"from", c.From}, {"until", c.Until}} {
		if f.v != "" {
			if _, err := time.Parse("2006-01-02", f.v); err != nil {
				return fmt.Errorf("%s: %s=%q is not YYYY-MM-DD", c.ID, f.name, f.v)
			}
		}
	}
	if c.BDay < 0 || c.BDay > 31 || c.Day < 0 || c.Day > 31 {
		return fmt.Errorf("%s: bday and day are 0..31", c.ID)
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

// Applies says whether the promise is for that day: its date range, its
// weekdays, and its business or calendar day.
func (c Commit) Applies(day time.Time) bool {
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
	if c.BDay > 0 && businessDayOfMonth(day) != c.BDay {
		return false
	}
	if c.Day > 0 && day.Day() != c.Day {
		return false
	}
	return true
}

// DueOn is the due time on a day, or false when the promise is not for it.
func (c Commit) DueOn(day time.Time, loc *time.Location) (time.Time, bool) {
	if loc == nil {
		loc = time.UTC
	}
	if !c.Applies(day.In(loc)) {
		return time.Time{}, false
	}
	by := c.By
	if by == "" {
		by = "06:00"
	}
	return onClock(day.In(loc), by, loc), true
}

// Check says how the promise stands at now, given the dataset's state:
// "" (not due yet / nothing to say), met, met-late, at-risk or missed.
func (c Commit) Check(now time.Time, st DatasetState, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	due, ok := c.DueOn(now.In(loc), loc)
	if !ok {
		return ""
	}
	grace := time.Duration(0)
	if c.Grace != "" {
		grace, _ = time.ParseDuration(c.Grace)
	}
	if st.State == "fresh" {
		if now.After(due) {
			return "met-late"
		}
		return "met"
	}
	if now.Before(due) {
		switch st.State {
		case "failed", "missing", "late":
			return "at-risk"
		}
		return ""
	}
	if now.Before(due.Add(grace)) {
		return "at-risk"
	}
	return "missed"
}
