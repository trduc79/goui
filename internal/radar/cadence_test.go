package radar

import (
	"testing"
	"time"
)

func at(t *testing.T, layout, s string, loc *time.Location) time.Time {
	t.Helper()
	tm, err := time.ParseInLocation(layout, s, loc)
	if err != nil {
		t.Fatal(err)
	}
	return tm
}

func TestInferFiveMinutesAndHourly(t *testing.T) {
	base := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	var five, hourly []time.Time
	for i := 0; i < 100; i++ {
		five = append(five, base.Add(time.Duration(i)*5*time.Minute))
	}
	for i := 0; i < 50; i++ {
		hourly = append(hourly, base.Add(time.Duration(i)*time.Hour+7*time.Minute))
	}
	c := Infer(five, time.UTC)
	if c.Every != Cad5m || c.LateAfter != 2 || c.MissingAfter != 6 {
		t.Errorf("5m = %+v", c)
	}
	c = Infer(hourly, time.UTC)
	if c.Every != Cad1h || c.Usual != "00:07" {
		t.Errorf("1h = %+v", c)
	}
	if !c.Ready() {
		t.Errorf("50 periods should be ready: %+v", c)
	}
}

func TestInferDailySkipsWeekends(t *testing.T) {
	loc := time.UTC
	var times []time.Time
	d := time.Date(2026, 12, 7, 5, 15, 0, 0, loc) // a Monday
	for len(times) < 15 {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			times = append(times, d)
		}
		d = d.AddDate(0, 0, 1)
	}
	c := Infer(times, loc)
	if c.Every != Cad1d || c.Days != "Mon-Fri" || c.Usual != "05:15" {
		t.Errorf("daily = %+v", c)
	}
	if c.Late != "06:00" {
		t.Errorf("late = %q", c.Late)
	}
}

func TestInferWeeklyAndMonthly(t *testing.T) {
	loc := time.UTC
	var weekly []time.Time
	d := time.Date(2026, 1, 5, 5, 5, 0, 0, loc) // a Monday
	for i := 0; i < 8; i++ {
		weekly = append(weekly, d.AddDate(0, 0, 7*i))
	}
	c := Infer(weekly, loc)
	if c.Every != Cad1w || c.Weekday != "Mon" || c.Usual != "05:05" {
		t.Errorf("weekly = %+v", c)
	}

	var monthly []time.Time
	for m := time.January; m <= time.June; m++ {
		monthly = append(monthly, thirdBusinessDay(2026, m, 9, 0, loc))
	}
	c = Infer(monthly, loc)
	if c.Every != Cad1M || c.BDay != 3 || c.Usual != "09:00" {
		t.Errorf("monthly = %+v", c)
	}
}

func thirdBusinessDay(year int, month time.Month, hour, min int, loc *time.Location) time.Time {
	n := 0
	for d := 1; ; d++ {
		t := time.Date(year, month, d, hour, min, 0, 0, loc)
		if t.Month() != month {
			return time.Time{}
		}
		if wd := t.Weekday(); wd != time.Saturday && wd != time.Sunday {
			n++
			if n == 3 {
				return t
			}
		}
	}
}

func TestInferKeepsTheLocalClockAcrossDST(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("no time zone database: %v", err)
	}
	var times []time.Time
	for i := 0; i < 20; i++ {
		times = append(times, time.Date(2026, 3, 1+i, 5, 15, 0, 0, loc))
	}
	// 8 March 2026 is the DST change: the UTC offset moves by an hour.
	c := Infer(times, loc)
	if c.Every != Cad1d || c.Usual != "05:15" {
		t.Errorf("across DST = %+v", c)
	}
}

func TestColdStartIsIrregular(t *testing.T) {
	c := Infer([]time.Time{time.Now()}, time.UTC)
	if c.Every != CadIrregular || c.N != 1 || c.Ready() {
		t.Errorf("one point = %+v", c)
	}
	if c := Infer(nil, nil); c.Every != CadIrregular {
		t.Errorf("none = %+v", c)
	}
}

func TestOverrideWins(t *testing.T) {
	c := Infer([]time.Time{
		time.Date(2026, 12, 7, 5, 15, 0, 0, time.UTC),
		time.Date(2026, 12, 8, 5, 15, 0, 0, time.UTC),
	}, time.UTC)
	r := CadenceRule{Every: Cad1w, Usual: "06:30", Late: "07:00", Days: "Mon"}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	c = r.Apply(c)
	if c.Every != Cad1w || c.Usual != "06:30" || c.Late != "07:00" || c.Days != "Mon" || c.Confidence != 1 {
		t.Errorf("applied = %+v", c)
	}
	o := &Overrides{Cadence: map[string]CadenceRule{"stg.Orders": r}}
	if err := o.Validate(); err != nil {
		t.Errorf("valid overrides: %v", err)
	}
	if got := o.For("stg.Orders"); got == nil || got.Every != Cad1w {
		t.Errorf("for = %+v", got)
	}
	if o.For("other") != nil {
		t.Errorf("an unrelated dataset matched")
	}
	for _, bad := range []CadenceRule{
		{Every: "2d"}, {Usual: "5:15"}, {Usual: "25:00"}, {Late: "06:99"}, {Days: "Mon-Sat"}, {Day: "Funday"}, {BDay: 40},
	} {
		if err := bad.Validate(); err == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
}
