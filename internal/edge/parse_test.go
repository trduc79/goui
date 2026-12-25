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
		{Type: "tabitem", Name: "Inbox - Mail", ClassName: "EdgeTab"},
		{Type: "tabitem", Name: "Docs", ClassName: "EdgeTab"},
		{Type: "tabitem", Name: "", ClassName: "EdgeTab"},                           // skipped
		{Type: "tabitem", Name: "Offscreen", ClassName: "EdgeTab", Offscreen: true}, // skipped
	}
	tabs := parseTabs(elems)
	if len(tabs) != 2 || tabs[0].Selected || tabs[1].Selected || tabs[1].index != 1 {
		t.Fatalf("tabs = %+v", tabs)
	}
	if tabs[0].Position != 1 || tabs[1].Position != 2 {
		t.Fatalf("positions = %d, %d", tabs[0].Position, tabs[1].Position)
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
		{Type: "window", Name: "Edge"},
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

func TestRootWindowIsNotADialog(t *testing.T) {
	elems := []uia.Element{
		{Type: "window", Name: "Sign in - Microsoft Edge", ClassName: "Chrome_WidgetWin_1"},
		{Type: "edit", Name: "Address and search bar"},
		{Type: "button", Name: "Close"},
	}
	if d := parseDialog(elems); d != nil {
		t.Fatalf("the browser root matched as a dialog: %+v", d)
	}
}

func TestDialogScanStaysInsideDialog(t *testing.T) {
	elems := []uia.Element{
		{Type: "window", Name: "Edge"},
		{Type: "group", Name: "Permission", ClassName: "dialog", Rect: uia.Rect{X: 100, Y: 100, Width: 400, Height: 200}},
		{Type: "text", Name: "example.com wants your location", Rect: uia.Rect{X: 110, Y: 110, Width: 200, Height: 20}},
		{Type: "button", Name: "Allow", Rect: uia.Rect{X: 110, Y: 250, Width: 80, Height: 30}},
		// Outside the dialog box: page content must not be collected.
		{Type: "edit", Name: "Page search", Rect: uia.Rect{X: 100, Y: 900, Width: 300, Height: 30}},
		{Type: "button", Name: "Page button", Rect: uia.Rect{X: 500, Y: 900, Width: 80, Height: 30}},
	}
	d := parseDialog(elems)
	if d == nil || len(d.Fields) != 0 || len(d.Buttons) != 1 || d.Buttons[0] != "Allow" {
		t.Fatalf("dialog = %+v", d)
	}
}

func TestPageTitlePrefersLargestVisible(t *testing.T) {
	elems := []uia.Element{
		{Type: "document", Name: "Side panel", Rect: uia.Rect{Width: 300, Height: 600}},
		{Type: "document", Name: "Main page", Rect: uia.Rect{Width: 1200, Height: 800}},
		{Type: "document", Name: "Hidden", Rect: uia.Rect{Width: 2000, Height: 800}, Offscreen: true},
	}
	if got := pageTitle(elems); got != "Main page" {
		t.Fatalf("pageTitle = %q", got)
	}
}

func TestFieldAndButtonMatching(t *testing.T) {
	d := &Dialog{
		Fields:    []Field{{Name: "Email"}, {Name: "Email confirmation"}},
		Buttons:   []string{"Allow", "Allow once"},
		buttonIdx: []int{3, 4},
	}
	if f, err := findField(d, "email"); err != nil || f.Name != "Email" {
		t.Fatalf("exact field = %+v, %v", f, err)
	}
	if _, err := findField(d, "mail"); err == nil {
		t.Fatal("ambiguous field substring accepted")
	}
	if _, err := findField(d, " "); err == nil {
		t.Fatal("empty field name accepted")
	}
	if idx, err := findButton(d, "Allow once"); err != nil || idx != 4 {
		t.Fatalf("button = %d, %v", idx, err)
	}
	if _, err := findButton(d, "llo"); err == nil {
		t.Fatal("ambiguous button substring accepted")
	}
	if _, err := findButton(d, ""); err == nil {
		t.Fatal("empty button name accepted")
	}
}

func TestParseDialogSecurityFromFieldsOnly(t *testing.T) {
	// A credential prompt whose title/text give nothing away: the field names
	// must still make it a security prompt.
	d := parseDialog([]uia.Element{
		{Type: "window", Name: "Edge"},
		{Type: "group", Name: "example.com", ClassName: "dialog"},
		{Type: "edit", Name: "User name"},
		{Type: "edit", Name: "Password"},
		{Type: "button", Name: "OK"},
	})
	if d == nil || !d.Security {
		t.Fatalf("dialog = %+v", d)
	}
}

func TestRectWithin(t *testing.T) {
	outer := uia.Rect{X: 100, Y: 100, Width: 200, Height: 100}
	tests := []struct {
		inner uia.Rect
		want  bool
	}{
		{uia.Rect{X: 110, Y: 110, Width: 20, Height: 20}, true},
		{uia.Rect{X: 100, Y: 100, Width: 200, Height: 100}, true}, // exact edges
		{uia.Rect{X: 90, Y: 110, Width: 20, Height: 20}, false},   // left
		{uia.Rect{X: 310, Y: 110, Width: 20, Height: 20}, false},  // right beyond
		{uia.Rect{X: 110, Y: 210, Width: 20, Height: 20}, false},  // bottom beyond
		{uia.Rect{}, true}, // unknown geometry never proves outside
	}
	for _, tt := range tests {
		if got := rectWithin(tt.inner, outer); got != tt.want {
			t.Errorf("rectWithin(%+v, %+v) = %v, want %v", tt.inner, outer, got, tt.want)
		}
	}
	if !rectWithin(uia.Rect{X: 1000, Y: 1000, Width: 10, Height: 10}, uia.Rect{}) {
		t.Error("zero outer rect must not prove an element outside")
	}
}

func TestFindTabAmbiguity(t *testing.T) {
	tabs := []Tab{{Name: "Mail - Inbox"}, {Name: "Mail - Sent"}}
	if _, err := findTab(tabs, "mail", 0); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("err = %v", err)
	}
	if tab, err := findTab(tabs, "Mail - Sent", 0); err != nil || tab.Name != "Mail - Sent" {
		t.Fatalf("exact = %+v, %v", tab, err)
	}
}

