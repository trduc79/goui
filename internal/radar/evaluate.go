package radar

import (
	"fmt"
	"time"
)

// EvaluateCommitments records locally observed commitment transitions without
// initiating remote reads or sending notifications. A dataset with no update
// evidence is not treated as a confirmed miss.
func (a *API) EvaluateCommitments(now time.Time, loc *time.Location) ([]Alert, error) {
	if loc == nil {
		return nil, fmt.Errorf("radar: evaluation needs a business time zone")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	sess, err := a.session()
	if err != nil {
		return nil, err
	}
	triage, err := LoadTriage(a.store, a.inc, sess.Commitments, sess.Graph)
	if err != nil {
		return nil, err
	}
	var alerts []Alert
	for _, c := range sess.Commitments {
		if err := c.Validate(); err != nil {
			return nil, err
		}
		if c.Tier == "watch" {
			continue
		}
		var evidence []Event
		for ds, events := range sess.Updates {
			if dsMatches(c.DS, ds) {
				evidence = append(evidence, events...)
			}
		}
		if len(evidence) == 0 {
			continue
		}
		state := StateAt(evidence, Cadence{Every: c.Every, Usual: c.By,
			Days: c.Days, BDay: c.BDay, MonthDay: c.Day}, now, loc)
		period := c.requiredPeriod(now, loc)
		status := c.CheckWith(now, state, loc, sess.Holidays)
		kind := ""
		switch status {
		case "missed":
			kind = "missed"
		case "at-risk":
			if c.Tier == "critical" {
				kind = "at-risk"
			}
		case "met", "met-late":
			if triage.Raised(c.ID+"|"+period+"|missed") ||
				triage.Raised(c.ID+"|"+period+"|at-risk") {
				kind = "landed"
			}
		}
		if kind == "" {
			continue
		}
		key := c.ID + "|" + period + "|" + kind
		if triage.Raised(key) {
			continue
		}
		alerts = append(alerts, Alert{Key: key, Kind: kind, Commit: c.ID,
			Period: period, Tier: c.Tier,
			Text: fmt.Sprintf("%s: %s (%s)", kind, c.DS, period), At: now})
	}
	if err := triage.SaveAlerts(a.store, now, alerts); err != nil {
		return nil, err
	}
	return alerts, nil
}
