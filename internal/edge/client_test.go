//go:build windows

package edge

import (
	"errors"
	"strings"
	"testing"
	"time"

	"goui/internal/uia"
)

// fakeUIA serves a scripted snapshot sequence (the last repeats) and records
// the actions taken through it.
type fakeUIA struct {
	snaps []uia.Snapshot
	n     int

	patterns map[int32]map[int]bool
	values   map[int]string
	selected map[int]bool
	focused  map[int]bool
	toggles  map[int]int

	setValues []string
	invoked   []int
	toggled   []int
}

func (f *fakeUIA) Snapshot(uintptr) (uia.Snapshot, error) {
	if len(f.snaps) == 0 {
		return uia.Snapshot{}, errors.New("no snapshots")
	}
	s := f.snaps[f.n]
	if f.n < len(f.snaps)-1 {
		f.n++
	}
	return s, nil
}

func (f *fakeUIA) HasPattern(_ int64, i int, p int32) bool { return f.patterns[p][i] }
func (f *fakeUIA) Value(_ int64, i int) (string, error)    { return f.values[i], nil }
func (f *fakeUIA) SetValue(_ int64, _ int, v string) error {
	f.setValues = append(f.setValues, v)
	return nil
}
func (f *fakeUIA) Invoke(_ int64, i int) error             { f.invoked = append(f.invoked, i); return nil }
func (f *fakeUIA) Select(int64, int) error                 { return nil }
func (f *fakeUIA) IsSelected(_ int64, i int) bool          { return f.selected[i] }
func (f *fakeUIA) SetFocus(int64, int) error               { return nil }
func (f *fakeUIA) HasKeyboardFocus(_ int64, i int) bool    { return f.focused[i] }
func (f *fakeUIA) ToggleState(_ int64, i int) (int, error) { return f.toggles[i], nil }
func (f *fakeUIA) Toggle(_ int64, i int) error {
	f.toggled = append(f.toggled, i)
	f.toggles[i] = 1 - f.toggles[i]
	return nil
}

func snapOf(elems ...uia.Element) uia.Snapshot {
	return uia.Snapshot{Token: 1, HWND: 42, Elements: elems}
}

// win builds a snapshot whose root is the browser window followed by extra.
func win(extra ...uia.Element) uia.Snapshot {
	elems := []uia.Element{{Type: "window", Name: "Page - Microsoft Edge"}}
	return snapOf(append(elems, extra...)...)
}

func omnibox() uia.Element {
	return uia.Element{Type: "edit", Name: "Address and search bar", ClassName: "OmniboxViewViews",
		Rect: uia.Rect{X: 10, Y: 10, Width: 400, Height: 30}}
}

func document(name string) uia.Element {
	return uia.Element{Type: "document", Name: name, Rect: uia.Rect{Width: 800, Height: 600}}
}

func TestClientNavigateNoOmnibox(t *testing.T) {
	c := &Client{HWND: 42, UIA: &fakeUIA{snaps: []uia.Snapshot{win(document("Page"))}}}
	if _, err := c.Navigate("https://example.com"); err == nil || !strings.Contains(err.Error(), "address bar not found") {
		t.Fatalf("err = %v", err)
	}
}

func TestClientNavigateNotVerified(t *testing.T) {
	f := &fakeUIA{
		snaps:    []uia.Snapshot{win(omnibox(), document("Page A"))}, // nothing ever changes
		patterns: map[int32]map[int]bool{uia.PatternValue: {1: true}},
		values:   map[int]string{1: "old"},
		focused:  map[int]bool{1: true},
	}
	keys := 0
	c := &Client{HWND: 42, UIA: f, verify: 200 * time.Millisecond,
		postKey: func(uintptr, uint16) error { keys++; return nil }}
	if _, err := c.Navigate("https://example.com"); err == nil || !strings.Contains(err.Error(), "not verified") {
		t.Fatalf("err = %v", err)
	}
	if keys != 1 {
		t.Fatalf("Enter posted %d times, want 1", keys)
	}
	if len(f.setValues) != 1 || f.setValues[0] != "https://example.com" {
		t.Fatalf("setValues = %v", f.setValues)
	}
}

func TestClientNavigateSuccess(t *testing.T) {
	f := &fakeUIA{
		snaps: []uia.Snapshot{
			win(omnibox(), document("Page A")),
			win(omnibox(), document("Page B")),
		},
		patterns: map[int32]map[int]bool{uia.PatternValue: {1: true}},
		values:   map[int]string{1: "old"},
		focused:  map[int]bool{1: true},
	}
	c := &Client{HWND: 42, UIA: f, verify: time.Second, postKey: func(uintptr, uint16) error { return nil }}
	st, err := c.Navigate("https://example.com")
	if err != nil {
		t.Fatal(err)
	}
	if st.PageTitle != "Page B" {
		t.Fatalf("status = %+v", st)
	}
}

