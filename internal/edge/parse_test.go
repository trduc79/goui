//go:build windows

package edge

import (
	"encoding/json"
	"strings"
	"testing"

	"goui/internal/uia"
)

func TestFindOmnibox(t *testing.T) {
	elems := []uia.Element{
		{Type: "button", Name: "Back"},
		{Type: "combobox", Name: "Address and search bar", ClassName: "OmniboxViewViews"},
		{Type: "edit", Name: "Search this page"},
	}
	if idx := findOmnibox(elems); idx != 1 {
		t.Fatalf("omnibox index = %d", idx)
	}
	if idx := findOmnibox([]uia.Element{{Type: "edit", Name: "Find in page"}}); idx != -1 {
		t.Fatalf("false positive at %d", idx)
	}
}

func TestParseTabs(t *testing.T) {
	elems := []uia.Element{
		{Type: "tabitem", Name: "Inbox - Mail", ClassName: "Tab Selected"},
		{Type: "tabitem", Name: "Docs", ClassName: "Tab"},
		{Type: "tabitem", Name: "", ClassName: "Tab"}, // skipped
	}
	tabs := parseTabs(elems)
	if len(tabs) != 2 || !tabs[0].Selected || tabs[1].Selected || tabs[1].index != 1 {
		t.Fatalf("tabs = %+v", tabs)
	}
	if tab, err := findTab(tabs, "docs", 0); err != nil || tab.Name != "Docs" {
		t.Fatalf("findTab = %+v, %v", tab, err)
	}
	if tab, err := findTab(tabs, "", 1); err != nil || tab.Name != "Inbox - Mail" {
		t.Fatalf("findTab index = %+v, %v", tab, err)
	}
	if _, err := findTab(tabs, "missing", 0); err == nil {
		t.Fatal("missing tab found")
	}
	if _, err := findTab(tabs, "", 0); err == nil {
		t.Fatal("empty name accepted")
	}
}

func TestParseStatus(t *testing.T) {
	snap := uia.Snapshot{HWND: 42, Elements: []uia.Element{
		{Type: "window", Name: "Docs - Microsoft Edge"},
		{Type: "tabitem", Name: "Docs", ClassName: "Tab Selected"},
		{Type: "document", Name: "Example Domain", Rect: uia.Rect{Width: 800, Height: 600}},
	}}
	st := parseStatus(snap)
	if st.WindowTitle != "Docs - Microsoft Edge" || st.ActiveTab != "Docs" || st.PageTitle != "Example Domain" {
		t.Fatalf("status = %+v", st)
	}
	if st.Dialog != nil {
		t.Fatalf("unexpected dialog = %+v", st.Dialog)
	}
}

func TestParseDialogSecurity(t *testing.T) {
	elems := []uia.Element{
		{Type: "window", Name: "Sign in"},
		{Type: "group", Name: "Sign in", ClassName: "dialog"},
		{Type: "text", Name: "Authentication required"},
		{Type: "edit", Name: "User name"},
		{Type: "edit", Name: "Password"},
		{Type: "button", Name: "OK"},
		{Type: "button", Name: "Cancel"},
	}
	d := parseDialog(elems)
	if d == nil || !d.Security || len(d.Fields) != 2 || len(d.Buttons) != 2 || len(d.buttonIdx) != 2 {
		t.Fatalf("dialog = %+v", d)
	}
	if f, err := findField(d, "password"); err != nil || f.Type != "edit" {
		t.Fatalf("findField = %+v, %v", f, err)
	}
	if idx, err := findButton(d, "cancel"); err != nil || idx != 6 {
		t.Fatalf("findButton = %d, %v", idx, err)
	}
	if _, err := findButton(d, "missing"); err == nil {
		t.Fatal("missing button found")
	}
	if _, err := findField(d, "missing"); err == nil {
		t.Fatal("missing field found")
	}
}

func TestParseDialogPermission(t *testing.T) {
	d := parseDialog([]uia.Element{
		{Type: "group", Name: "Permission", ClassName: "dialog"},
		{Type: "text", Name: "example.com wants to use your microphone"},
		{Type: "button", Name: "Allow"},
		{Type: "button", Name: "Block"},
	})
	if d == nil || d.Security || len(d.Buttons) != 2 {
		t.Fatalf("dialog = %+v", d)
	}
}

func TestParseDialogNone(t *testing.T) {
	if d := parseDialog([]uia.Element{{Type: "text", Name: "hello"}}); d != nil {
		t.Fatalf("dialog = %+v", d)
	}
}

func TestStatusJSONHidesInternals(t *testing.T) {
	st := Status{HWND: 1, WindowTitle: "w", URL: "https://x", Dialog: &Dialog{Title: "t", Security: true, buttonIdx: []int{3}}}
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"security":true`) || strings.Contains(string(b), "buttonIdx") {
		t.Fatalf("JSON = %s", b)
	}
}
