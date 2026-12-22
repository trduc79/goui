package radar

import (
	"testing"
	"time"
)

func TestNotifyRules(t *testing.T) {
	for _, c := range []struct {
		tier, kind string
		want       bool
	}{
		{"critical", "at-risk", true}, {"critical", "missed", true},
		{"important", "at-risk", false}, {"important", "missed", true},
		{"watch", "missed", false}, {"", "missed", false},
	} {
		if got := NotifyWanted(c.tier, c.kind); got != c.want {
			t.Errorf("%s/%s = %v, want %v", c.tier, c.kind, got, c.want)
		}
	}
	loc := time.UTC
	at := time.Date(2026, 12, 21, 23, 0, 0, 0, loc)
	if !InQuiet("22:00-04:00", at, loc) || !InQuiet("22:00-04:00", at.Add(4*time.Hour), loc) || InQuiet("22:00-04:00", at.Add(8*time.Hour), loc) {
		t.Error("quiet hours are wrong")
	}
	if InQuiet("", at, loc) || InQuiet("nonsense", at, loc) {
		t.Error("an empty or bad quiet string is not quiet")
	}
}

func TestNotifierDedupes(t *testing.T) {
	loc := time.UTC
	work := time.Date(2026, 12, 21, 10, 0, 0, 0, loc)
	alerts := []Alert{
		{Key: "a|2026-12|at-risk", Kind: "at-risk", Tier: "critical", Commit: "a", Text: "AT-RISK · a due 06:30"},
		{Key: "b|2026-12|at-risk", Kind: "at-risk", Tier: "important", Commit: "b", Text: "AT-RISK · b"},
		{Key: "c|2026-12|missed", Kind: "missed", Tier: "critical", Commit: "c", Text: "MISSED · c due 06:30"},
	}
	// Quiet hours hold everything back.
	n := NewNotifier(nil)
	n.Quiet = "22:00-04:00"
	if got := n.Take(alerts, time.Date(2026, 12, 21, 23, 0, 0, 0, loc), loc); len(got) != 0 {
		t.Errorf("quiet = %v", got)
	}
	// At work: the critical at-risk and missed, not the important at-risk.
	n = NewNotifier(nil)
	got := n.Take(alerts, work, loc)
	if len(got) != 2 || got[0].Key != alerts[0].Key || got[1].Key != alerts[2].Key {
		t.Errorf("take = %v", got)
	}
	// The same keys never go again, in this process...
	if again := n.Take(alerts, work.Add(time.Minute), loc); len(again) != 0 {
		t.Errorf("repeated = %v", again)
	}
	// ...nor after a restart, when the log seeds the notifier.
	if again := NewNotifier(got).Take(alerts, work.Add(time.Minute), loc); len(again) != 0 {
		t.Error("a restart repeated an alert")
	}
	if s := NotificationText(Alert{Kind: "missed", Commit: "c"}); s != "MISSED · c" {
		t.Errorf("text = %q", s)
	}
}
