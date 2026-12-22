package radar

import (
	"strings"
	"testing"
	"time"
)

func TestBrief(t *testing.T) {
	at := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	incs := []Incident{
		{ID: "12", Day: "2026-12-21", Category: "copy.sink.dup", State: IncOpen, Impact: 5,
			Root: "PL_Stage/Copy", Members: []string{"#a1"}, First: at.Add(-3 * time.Hour)},
		{ID: "13", Day: "2026-12-21", Category: "lease", State: IncRecovered, Impact: 9,
			Root: "PL_Fin/SSIS", Jira: "DATA-1",
			Notes: []Note{{At: at.Add(-time.Hour), Who: "duc", Kind: "note", Text: "lease broken"}},
			First: at.Add(-4 * time.Hour)},
	}
	commits := []Commit{
		{ID: "fin", DS: "PL_Fin*", Every: "1d", By: "06:30", Tier: "critical"},
		{ID: "other", DS: "sql:x", Every: "1d"},
	}
	b := Brief(incs, commits, at)
	for _, want := range []string{
		"# Radar brief · 2026-12-21 08:00",
		"2 incidents, 1 open or acknowledged, 2 commitments.",
		"## #13 lease · recovered · impact 9.0",
		"## #12 copy.sink.dup · open · impact 5.0",
		"- Blocks: fin (critical, by 06:30)",
		"- Blocks: no commitment names this root",
		"- Latest: 07:00 duc: note lease broken",
		"- Jira: DATA-1",
	} {
		if !strings.Contains(b, want) {
			t.Errorf("brief lacks %q:\n%s", want, b)
		}
	}
	if strings.Index(b, "#13") > strings.Index(b, "#12") {
		t.Errorf("not worst first:\n%s", b)
	}
	if got := Brief(nil, nil, at); got != "# Radar brief · 2026-12-21 08:00\n\nNo incidents.\n" {
		t.Errorf("empty = %q", got)
	}
}
