package radar

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// The state of a dataset at a time T (docs/plan-radar.md 6.8): using only the
// update events at or before T, and the expectations valid at T, say whether the
// data is fresh, waiting, late, missing or failed.
//
//	cur  the newest period whose usual time is before T
//	last the newest update or restate with t <= T
//	fresh     last.period >= cur
//	waiting   cur is due but not there, before its late time
//	late      past the late time, not there
//	failed    the writer has a fail for cur at or before T
//	missing   past the missing time
//
// Running (a writer in progress) needs the run history and is not decided here.

// Kinds of update-log events.
const (
	EvUpdate  = "update"
	EvRestate = "restate"
	EvFail    = "fail"
	EvSkip    = "skip"
)

// Event is one update-log record (6.6), the fields the state engine needs.
type Event struct {
	DS     string    `json:"ds,omitempty"`   // the dataset it is about
	T      time.Time `json:"t"`              // event time: when the data was there
	Seen   time.Time `json:"seen,omitempty"` // observation time: when Radar knew
	Period string    `json:"period"`
	Kind   string    `json:"kind,omitempty"` // update (default), restate, fail, skip
	Rows   int64     `json:"rows,omitempty"` // volume, when the source gives it
	How    string    `json:"how,omitempty"`  // the source of the observation
	Prec   string    `json:"prec,omitempty"` // s, m or d
	Probe  string    `json:"probe,omitempty"`
	Proof  string    `json:"proof,omitempty"` // opaque observation fingerprint, not a path
	N      int64     `json:"n,omitempty"`     // source count, when approved
}

// DatasetState is one dataset at one time.
type DatasetState struct {
	Period string `json:"period,omitempty"` // the period that should be there
	Last   string `json:"last,omitempty"`   // the newest period that arrived
	LastAt string `json:"last_at,omitempty"`
	State  string `json:"state"` // fresh, waiting, late, missing, failed, unknown
	Late   int    `json:"late_min,omitempty"`
}

func (e Event) kind() string {
	if e.Kind == "" {
		return EvUpdate
	}
	return e.Kind
}

// StateAt decides one dataset's state at now. loc is the business time zone.
func StateAt(events []Event, c Cadence, now time.Time, loc *time.Location) DatasetState {
	if loc == nil {
		loc = time.UTC
	}
	ev := append([]Event(nil), events...)
	sort.Slice(ev, func(i, j int) bool {
		if !ev[i].T.Equal(ev[j].T) {
			return ev[i].T.Before(ev[j].T)
		}
		return ev[i].Period < ev[j].Period
	})
	var last *Event
	for i := range ev {
		if ev[i].T.After(now) {
			break
		}
		if k := ev[i].kind(); k == EvUpdate || k == EvRestate {
			last = &ev[i]
		}
	}
	out := DatasetState{}
	if last != nil {
		out.Last, out.LastAt = last.Period, last.T.In(loc).Format("2006-01-02 15:04")
	}

	switch c.Every {
	case Cad5m, Cad1h:
		if last == nil {
			out.State = "unknown"
			return out
		}
		every := 5 * time.Minute
		lateAfter, missingAfter := c.LateAfter, c.MissingAfter
		if c.Every == Cad1h {
			every = time.Hour
			if lateAfter == 0 {
				lateAfter = 2
			}
			if missingAfter == 0 {
				missingAfter = 3
			}
		} else {
			if lateAfter == 0 {
				lateAfter = 2
			}
			if missingAfter == 0 {
				missingAfter = 6
			}
		}
		if newerFail(ev, now, last.Period) {
			out.State = "failed"
			return out
		}
		since := now.Sub(last.T)
		switch {
		case since >= time.Duration(missingAfter)*every:
			out.State = "missing"
		case since >= time.Duration(lateAfter)*every:
			out.State = "late"
			out.Late = int(since.Minutes()) - lateAfter*int(every.Minutes())
		default:
			out.State = "fresh"
		}
		return out
	}

	d, ok := currentScheduled(now, c, loc)
	if !ok {
		out.State = "unknown"
		return out
	}
	cur := periodOf(d, c.Every)
	out.Period = cur
	if last != nil && last.Period >= cur {
		out.State = "fresh"
		return out
	}
	if newerFail(ev, now, cur) {
		out.State = "failed"
		return out
	}
	late := lateOf(d, c, loc)
	missing := missingOf(d, c, loc)
	switch {
	case !missing.IsZero() && !now.Before(missing):
		out.State = "missing"
		out.Late = int(now.Sub(late).Minutes())
	case now.Before(late):
		out.State = "waiting"
	default:
		out.State = "late"
		out.Late = int(now.Sub(late).Minutes())
	}
	return out
}