func TestParseDownloadsKeepsActionsWithTheirItem(t *testing.T) {
	snap := snapOf(
		uia.Element{Type: "window", Name: "Downloads"},
		uia.Element{Type: "button", Name: "Open downloads folder"},
		uia.Element{Type: "listitem", Name: "unsafe.rdp could harm your device", Rect: uia.Rect{X: 10, Y: 10, Width: 200, Height: 100}},
		uia.Element{Type: "text", Name: "unsafe.rdp could harm your device", Rect: uia.Rect{X: 20, Y: 20, Width: 180, Height: 40}},
		uia.Element{Type: "button", Name: "Keep", Rect: uia.Rect{X: 20, Y: 70, Width: 40, Height: 20}},
		uia.Element{Type: "button", Name: "Delete", Rect: uia.Rect{X: 70, Y: 70, Width: 40, Height: 20}},
		uia.Element{Type: "listitem", Name: "safe.txt", Rect: uia.Rect{X: 10, Y: 120, Width: 200, Height: 60}},
		uia.Element{Type: "text", Name: "safe.txt", Rect: uia.Rect{X: 20, Y: 130, Width: 180, Height: 20}},
		uia.Element{Type: "hyperlink", Name: "Open file", Rect: uia.Rect{X: 20, Y: 155, Width: 80, Height: 20}},
	)
	status := parseDownloads(snap)
	if !status.Open || len(status.Items) != 2 {
		t.Fatalf("status = %+v", status)
	}
	if !status.Items[0].Warning || status.Items[0].keepIdx != 4 ||
		len(status.Items[0].Actions) != 2 || len(status.Items[1].Actions) != 1 {
		t.Fatalf("items = %+v", status.Items)
	}
}

func TestDownloadsNotConfusedWithTab(t *testing.T) {
	snap := snapOf(
		uia.Element{Type: "tabitem", Name: "Downloads"},
		uia.Element{Type: "document", Name: "Downloads"},
		uia.Element{Type: "button", Name: "See more"},
	)
	if status := parseDownloads(snap); status.Open {
		t.Fatalf("Downloads tab parsed as flyout: %+v", status)
	}
}

func TestFindKeepDownloadDisambiguates(t *testing.T) {
	items := []Download{
		{Name: "report-one.csv", keepIdx: 2},
		{Name: "report-two.csv", keepIdx: 3},
	}
	if _, err := findKeepDownload(items, ""); err == nil {
		t.Fatal("blank name accepted for multiple blocked downloads")
	}
	if got, err := findKeepDownload(items, "one"); err != nil || got.Name != "report-one.csv" {
		t.Fatalf("one = %+v, %v", got, err)
	}
}

func TestFindKeepDownloadByAllowlist(t *testing.T) {
	items := []Download{
		{Name: "session-one.rdp could harm your device", keepIdx: 2},
		{Name: "report.csv could harm your device", keepIdx: 3},
	}
	match := DownloadMatch{Extensions: []string{"rdp"}}
	if got, err := findKeepDownloadMatching(items, match); err != nil || got.Name != items[0].Name {
		t.Fatalf("extension = %+v, %v", got, err)
	}
	match = DownloadMatch{Patterns: []string{`^session-\w+\.rdp`}}
	if got, err := findKeepDownloadMatching(items, match); err != nil || got.Name != items[0].Name {
		t.Fatalf("pattern = %+v, %v", got, err)
	}
	if _, err := findKeepDownloadMatching(items, DownloadMatch{Patterns: []string{"["}}); err == nil {
		t.Fatal("invalid regex accepted")
	}
}

func TestDownloadMatchEnvironmentDefaults(t *testing.T) {
	t.Setenv("GOUI_EDGE_DOWNLOAD_EXTENSIONS", ".rdp,.csv")
	t.Setenv("GOUI_EDGE_DOWNLOAD_PATTERNS", `^approved-`)
	match, err := downloadMatchDefaults(DownloadMatch{})
	if err != nil {
		t.Fatal(err)
	}
	if len(match.Extensions) != 2 || len(match.Patterns) != 1 {
		t.Fatalf("env defaults = %+v", match)
	}
	override, err := downloadMatchDefaults(DownloadMatch{Extensions: []string{".zip"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(override.Extensions) != 1 || override.Extensions[0] != ".zip" {
		t.Fatalf("extension override = %+v", override)
	}
	if len(override.Patterns) != 1 {
		t.Fatalf("pattern default = %+v", override)
	}
	t.Setenv("GOUI_EDGE_DOWNLOAD_EXTENSIONS", "[broken")
	if _, err := downloadMatchDefaults(DownloadMatch{}); err == nil {
		t.Fatal("malformed JSON environment list accepted")
	}
}
