package shellx

import (
	"strings"
	"testing"
)

func TestRunbookDraft(t *testing.T) {
	steps := []ChainStep{
		{Pipeline: "PL_Master", Activity: "Exec", Type: "ExecutePipeline"},
		{Pipeline: "PL_Stage", Activity: "Copy_Orders", Type: "Copy", Cat: "copy.sink.dup",
			Rule: "sql-pk-violation", Sig: "abc12345", Msg: "Violation of PRIMARY KEY constraint 'PK_Orders'.",
			In: "api:orders.example/v2/orders", Out: "sql:rpt/dbo.Orders"},
	}
	d := RunbookDraft(Classification{Category: "copy.sink.dup", Rule: "sql-pk-violation", Sig: "abc12345"}, steps)
	for _, want := range []string{
		"# Runbook: copy.sink.dup", "Draft from one failure",
		"PL_Master / Exec", "PL_Stage / Copy_Orders (Copy)",
		"Violation of PRIMARY KEY", "api:orders.example/v2/orders", "sql:rpt/dbo.Orders",
		"sql.pk", "signature `abc12345`",
	} {
		if !strings.Contains(d, want) {
			t.Errorf("draft lacks %q:\n%s", want, d)
		}
	}
	// Every known category has its own text; an unknown one falls back.
	for cat, hint := range categoryHints {
		if got := RunbookDraft(Classification{Category: cat}, nil); !strings.Contains(got, hint.What) {
			t.Errorf("%s: draft lacks its hint", cat)
		}
	}
	if got := RunbookDraft(Classification{Category: "nested"}, nil); !strings.Contains(got, categoryHints[UnknownCategory].What) {
		t.Errorf("an unmapped category did not fall back: %s", got)
	}
	if got := RunbookDraft(Classification{}, nil); !strings.Contains(got, "# Runbook: unknown") {
		t.Errorf("empty classification = %s", got)
	}
}
