package radar

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Cadence is how often a dataset changes, learned from its update history or
// set by a person (docs/plan-radar.md 6.7). Everything is in the business time
// zone for the clock fields; the observations are UTC instants.
type Cadence struct {
	Every        string  `json:"every"` // 5m, 1h, 1d, 1w, 1M or irregular
	Usual        string  `json:"usual,omitempty"`
	P90          string  `json:"p90,omitempty"`
	Late         string  `json:"late,omitempty"`
	Days         string  `json:"days,omitempty"` // daily: Mon-Fri / Mon-Sun
	Weekday      string  `json:"day,omitempty"`  // weekly: the expected weekday
	MonthDay     int     `json:"month_day,omitempty"`
	BDay         int     `json:"bday,omitempty"`          // monthly: business day N
	LateAfter    int     `json:"late_after,omitempty"`    // 5m: intervals
	MissingAfter int     `json:"missing_after,omitempty"` // 5m: intervals
	Confidence   float64 `json:"confidence"`
	N            int     `json:"n"`
}

// The cadences.
const (
	Cad5m        = "5m"
	Cad1h        = "1h"
	Cad1d        = "1d"
	Cad1w        = "1w"
	Cad1M        = "1M"
	CadIrregular = "irregular"
)

// lateMargin is how long after the usual time a daily or weekly update may be
// before it is called late (the plan lets a p90 and an allowance decide later).
const lateMargin = 45 * time.Minute

// minPeriods is the history below which nothing is promised (cold start).
const minPeriods = 10

var everyValues = map[string]bool{Cad5m: true, Cad1h: true, Cad1d: true, Cad1w: true, Cad1M: true, CadIrregular: true}

// Infer learns a cadence from update times. Fewer than two times is irregular.
func Infer(times []time.Time, loc *time.Location) Cadence {
	if loc == nil {
		loc = time.UTC
	}
	c := Cadence{Every: CadIrregular, N: len(times)}
	if len(times) < 2 {
		return c
	}
	ts := append([]time.Time(nil), times...)
	sort.Slice(ts, func(i, j int) bool { return ts[i].Before(ts[j]) })
	var gaps []time.Duration
	for i := 1; i < len(ts); i++ {
		if d := ts[i].Sub(ts[i-1]); d > 0 {
			gaps = append(gaps, d)
		}
	}
	if len(gaps) == 0 {
		return c
	}
	sort.Slice(gaps, func(i, j int) bool { return gaps[i] < gaps[j] })
	med, p90 := gaps[len(gaps)/2], gaps[len(gaps)*9/10]
	switch {
	case med <= 15*time.Minute:
		c.Every, c.LateAfter, c.MissingAfter = Cad5m, 2, 6
	case med <= 3*time.Hour:
		c.Every = Cad1h
	case med <= 36*time.Hour:
		c.Every = Cad1d
	case med <= 10*24*time.Hour:
		c.Every = Cad1w
	case med <= 45*24*time.Hour:
		c.Every = Cad1M
	default:
		return c
	}

	var mins []int
	for _, t := range ts {
		l := t.In(loc)
		mins = append(mins, l.Hour()*60+l.Minute())
	}
	sort.Ints(mins)
	c.Usual = clock(mins[len(mins)/2])
	c.P90 = clock(mins[len(mins)*9/10])
	switch c.Every {
	case Cad1d:
		c.Days = seenDays(ts, loc)
		c.Late = addMinutes(c.P90, int(lateMargin.Minutes()))
	case Cad1w:
		c.Weekday = mostWeekday(ts, loc)
		c.Days = c.Weekday
		c.Late = addMinutes(c.P90, 90)
	case Cad1M:
		c.MonthDay, c.BDay = mostMonthDay(ts, loc)
		c.Late = addMinutes(c.P90, 180)
	case Cad1h:
		// For hourly data the time of day means nothing; the minute past the
		// hour is what repeats.
		for i, m := range mins {
			mins[i] = m % 60
		}
		sort.Ints(mins)
		c.Usual = clock(mins[len(mins)/2])
		c.P90 = clock(mins[len(mins)*9/10])
	case Cad5m:
		c.Usual, c.P90 = "", ""
	}
	c.Confidence = confidence(len(ts), med, p90)
	return c
}

func clock(minutes int) string {
	minutes %= 24 * 60
	return fmt.Sprintf("%02d:%02d", minutes/60, minutes%60)
}

func addMinutes(hhmm string, n int) string {
	var h, m int
	if _, err := fmt.Sscanf(hhmm, "%d:%d", &h, &m); err != nil {
		return ""
	}
	return clock(h*60 + m + n)
}

// seenDays summarizes which weekdays a daily series arrives on.
func seenDays(ts []time.Time, loc *time.Location) string {
	count := [7]int{}
	span := ts[len(ts)-1].Sub(ts[0])
	for _, t := range ts {
		count[int(t.In(loc).Weekday())]++
	}
	weekend := count[0] + count[6]
	weekdays := 0
	for d := 1; d <= 5; d++ {
		if count[d] > 0 {
			weekdays++
		}
	}
	switch {
	case weekend == 0 && weekdays >= 3 && span >= 14*24*time.Hour:
		return "Mon-Fri"
	default:
		return "Mon-Sun"
	}
}

func mostWeekday(ts []time.Time, loc *time.Location) string {
	count := [7]int{}
	for _, t := range ts {
		count[int(t.In(loc).Weekday())]++
	}
	best := 0
	for d := 1; d < 7; d++ {
		if count[d] > count[best] {
			best = d
		}
	}
	return time.Weekday(best).String()[:3]
}