func TestClientAnswerDialogSecurity(t *testing.T) {
	elems := []uia.Element{
		{Type: "window", Name: "Page - Microsoft Edge"},
		{Type: "group", Name: "Sign in", ClassName: "dialog", Rect: uia.Rect{Width: 500, Height: 300}},
		{Type: "text", Name: "Enter your credentials", Rect: uia.Rect{X: 10, Y: 10, Width: 200, Height: 20}},
		{Type: "edit", Name: "User name", Rect: uia.Rect{X: 10, Y: 40, Width: 200, Height: 24}},
		{Type: "edit", Name: "Password", Rect: uia.Rect{X: 10, Y: 70, Width: 200, Height: 24}},
		{Type: "button", Name: "OK", Rect: uia.Rect{X: 10, Y: 100, Width: 60, Height: 24}},
	}
	f := &fakeUIA{snaps: []uia.Snapshot{snapOf(elems...)}}
	c := &Client{HWND: 42, UIA: f}
	if _, err := c.AnswerDialog(map[string]string{"password": "hunter2"}, "OK"); err == nil || !strings.Contains(err.Error(), "needs the user") {
		t.Fatalf("err = %v", err)
	}
	if len(f.setValues) != 0 || len(f.invoked) != 0 {
		t.Fatalf("a security prompt was touched: values %v, invoked %v", f.setValues, f.invoked)
	}
}

func TestClientAnswerDialogFills(t *testing.T) {
	dialog := []uia.Element{
		{Type: "window", Name: "Page - Microsoft Edge"},
		{Type: "group", Name: "Permission", ClassName: "dialog", Rect: uia.Rect{Width: 500, Height: 300}},
		{Type: "text", Name: "example.com wants your location", Rect: uia.Rect{X: 10, Y: 10, Width: 300, Height: 20}},
		{Type: "edit", Name: "Comment", Rect: uia.Rect{X: 10, Y: 40, Width: 200, Height: 24}},
		{Type: "button", Name: "Allow", Rect: uia.Rect{X: 10, Y: 100, Width: 60, Height: 24}},
	}
	f := &fakeUIA{
		snaps:    []uia.Snapshot{snapOf(dialog...), snapOf(dialog...), win()},
		patterns: map[int32]map[int]bool{uia.PatternValue: {3: true}},
	}
	c := &Client{HWND: 42, UIA: f}
	st, err := c.AnswerDialog(map[string]string{"comment": "hi"}, "Allow")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.setValues) != 1 || f.setValues[0] != "hi" {
		t.Fatalf("setValues = %v", f.setValues)
	}
	if len(f.invoked) != 1 || f.invoked[0] != 4 {
		t.Fatalf("invoked = %v", f.invoked)
	}
	if st.Dialog != nil {
		t.Fatalf("dialog still reported: %+v", st.Dialog)
	}
}

func TestClientCheckboxState(t *testing.T) {
	dialog := []uia.Element{
		{Type: "window", Name: "Page - Microsoft Edge"},
		{Type: "group", Name: "Permission", ClassName: "dialog", Rect: uia.Rect{Width: 500, Height: 300}},
		{Type: "checkbox", Name: "Remember me", Rect: uia.Rect{X: 10, Y: 10, Width: 200, Height: 24}},
	}
	f := &fakeUIA{
		snaps:   []uia.Snapshot{snapOf(dialog...), snapOf(dialog...), win()},
		toggles: map[int]int{2: 0},
	}
	c := &Client{HWND: 42, UIA: f}
	if _, err := c.AnswerDialog(map[string]string{"remember": "true"}, ""); err != nil {
		t.Fatal(err)
	}
	if len(f.toggled) != 1 {
		t.Fatalf("toggled = %v", f.toggled)
	}
	// Already in the requested state: no toggle.
	f.toggled = nil
	f.n = 0
	if _, err := c.AnswerDialog(map[string]string{"remember": "true"}, ""); err != nil {
		t.Fatal(err)
	}
	if len(f.toggled) != 0 {
		t.Fatalf("toggled an already-checked box: %v", f.toggled)
	}
}

func TestClientActivateTabNotVerified(t *testing.T) {
	f := &fakeUIA{
		snaps:    []uia.Snapshot{snapOf(uia.Element{Type: "window", Name: "Edge"}, uia.Element{Type: "tabitem", Name: "Docs", ClassName: "EdgeTab"})},
		patterns: map[int32]map[int]bool{uia.PatternSelectionItem: {1: true}},
		selected: map[int]bool{1: false},
	}
	c := &Client{HWND: 42, UIA: f, verify: 100 * time.Millisecond}
	if _, err := c.ActivateTab("Docs", 0); err == nil || !strings.Contains(err.Error(), "was not selected") {
		t.Fatalf("err = %v", err)
	}
}

func TestClientTabsSelection(t *testing.T) {
	f := &fakeUIA{
		snaps:    []uia.Snapshot{snapOf(uia.Element{Type: "window"}, uia.Element{Type: "tabitem", Name: "A"}, uia.Element{Type: "tabitem", Name: "B"})},
		patterns: map[int32]map[int]bool{uia.PatternSelectionItem: {1: true, 2: true}},
		selected: map[int]bool{2: true},
	}
	tabs, err := (&Client{HWND: 42, UIA: f}).Tabs()
	if err != nil {
		t.Fatal(err)
	}
	if len(tabs) != 2 || tabs[0].Selected || !tabs[1].Selected {
		t.Fatalf("tabs = %+v", tabs)
	}
}
