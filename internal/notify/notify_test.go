package notify

import (
	"strings"
	"testing"
)

func TestToastScriptQuotesEverything(t *testing.T) {
	script := toastScript(Message{Title: "Radar missed", Text: "FactPayments due 06:30; $(calc) 'quoted'"}, "")
	if !strings.Contains(script, "ToastText02") {
		t.Errorf("script = %s", script)
	}
	// The hostile text stays a literal: every ' is doubled and nothing is bare.
	if !strings.Contains(script, "'FactPayments due 06:30; $(calc) ''quoted'''") {
		t.Errorf("the text is not a literal:\n%s", script)
	}
	if strings.Contains(script, "$(calc)\n") {
		t.Errorf("the text broke out: %s", script)
	}
	// A newline in a message becomes a space (a toast line is one line).
	if s := psQuote("a\nb"); s != "'a b'" {
		t.Errorf("psQuote = %q", s)
	}
}

func TestFake(t *testing.T) {
	f := &Fake{}
	if err := f.Notify(Message{Title: "t", Text: "x"}); err != nil || len(f.Got) != 1 || f.Got[0].Title != "t" {
		t.Errorf("fake = %+v, %v", f.Got, err)
	}
}