// periodOf names a period the way the plan's update log does.
func periodOf(t time.Time, every string) string {
	switch every {
	case Cad5m:
		return t.Format("2006-01-02T15:04")
	case Cad1h:
		return t.Format("2006-01-02T15")
	case Cad1w:
		y, w := t.ISOWeek()
		return fmt.Sprintf("%d-W%02d", y, w)
	case Cad1M:
		return t.Format("2006-01")
	default:
		return t.Format("2006-01-02")
	}
}

// currentScheduled finds the newest scheduled date whose usual time is <= now.
func currentScheduled(now time.Time, c Cadence, loc *time.Location) (time.Time, bool) {
	l := now.In(loc)
	for i := 0; i < 400; i++ {
		d := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -i)
		if !scheduledOn(d, c) {
			continue
		}
		if !usualOf(d, c, loc).After(now) {
			return d, true
		}
	}
	return time.Time{}, false
}

// scheduledOn says whether a date is one the cadence expects data on.
func scheduledOn(d time.Time, c Cadence) bool {
	wd := d.Weekday()
	switch c.Every {
	case Cad1d:
		return dayAllowed(wd, c.Days)
	case Cad1w:
		want := c.Weekday
		if want == "" {
			want = "Mon"
		}
		return wd.String()[:3] == want
	case Cad1M:
		if c.BDay > 0 {
			return businessDayOfMonth(d) == c.BDay
		}
		if c.MonthDay > 0 {
			return d.Day() == c.MonthDay
		}
		return d.Day() == 1
	}
	return true
}

func dayAllowed(wd time.Weekday, days string) bool {
	switch {
	case days == "" || days == "Mon-Sun":
		return true
	case days == "Mon-Fri":
		return wd != time.Saturday && wd != time.Sunday
	}
	for _, p := range strings.Split(days, ",") {
		if wd.String()[:3] == strings.TrimSpace(p) {
			return true
		}
	}
	return false
}

// usualOf is the date at the usual clock time (defaults per cadence).
func usualOf(d time.Time, c Cadence, loc *time.Location) time.Time {
	hhmm := c.Usual
	if hhmm == "" {
		switch c.Every {
		case Cad1d:
			hhmm = "06:00"
		case Cad1w:
			hhmm = "06:00"
		case Cad1M:
			hhmm = "09:00"
		}
	}
	return onClock(d, hhmm, loc)
}

func onClock(d time.Time, hhmm string, loc *time.Location) time.Time {
	var h, m int
	if _, err := fmt.Sscanf(hhmm, "%d:%d", &h, &m); err != nil {
		return d
	}
	l := d.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day(), h, m, 0, 0, loc)
}

// lateOf is when the period counts as late: the rule's time, else the usual
// time plus a margin per cadence.
func lateOf(d time.Time, c Cadence, loc *time.Location) time.Time {
	if c.Late != "" {
		return onClock(d, c.Late, loc)
	}
	u := usualOf(d, c, loc)
	switch c.Every {
	case Cad1w:
		return u.Add(90 * time.Minute)
	case Cad1M:
		return u.Add(3 * time.Hour)
	}
	return u.Add(45 * time.Minute)
}

// missingOf is when the period counts as missing: the end of the day for daily
// data, a day later for weekly, three days later for monthly.
func missingOf(d time.Time, c Cadence, loc *time.Location) time.Time {
	l := d.In(loc)
	switch c.Every {
	case Cad1w:
		return lateOf(d, c, loc).Add(24 * time.Hour)
	case Cad1M:
		return lateOf(d, c, loc).Add(72 * time.Hour)
	}
	return time.Date(l.Year(), l.Month(), l.Day(), 23, 59, 0, 0, loc)
}

// StateAtAsKnown decides the state with what Radar knew at now, not what was
// true then: each event is placed at its seen time (its t when seen is not
// recorded). It is for post-mortems and for checking Radar itself.
func StateAtAsKnown(events []Event, c Cadence, now time.Time, loc *time.Location) DatasetState {
	ev := append([]Event(nil), events...)
	for i := range ev {
		if !ev[i].Seen.IsZero() {
			ev[i].T = ev[i].Seen
		}
	}
	return StateAt(ev, c, now, loc)
}

// newerFail says whether the newest fail for period p (or a later one) is after
// the newest update for it.
func newerFail(ev []Event, now time.Time, p string) bool {
	lastFail, lastOK := time.Time{}, time.Time{}
	for _, e := range ev {
		if e.T.After(now) {
			break
		}
		if e.Period < p {
			continue
		}
		switch e.kind() {
		case EvFail:
			if e.T.After(lastFail) {
				lastFail = e.T
			}
		case EvUpdate, EvRestate:
			if e.T.After(lastOK) {
				lastOK = e.T
			}
		}
	}
	return lastFail.After(lastOK)
}
