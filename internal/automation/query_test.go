package automation

import "testing"

func TestGlobMatch(t *testing.T) {
	cases := []struct {
		pattern, s string
		want       bool
	}{
		{"", "", true},
		{"*", "anything", true},
		{"note*", "Notepad", true},
		{"*pad", "Notepad", true},
		{"n?t*", "Notepad", true},
		{"no?epad", "Notepad", true},
		{"no?pad", "Notepad", false},
		{"notepad", "NOTEPAD", true},
		{"a*b*c", "aXXbYYc", true},
		{"a*b*c", "aXXbYY", false},
		{"*foo*", "barFOObaz", true},
		{"exact", "exactly", false},
	}
	for _, c := range cases {
		if got := globMatch(c.pattern, c.s); got != c.want {
			t.Errorf("globMatch(%q, %q) = %v, want %v", c.pattern, c.s, got, c.want)
		}
	}
}

func TestTextMatch(t *testing.T) {
	if !textMatch("", "anything", false) {
		t.Error("empty pattern should match")
	}
	if !textMatch("pad", "Notepad", false) {
		t.Error("substring should match case-insensitively")
	}
	if textMatch("pad", "Notepad", true) {
		t.Error("exact match should reject substring")
	}
	if !textMatch("Note*", "Notepad", true) {
		t.Error("wildcard should be honored even with exact=true")
	}
	if !textMatch("note*d", "Notepad", false) {
		t.Error("wildcard match failed")
	}
}

func TestExeMatch(t *testing.T) {
	cases := []struct {
		pattern, exe string
		want         bool
	}{
		{"notepad", "notepad.exe", true},
		{"notepad.exe", "notepad.exe", true},
		{"NOTEPAD", "notepad.exe", true},
		{`C:\Windows\notepad.exe`, "notepad.exe", true},
		{"note*", "notepad.exe", true},
		{"note*", "notepad", true},
		{"calc", "notepad.exe", false},
	}
	for _, c := range cases {
		if got := exeMatch(c.pattern, c.exe); got != c.want {
			t.Errorf("exeMatch(%q, %q) = %v, want %v", c.pattern, c.exe, got, c.want)
		}
	}
}

func TestMatchWindowAndControl(t *testing.T) {
	w := Window{HWND: 0x10, Title: "Document - Notepad", Class: "Notepad", PID: 42, Exe: "notepad.exe"}
	if !matchWindow(w, WindowQuery{Title: "notepad"}) {
		t.Error("title substring should match")
	}
	if matchWindow(w, WindowQuery{Title: "notepad", ExactTitle: true}) {
		t.Error("exact title should not match substring")
	}
	if !matchWindow(w, WindowQuery{HWND: 0x10, PID: 42, Class: "notepad", Exe: "notepad"}) {
		t.Error("combined query should match")
	}
	if matchWindow(w, WindowQuery{PID: 7}) {
		t.Error("different PID should not match")
	}

	c := Control{HWND: 0x20, Text: "&Save", Class: "Button", Type: "button", ID: 1}
	if !matchControl(c, ControlQuery{Text: "save"}) {
		t.Error("accelerator & should be ignored in text matching")
	}
	if !matchControl(c, ControlQuery{Text: "&save", ExactText: true}) {
		t.Error("exact text with accelerator should match")
	}
	if !matchControl(c, ControlQuery{ID: 1, HasID: true, Type: "button", Class: "Button"}) {
		t.Error("id/type/class query should match")
	}
	if matchControl(c, ControlQuery{ID: 2, HasID: true}) {
		t.Error("wrong id should not match")
	}
}

func TestParseWindowTarget(t *testing.T) {
	q := ParseWindowTarget("0x1a2b")
	if q.HWND != 0x1a2b || !q.IncludeHidden {
		t.Errorf("hex target: %+v", q)
	}
	q = ParseWindowTarget("1234")
	if q.HWND != 1234 {
		t.Errorf("decimal target: %+v", q)
	}
	q = ParseWindowTarget("title=Notepad")
	if q.Title != "Notepad" || q.ExactTitle {
		t.Errorf("title target: %+v", q)
	}
	q = ParseWindowTarget("exact-title=Untitled")
	if q.Title != "Untitled" || !q.ExactTitle {
		t.Errorf("exact-title target: %+v", q)
	}
	q = ParseWindowTarget("exe=notepad.exe")
	if q.Exe != "notepad.exe" {
		t.Errorf("exe target: %+v", q)
	}
	q = ParseWindowTarget("pid=4321")
	if q.PID != 4321 {
		t.Errorf("pid target: %+v", q)
	}
	q = ParseWindowTarget("class=Notepad")
	if q.Class != "Notepad" {
		t.Errorf("class target: %+v", q)
	}
	q = ParseWindowTarget("Some Window")
	if q.Title != "Some Window" {
		t.Errorf("plain target: %+v", q)
	}
}

func TestParseHWND(t *testing.T) {
	if h, err := ParseHWND("0x20"); err != nil || h != 0x20 {
		t.Errorf("hex parse: %v %v", h, err)
	}
	if h, err := ParseHWND(" 32 "); err != nil || h != 32 {
		t.Errorf("decimal parse: %v %v", h, err)
	}
	if _, err := ParseHWND("nope"); err == nil {
		t.Error("expected error for invalid hwnd")
	}
}