// mostMonthDay returns the most common calendar day and business day of month.
func mostMonthDay(ts []time.Time, loc *time.Location) (day, bday int) {
	days, bdays := map[int]int{}, map[int]int{}
	for _, t := range ts {
		l := t.In(loc)
		days[l.Day()]++
		bdays[businessDayOfMonth(l)]++
	}
	return most(days), most(bdays)
}

func most(m map[int]int) int {
	best, n := 0, -1
	for k, v := range m {
		if v > n || (v == n && k < best) {
			best, n = k, v
		}
	}
	return best
}

// businessDayOfMonth is 1 for the first Monday-Friday of the month, and so on.
// Holidays are not in this count (the calendar file is a later step).
func businessDayOfMonth(t time.Time) int {
	n := 0
	for d := 1; d <= t.Day(); d++ {
		wd := time.Date(t.Year(), t.Month(), d, 12, 0, 0, 0, t.Location()).Weekday()
		if wd != time.Saturday && wd != time.Sunday {
			n++
		}
	}
	return n
}

// confidence says how much the history supports the cadence: more periods and
// tighter gaps mean more.
func confidence(n int, med, p90 time.Duration) float64 {
	count := float64(n) / float64(n+5)
	reg := 1.0
	if med > 0 {
		reg = 1 - float64(p90-med)/(2*float64(med))
		if reg < 0 {
			reg = 0
		}
	}
	return math.Round((0.6*count+0.4*reg)*100) / 100
}

// Ready says whether there is enough history for warnings (cold start).
func (c Cadence) Ready() bool { return c.N >= minPeriods }

// CadenceRule is one entry of overrides.json: a person's word over the inference.
type CadenceRule struct {
	Every        string `json:"every,omitempty"`
	Usual        string `json:"usual,omitempty"`
	Late         string `json:"late,omitempty"`
	Days         string `json:"days,omitempty"`
	Day          string `json:"day,omitempty"`
	BDay         int    `json:"bday,omitempty"`
	LateAfter    int    `json:"late_after,omitempty"`
	MissingAfter int    `json:"missing_after,omitempty"`
}

// Validate checks a rule before it is used.
func (r CadenceRule) Validate() error {
	if r.Every != "" && !everyValues[r.Every] {
		return fmt.Errorf("every=%q is not one of 5m, 1h, 1d, 1w, 1M, irregular", r.Every)
	}
	for _, f := range []struct{ name, v string }{{"usual", r.Usual}, {"late", r.Late}} {
		if f.v == "" {
			continue
		}
		var h, m int
		if _, err := fmt.Sscanf(f.v, "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 || len(f.v) != 5 {
			return fmt.Errorf("%s=%q is not a HH:MM time", f.name, f.v)
		}
	}
	if r.Days != "" && !validDays(r.Days) {
		return fmt.Errorf("days=%q: use Mon-Sun, Mon-Fri or comma-separated weekdays", r.Days)
	}
	if r.Day != "" && !validWeekday(r.Day) {
		return fmt.Errorf("day=%q is not a weekday (Mon..Sun)", r.Day)
	}
	if r.BDay < 0 || r.BDay > 31 || r.LateAfter < 0 || r.MissingAfter < 0 {
		return fmt.Errorf("bday, late_after and missing_after must be 0..31")
	}
	return nil
}

func validWeekday(s string) bool {
	for d := time.Sunday; d <= time.Saturday; d++ {
		if strings.EqualFold(s, d.String()[:3]) {
			return true
		}
	}
	return false
}

func validDays(s string) bool {
	if strings.EqualFold(s, "Mon-Sun") || strings.EqualFold(s, "Mon-Fri") {
		return true
	}
	for _, p := range strings.Split(s, ",") {
		if !validWeekday(strings.TrimSpace(p)) {
			return false
		}
	}
	return true
}

// Apply puts a rule over an inferred cadence. Every field the rule sets wins;
// confidence becomes 1 because a person decided it.
func (r CadenceRule) Apply(c Cadence) Cadence {
	if r.Every != "" {
		c.Every = r.Every
	}
	if r.Usual != "" {
		c.Usual = r.Usual
	}
	if r.Late != "" {
		c.Late = r.Late
	}
	if r.Days != "" {
		c.Days = r.Days
	}
	if r.Day != "" {
		c.Weekday = r.Day
	}
	if r.BDay > 0 {
		c.BDay = r.BDay
	}
	if r.LateAfter > 0 {
		c.LateAfter = r.LateAfter
	}
	if r.MissingAfter > 0 {
		c.MissingAfter = r.MissingAfter
	}
	c.Confidence = 1
	return c
}

// Overrides is the "cadence" part of overrides.json: one rule per dataset.
type Overrides struct {
	Cadence map[string]CadenceRule `json:"cadence"`
}

// For returns the rule for a dataset key, if any.
func (o *Overrides) For(ds string) *CadenceRule {
	if o == nil || o.Cadence == nil {
		return nil
	}
	if r, ok := o.Cadence[ds]; ok {
		return &r
	}
	return nil
}

// Validate checks every rule.
func (o *Overrides) Validate() error {
	for name, r := range o.Cadence {
		if err := r.Validate(); err != nil {
			return fmt.Errorf("cadence %q: %w", name, err)
		}
	}
	return nil
}
