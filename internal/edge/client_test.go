//go:build windows

package edge

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

	patterns    map[int32]map[int]bool
	values      map[int]string
	valueSeq    map[int][]string // per-read sequences, the last value repeats
	nval        map[int]int
	selected    map[int]bool
	focused     map[int]bool
	toggles     map[int]int
	toggleNoop  bool
	toggleLag   int
	lagLeft     map[int]int
	onSelect    func(int)
	setFocusErr error

	setValues []string
	invoked   []int
	toggled   []int
	order     []string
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
func (f *fakeUIA) Value(_ int64, i int) (string, error) {
	if !f.patterns[uia.PatternValue][i] {
		return "", errors.New("no ValuePattern")
	}
	if seq := f.valueSeq[i]; len(seq) > 0 {
		if f.nval == nil {
			f.nval = map[int]int{}
		}
		v := seq[f.nval[i]]
		if f.nval[i] < len(seq)-1 {
			f.nval[i]++
		}
		return v, nil
	}
	v, ok := f.values[i]
	if !ok {
		return "", errors.New("no scripted value")
	}
	return v, nil
}
func (f *fakeUIA) SetValue(_ int64, i int, v string) error {
	f.setValues = append(f.setValues, v)
	f.order = append(f.order, fmt.Sprintf("setvalue:%d", i))
	return nil
}
func (f *fakeUIA) Invoke(_ int64, i int) error { f.invoked = append(f.invoked, i); return nil }
func (f *fakeUIA) Select(_ int64, i int) error {
	if f.onSelect != nil {
		f.onSelect(i)
	}
	return nil
}
func (f *fakeUIA) IsSelected(_ int64, i int) bool { return f.selected[i] }
func (f *fakeUIA) SetFocus(int64, int) error      { return f.setFocusErr }
func (f *fakeUIA) HasKeyboardFocus(_ int64, i int) bool {
	return f.focused[i]
}
func (f *fakeUIA) ToggleState(_ int64, i int) (int, error) {
	if !f.patterns[uia.PatternToggle][i] {
		return -1, errors.New("no TogglePattern")
	}
	v := f.toggles[i]
	if f.lagLeft[i] > 0 { // the app updates the state a poll later
		f.lagLeft[i]--
		return 1 - v, nil
	}
	return v, nil
}
func (f *fakeUIA) Toggle(_ int64, i int) error {
	f.toggled = append(f.toggled, i)
	f.order = append(f.order, fmt.Sprintf("toggle:%d", i))
	if !f.toggleNoop {
		f.toggles[i] = 1 - f.toggles[i]
		if f.lagLeft == nil {
			f.lagLeft = map[int]int{}
		}
		f.lagLeft[i] = f.toggleLag
	}
	return nil
}

var snapSeq int64

