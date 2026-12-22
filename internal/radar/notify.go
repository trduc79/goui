package radar

import (
	"strings"
	"time"
)

// Alert delivery (docs/plan-radar.md 7.5): which alerts may interrupt, when
// they are quiet, and the one line that is pushed. The Windows tray is a thin
// layer on top of this; the rules are pure and tested here.

// NotifyWanted says whether an alert of a tier may interrupt anyone: at-risk
// only for a critical promise, missed for critical and important, never for watch.
func NotifyWanted(tier, kind string) bool {
	switch tier {
	case "critical":
		switch kind {
		case "at-risk", "missed", "still-missed", "landed", "blind":
			return true
		}
	case "important":
		switch kind {
		case "missed", "still-missed", "landed":
			return true
		}
	}
	return false
}

// InQuiet says whether at is inside quiet hours like "22:00-04:00" (which may
// wrap midnight).
func InQuiet(quiet string, at time.Time, loc *time.Location) bool {
	if quiet == "" {
		return false
	}
	if loc == nil {
		loc = time.UTC
	}
	from, to, ok := strings.Cut(quiet, "-")
	if !ok {
		return false
	}
	f, ok1 := clockMin(from)
	tt, ok2 := clockMin(to)
	if !ok1 || !ok2 {
		return false
	}
	l := at.In(loc)
	m := l.Hour()*60 + l.Minute()
	if f <= tt {
		return m >= f && m < tt
	}
	return m >= f || m < tt
}

// clockMin parses HH:MM into minutes of the day.
func clockMin(s string) (int, bool) {
	if len(s) != 5 {
		return 0, false
	}
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, false
	}
	return t.Hour()*60 + t.Minute(), true
}

// NotificationText is the one line that is pushed: names and times only, never
// a data value (the triage already wrote it).
func NotificationText(a Alert) string {
	if a.Text != "" {
		return a.Text
	}
	return strings.ToUpper(a.Kind) + " · " + a.Commit
}

// Notifier decides which alerts are pushed and never pushes one key twice.
// Sent is seeded from the alert log, so a restart does not repeat one.
type Notifier struct {
	Quiet string
	Sent  map[string]time.Time
}

// NewNotifier makes a notifier that remembers what was already sent.
func NewNotifier(sent []Alert) *Notifier {
	n := &Notifier{Sent: map[string]time.Time{}}
	for _, a := range sent {
		if a.Key != "" {
			n.Sent[a.Key] = a.At
		}
	}
	return n
}

// Take returns the alerts to push now and marks them. Quiet hours and the tier
// rule apply; an alert already pushed under the same key is never pushed again.
func (n *Notifier) Take(alerts []Alert, at time.Time, loc *time.Location) []Alert {
	if n.Sent == nil {
		n.Sent = map[string]time.Time{}
	}
	if InQuiet(n.Quiet, at, loc) {
		return nil // they wait for the end of the window, still open
	}
	var out []Alert
	for _, a := range alerts {
		if _, sent := n.Sent[a.Key]; sent {
			continue
		}
		if !NotifyWanted(a.Tier, a.Kind) {
			continue
		}
		n.Sent[a.Key] = at
		out = append(out, a)
	}
	return out
}