func snapOf(elems ...uia.Element) uia.Snapshot {
	snapSeq++
	return uia.Snapshot{Token: snapSeq, HWND: 42, Elements: elems}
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
	f := &fakeUIA{snaps: []uia.Snapshot{snapOf(elems...)}, patterns: map[int32]map[int]bool{uia.PatternValue: {4: true}}}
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
		snaps:    []uia.Snapshot{snapOf(dialog...), snapOf(dialog...), win()},
		patterns: map[int32]map[int]bool{uia.PatternToggle: {2: true}},
		toggles:  map[int]int{2: 0},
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

func TestClientNavigateAlreadyThere(t *testing.T) {
	f := &fakeUIA{
		snaps:    []uia.Snapshot{win(omnibox())},
		patterns: map[int32]map[int]bool{uia.PatternValue: {1: true}},
		values:   map[int]string{1: "https://example.com"},
	}
	keys := 0
	c := &Client{HWND: 42, UIA: f, postKey: func(uintptr, uint16) error { keys++; return nil }}
	if _, err := c.Navigate("https://example.com"); err == nil || !strings.Contains(err.Error(), "already at") {
		t.Fatalf("err = %v", err)
	}
	if keys != 0 {
		t.Fatalf("Enter posted %d times for a no-op navigation", keys)
	}
}

func TestClientNavigateStableTypedURL(t *testing.T) {
	f := &fakeUIA{
		snaps:    []uia.Snapshot{win(omnibox(), document("Page A"))},
		patterns: map[int32]map[int]bool{uia.PatternValue: {1: true}},
		valueSeq: map[int][]string{1: {"old", "https://example.com"}},
		nval:     map[int]int{},
		focused:  map[int]bool{1: true},
	}
	c := &Client{HWND: 42, UIA: f, verify: 5 * time.Second, postKey: func(uintptr, uint16) error { return nil }}
	if _, err := c.Navigate("https://example.com"); err != nil {
		t.Fatalf("a stable typed URL should verify: %v", err)
	}
}

func TestClientAnswerDialogWaitsForClose(t *testing.T) {
	dialog := []uia.Element{
		{Type: "window", Name: "Page - Microsoft Edge"},
		{Type: "group", Name: "Permission", ClassName: "dialog", Rect: uia.Rect{Width: 500, Height: 300}},
		{Type: "edit", Name: "Comment", Rect: uia.Rect{X: 10, Y: 40, Width: 200, Height: 24}},
		{Type: "button", Name: "Allow", Rect: uia.Rect{X: 10, Y: 100, Width: 60, Height: 24}},
	}
	f := &fakeUIA{
		snaps: []uia.Snapshot{
			snapOf(dialog...), // field read
			snapOf(dialog...), // button read
			snapOf(dialog...), // still closing
			snapOf(dialog...), // still closing
			win(),             // gone
		},
		patterns: map[int32]map[int]bool{uia.PatternValue: {2: true}},
	}
	c := &Client{HWND: 42, UIA: f, verify: time.Second}
	st, err := c.AnswerDialog(map[string]string{"comment": "hi"}, "Allow")
	if err != nil {
		t.Fatalf("should wait for the dialog to close: %v", err)
	}
	if st.Dialog != nil {
		t.Fatalf("dialog = %+v", st.Dialog)
	}
}

func TestClientAnswerDialogStillOpen(t *testing.T) {
	dialog := []uia.Element{
		{Type: "window", Name: "Page - Microsoft Edge"},
		{Type: "group", Name: "Permission", ClassName: "dialog", Rect: uia.Rect{Width: 500, Height: 300}},
		{Type: "button", Name: "Allow", Rect: uia.Rect{X: 10, Y: 100, Width: 60, Height: 24}},
	}
	f := &fakeUIA{snaps: []uia.Snapshot{snapOf(dialog...)}} // never closes
	c := &Client{HWND: 42, UIA: f, verify: 300 * time.Millisecond}
	if _, err := c.AnswerDialog(nil, "Allow"); err == nil || !strings.Contains(err.Error(), "still open") {
		t.Fatalf("err = %v", err)
	}
}

func TestClientCheckboxNeverReachesState(t *testing.T) {
	dialog := []uia.Element{
		{Type: "window", Name: "Page - Microsoft Edge"},
		{Type: "group", Name: "Permission", ClassName: "dialog", Rect: uia.Rect{Width: 500, Height: 300}},
		{Type: "checkbox", Name: "Remember me", Rect: uia.Rect{X: 10, Y: 10, Width: 200, Height: 24}},
	}
	f := &fakeUIA{
		snaps:      []uia.Snapshot{snapOf(dialog...)},
		patterns:   map[int32]map[int]bool{uia.PatternToggle: {2: true}},
		toggles:    map[int]int{2: 0},
		toggleNoop: true, // the app ignores the toggle
	}
	c := &Client{HWND: 42, UIA: f}
	if _, err := c.AnswerDialog(map[string]string{"remember": "true"}, ""); err == nil || !strings.Contains(err.Error(), "did not reach") {
		t.Fatalf("err = %v", err)
	}
}

func TestClientAnswerDialogSecurityAtButton(t *testing.T) {
	elems := []uia.Element{
		{Type: "window", Name: "Page - Microsoft Edge"},
		{Type: "group", Name: "example.com", ClassName: "dialog", Rect: uia.Rect{Width: 500, Height: 300}},
		{Type: "edit", Name: "Password", Rect: uia.Rect{X: 10, Y: 40, Width: 200, Height: 24}},
		{Type: "button", Name: "OK", Rect: uia.Rect{X: 10, Y: 100, Width: 60, Height: 24}},
	}
	f := &fakeUIA{snaps: []uia.Snapshot{snapOf(elems...)}}
	c := &Client{HWND: 42, UIA: f}
	// No fields to fill: the check must still fire before pressing the button.
	if _, err := c.AnswerDialog(nil, "OK"); err == nil || !strings.Contains(err.Error(), "needs the user") {
		t.Fatalf("err = %v", err)
	}
	if len(f.invoked) != 0 {
		t.Fatalf("invoked %v on a security prompt", f.invoked)
	}
}

func TestClientActivateTabSuccess(t *testing.T) {
	f := &fakeUIA{
		snaps:    []uia.Snapshot{snapOf(uia.Element{Type: "window", Name: "Edge"}, uia.Element{Type: "tabitem", Name: "Docs", ClassName: "EdgeTab"})},
		patterns: map[int32]map[int]bool{uia.PatternSelectionItem: {1: true}},
		selected: map[int]bool{1: false},
	}
	f.onSelect = func(i int) { f.selected[i] = true }
	c := &Client{HWND: 42, UIA: f, verify: time.Second}
	st, err := c.ActivateTab("Docs", 0)
	if err != nil {
		t.Fatal(err)
	}
	if st.ActiveTab != "Docs" {
		t.Fatalf("status = %+v", st)
	}
}

func TestClientStatusActiveTab(t *testing.T) {
	f := &fakeUIA{
		snaps:    []uia.Snapshot{win(uia.Element{Type: "tabitem", Name: "A", ClassName: "EdgeTab"}, uia.Element{Type: "tabitem", Name: "B", ClassName: "EdgeTab"})},
		patterns: map[int32]map[int]bool{uia.PatternSelectionItem: {1: true, 2: true}},
		selected: map[int]bool{2: true},
	}
	st, err := (&Client{HWND: 42, UIA: f}).Status()
	if err != nil {
		t.Fatal(err)
	}
	if st.ActiveTab != "B" {
		t.Fatalf("active tab = %q, want B (the class hint says nothing)", st.ActiveTab)
	}
}

func TestClientCheckboxLag(t *testing.T) {
	dialog := []uia.Element{
		{Type: "window", Name: "Page - Microsoft Edge"},
		{Type: "group", Name: "Permission", ClassName: "dialog", Rect: uia.Rect{Width: 500, Height: 300}},
		{Type: "checkbox", Name: "Remember me", Rect: uia.Rect{X: 10, Y: 10, Width: 200, Height: 24}},
	}
	f := &fakeUIA{
		snaps:     []uia.Snapshot{snapOf(dialog...), win()},
		patterns:  map[int32]map[int]bool{uia.PatternToggle: {2: true}},
		toggles:   map[int]int{2: 0},
		toggleLag: 3, // the state only updates on a later poll
	}
	c := &Client{HWND: 42, UIA: f}
	if _, err := c.AnswerDialog(map[string]string{"remember": "true"}, ""); err != nil {
		t.Fatalf("should wait out the state lag: %v", err)
	}
}

func TestClientStatusTabHintFallback(t *testing.T) {
	// No SelectionItem: the class hint is all there is, and it is kept.
	f := &fakeUIA{
		snaps: []uia.Snapshot{win(uia.Element{Type: "tabitem", Name: "A", ClassName: "EdgeTab selected"})},
	}
	st, err := (&Client{HWND: 42, UIA: f}).Status()
	if err != nil {
		t.Fatal(err)
	}
	if st.ActiveTab != "A" {
		t.Fatalf("hint fallback = %q", st.ActiveTab)
	}
}

func TestClientFocusPostedClick(t *testing.T) {
	f := &fakeUIA{
		snaps:       []uia.Snapshot{win(omnibox(), document("Page A")), win(omnibox(), document("Page B"))},
		patterns:    map[int32]map[int]bool{uia.PatternValue: {1: true}},
		values:      map[int]string{1: "old"},
		focused:     map[int]bool{1: false},
		setFocusErr: errors.New("cannot set focus"),
	}
	clicked := 0
	c := &Client{HWND: 42, UIA: f, verify: 2 * time.Second, postKey: func(uintptr, uint16) error { return nil },
		postClick: func(_ uintptr, _, _ int32) error { clicked++; f.focused[1] = true; return nil }}
	if _, err := c.Navigate("https://example.com"); err != nil {
		t.Fatalf("posted click should recover focus: %v", err)
	}
	if clicked != 1 {
		t.Fatalf("clicked %d times", clicked)
	}
}

func TestClientFocusFailure(t *testing.T) {
	f := &fakeUIA{
		snaps:    []uia.Snapshot{win(omnibox())},
		patterns: map[int32]map[int]bool{uia.PatternValue: {1: true}},
		values:   map[int]string{1: "old"},
		focused:  map[int]bool{1: false},
	}
	c := &Client{HWND: 42, UIA: f, postClick: func(uintptr, int32, int32) error { return nil }}
	if _, err := c.Navigate("https://x"); err == nil || !strings.Contains(err.Error(), "could not focus") {
		t.Fatalf("err = %v", err)
	}
}

func TestClientAnswerDialogTwoFields(t *testing.T) {
	dialog := []uia.Element{
		{Type: "window", Name: "Page - Microsoft Edge"},
		{Type: "group", Name: "Permission", ClassName: "dialog", Rect: uia.Rect{Width: 500, Height: 300}},
		{Type: "edit", Name: "Zeta", Rect: uia.Rect{X: 10, Y: 40, Width: 200, Height: 24}},
		{Type: "checkbox", Name: "Alpha", Rect: uia.Rect{X: 10, Y: 70, Width: 200, Height: 24}},
	}
	f := &fakeUIA{
		snaps:    []uia.Snapshot{snapOf(dialog...), snapOf(dialog...), win()},
		patterns: map[int32]map[int]bool{uia.PatternValue: {2: true}, uia.PatternToggle: {3: true}},
		toggles:  map[int]int{3: 0},
	}
	c := &Client{HWND: 42, UIA: f}
	if _, err := c.AnswerDialog(map[string]string{"zeta": "v", "alpha": "true"}, ""); err != nil {
		t.Fatal(err)
	}
	// Field names are sorted, so Alpha (checkbox) is handled before Zeta (edit).
	if len(f.order) != 2 || f.order[0] != "toggle:3" || f.order[1] != "setvalue:2" {
		t.Fatalf("order = %v", f.order)
	}
}

func TestClientKeepDownloadOpensFlyout(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOUI_EDGE_DOWNLOAD_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "unsafe.rdp"), []byte("rdp"), 0o600); err != nil {
		t.Fatal(err)
	}
	closed := win(
		uia.Element{Type: "button", Name: "Downloads, file warning", ClassName: "ToolbarDownloadsButton"},
	)
	open := snapOf(
		uia.Element{Type: "window", Name: "Edge"},
		uia.Element{Type: "button", Name: "Open downloads folder"},
		uia.Element{Type: "listitem", Name: "unsafe.rdp could harm your device"},
		uia.Element{Type: "text", Name: "unsafe.rdp could harm your device"},
		uia.Element{Type: "button", Name: "Keep"},
		uia.Element{Type: "button", Name: "Delete"},
	)
	kept := snapOf(
		uia.Element{Type: "window", Name: "Edge"},
		uia.Element{Type: "button", Name: "Open downloads folder"},
		uia.Element{Type: "listitem", Name: "unsafe.rdp"},
		uia.Element{Type: "text", Name: "unsafe.rdp"},
		uia.Element{Type: "hyperlink", Name: "Open file"},
	)
	f := &fakeUIA{snaps: []uia.Snapshot{closed, open, kept}}
	c := &Client{HWND: 42, UIA: f, verify: time.Second}
	st, err := c.KeepDownload("unsafe.rdp")
	if err != nil {
		t.Fatal(err)
	}
	if !st.Open || len(st.Items) != 1 || st.Items[0].Warning {
		t.Fatalf("status = %+v", st)
	}
	if len(f.invoked) != 2 || f.invoked[0] != 1 || f.invoked[1] != 4 {
		t.Fatalf("invoked = %v", f.invoked)
	}
}

func TestClientKeepDownloadRequiresVisibleButton(t *testing.T) {
	f := &fakeUIA{snaps: []uia.Snapshot{win(document("Page"))}}
	c := &Client{HWND: 42, UIA: f}
	if _, err := c.KeepDownload("unsafe.rdp"); err == nil ||
		!strings.Contains(err.Error(), "not visible") {
		t.Fatalf("err = %v", err)
	}
}

func TestClientKeepDownloadFallsBackToPostedClick(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOUI_EDGE_DOWNLOAD_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "allowed.rdp"), []byte("rdp"), 0o600); err != nil {
		t.Fatal(err)
	}
	open := snapOf(
		uia.Element{Type: "window", Name: "Downloads"},
		uia.Element{Type: "button", Name: "Open downloads folder"},
		uia.Element{Type: "listitem", Name: "allowed.rdp could harm your device", Rect: uia.Rect{X: 10, Y: 10, Width: 200, Height: 100}},
		uia.Element{Type: "text", Name: "allowed.rdp could harm your device", Rect: uia.Rect{X: 20, Y: 20, Width: 180, Height: 40}},
		uia.Element{Type: "button", Name: "Keep", Rect: uia.Rect{X: 20, Y: 70, Width: 40, Height: 20}},
	)
	kept := snapOf(
		uia.Element{Type: "window", Name: "Downloads"},
		uia.Element{Type: "button", Name: "Open downloads folder"},
		uia.Element{Type: "listitem", Name: "allowed.rdp", Rect: uia.Rect{X: 10, Y: 10, Width: 200, Height: 80}},
		uia.Element{Type: "text", Name: "allowed.rdp", Rect: uia.Rect{X: 20, Y: 20, Width: 180, Height: 20}},
		uia.Element{Type: "hyperlink", Name: "Open file", Rect: uia.Rect{X: 20, Y: 50, Width: 80, Height: 20}},
	)
	f := &fakeUIA{snaps: []uia.Snapshot{open, open, open, open, open, kept}}
	clicks := 0
	c := &Client{
		HWND: 42, UIA: f, verify: 500 * time.Millisecond,
		postClick: func(_ uintptr, _, _ int32) error {
			clicks++
			return nil
		},
	}
	st, err := c.KeepDownloadMatching(DownloadMatch{Extensions: []string{".rdp"}})
	if err != nil {
		t.Fatal(err)
	}
	if clicks != 1 || len(f.invoked) != 1 {
		t.Fatalf("fallbacks: clicks=%d invokes=%v", clicks, f.invoked)
	}
	if len(st.Items) != 1 || len(st.Items[0].Actions) != 1 || st.Items[0].Actions[0] != "Open file" {
		t.Fatalf("not reliably verified as kept: %+v", st)
	}
}
