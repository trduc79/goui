//go:build windows

package edge

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"goui/internal/envx"
	"goui/internal/uia"
	"goui/internal/w32"
)

// UIADriver is the UI Automation surface the Edge client uses. *uia.Client
// implements it; tests provide a fake.
type UIADriver interface {
	Snapshot(hwnd uintptr) (uia.Snapshot, error)
	HasPattern(token int64, index int, patternID int32) bool
	Value(token int64, index int) (string, error)
	SetValue(token int64, index int, value string) error
	Invoke(token int64, index int) error
	Select(token int64, index int) error
	IsSelected(token int64, index int) bool
	SetFocus(token int64, index int) error
	HasKeyboardFocus(token int64, index int) bool
	Toggle(token int64, index int) error
	ToggleState(token int64, index int) (int, error)
}

var _ UIADriver = (*uia.Client)(nil)

// Client drives one Edge window through UI Automation.
type Client struct {
	HWND uintptr
	UIA  UIADriver

	verify    time.Duration                       // overrides action verification bounds in tests
	postKey   func(hwnd uintptr, vk uint16) error // overrides posted input in tests
	postText  func(hwnd uintptr, text string) error
	postClick func(hwnd uintptr, x, y int32) error
}

// key posts a key to the window (real in production, recorded in tests).
func (c *Client) key(vk uint16) error {
	if c.postKey != nil {
		return c.postKey(c.HWND, vk)
	}
	return w32.SendKeyBackground(c.HWND, vk, false)
}

// text posts characters to the window.
func (c *Client) text(s string) error {
	if c.postText != nil {
		return c.postText(c.HWND, s)
	}
	return w32.PostText(c.HWND, s, false)
}

// wait returns the verification bound: the test override or def.
func (c *Client) wait(def time.Duration) time.Duration {
	if c.verify > 0 {
		return c.verify
	}
	return def
}

// New attaches to an Edge window (hwnd, or the best Edge window when zero).
func New(hwnd uintptr) (*Client, error) {
	h, err := FindWindow(hwnd)
	if err != nil {
		return nil, err
	}
	return &Client{HWND: h, UIA: uia.NewClient()}, nil
}

// Close releases the UIA client.
func (c *Client) Close() {
	if c != nil {
		if real, ok := c.UIA.(*uia.Client); ok {
			real.Close()
		}
	}
}

func (c *Client) snapshot() (uia.Snapshot, error) {
	if c == nil || c.UIA == nil {
		return uia.Snapshot{}, errors.New("Edge client is closed")
	}
	return c.UIA.Snapshot(c.HWND)
}

func (c *Client) keepMinimizedForAutomation() func() {
	if c == nil || c.HWND == 0 || !w32.IsIconic(c.HWND) {
		return func() {}
	}
	foreground := w32.RootWindow(w32.GetForegroundWindow())
	w32.ShowWindow(c.HWND, w32.SW_SHOWNOACTIVATE)
	time.Sleep(300 * time.Millisecond)
	return func() {
		w32.ShowWindow(c.HWND, w32.SW_SHOWMIN)
		if foreground != 0 && foreground != w32.RootWindow(c.HWND) &&
			w32.RootWindow(w32.GetForegroundWindow()) == w32.RootWindow(c.HWND) {
			_ = w32.EnsureForeground(foreground, time.Second)
		}
	}
}

func elementCenter(r uia.Rect) w32.POINT {
	return w32.POINT{X: r.X + r.Width/2, Y: r.Y + r.Height/2}
}

// focusElement puts keyboard focus on a snapshot element: UIA SetFocus first,
// then a posted click, confirming keyboard focus either way.
func (c *Client) focusElement(snap uia.Snapshot, idx int) error {
	e := snap.Elements[idx]
	if e.Rect.Width <= 0 || e.Rect.Height <= 0 {
		return fmt.Errorf("%q has no clickable area", e.Name)
	}
	if err := c.UIA.SetFocus(snap.Token, idx); err == nil && c.UIA.HasKeyboardFocus(snap.Token, idx) {
		return nil
	}
	pt := elementCenter(e.Rect)
	if c.postClick != nil { // tests receive screen coordinates
		if err := c.postClick(c.HWND, pt.X, pt.Y); err != nil {
			return err
		}
	} else {
		pos, err := w32.ScreenToClient(c.HWND, pt)
		if err != nil {
			return err
		}
		if err := w32.PostMouseClick(c.HWND, pos.X, pos.Y, "left", false); err != nil {
			return err
		}
	}
	time.Sleep(120 * time.Millisecond)
	if !c.UIA.HasKeyboardFocus(snap.Token, idx) {
		// Never type into whatever happens to have focus instead.
		return fmt.Errorf("could not focus %q", e.Name)
	}
	return nil
}

func (c *Client) clickElement(snap uia.Snapshot, idx int) error {
	hwnd := uintptr(snap.HWND)
	e := snap.Elements[idx]
	if e.Offscreen || e.Disabled || e.Rect.Width <= 0 || e.Rect.Height <= 0 {
		return fmt.Errorf("%q is unavailable", e.Name)
	}
	pt := elementCenter(e.Rect)
	if c.postClick != nil {
		return c.postClick(hwnd, pt.X, pt.Y)
	}
	pos, err := w32.ScreenToClient(hwnd, pt)
	if err != nil {
		return err
	}
	return w32.PostMouseClick(hwnd, pos.X, pos.Y, "left", false)
}

func (c *Client) downloadsSnapshot() (uia.Snapshot, error) {
	main := w32.RootWindow(c.HWND)
	pid := w32.WindowPID(main)
	for _, w := range Windows() {
		popup := w32.RootWindow(w.HWND)
		if popup == main || w32.WindowPID(popup) != pid {
			continue
		}
		snap, err := c.UIA.Snapshot(popup)
		if err != nil || !parseDownloads(snap).Open {
			continue
		}
		return snap, nil
	}
	return c.snapshot()
}

func (c *Client) statusFrom(snap uia.Snapshot) Status {
	st := parseStatus(snap)
	st.HWND = uint64(snap.HWND)
	if idx := findOmnibox(snap.Elements); idx >= 0 && c.UIA.HasPattern(snap.Token, idx, uia.PatternValue) {
		if v, err := c.UIA.Value(snap.Token, idx); err == nil {
			st.URL = v
		}
	}
	// SelectionItem is authoritative for the active tab: Edge's tab classes
	// do not carry the selected state.
	for _, tab := range parseTabs(snap.Elements) {
		if c.UIA.HasPattern(snap.Token, tab.index, uia.PatternSelectionItem) && c.UIA.IsSelected(snap.Token, tab.index) {
			st.ActiveTab = tab.Name
			break
		}
	}
	if st.PageTitle == "" {
		st.PageTitle = st.ActiveTab // tab labels carry the page title
	}
	return st
}

// Status describes the window: title, active tab, omnibox text, page title and
// any open dialog.
func (c *Client) Status() (Status, error) {
	snap, err := c.downloadsSnapshot()
	if err != nil {
		return Status{}, err
	}
	return c.statusFrom(snap), nil
}

// Tabs lists the tab strip with the authoritative selected state.
func (c *Client) Tabs() ([]Tab, error) {
	snap, err := c.snapshot()
	if err != nil {
		return nil, err
	}
	tabs := parseTabs(snap.Elements)
	for i := range tabs {
		if c.UIA.HasPattern(snap.Token, tabs[i].index, uia.PatternSelectionItem) {
			tabs[i].Selected = c.UIA.IsSelected(snap.Token, tabs[i].index)
		}
	}
	return tabs, nil
}

// ActivateTab selects a tab by name (index is 1-based when > 0) and verifies it
// became the selected tab.
func (c *Client) ActivateTab(name string, index int) (Status, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	snap, err := c.snapshot()
	if err != nil {
		return Status{}, err
	}
	tab, err := findTab(parseTabs(snap.Elements), name, index)
	if err != nil {
		return Status{}, err
	}
	selected := tab.Selected
	if c.UIA.HasPattern(snap.Token, tab.index, uia.PatternSelectionItem) {
		selected = c.UIA.IsSelected(snap.Token, tab.index)
	}
	if !selected {
		if err := c.UIA.Select(snap.Token, tab.index); err != nil {
			return Status{}, fmt.Errorf("activate tab %q: %w", tab.Name, err)
		}
		deadline := time.Now().Add(c.wait(2 * time.Second))
		for {
			time.Sleep(200 * time.Millisecond)
			fresh, err := c.snapshot()
			if err != nil {
				continue
			}
			for _, tb := range parseTabs(fresh.Elements) {
				if strings.EqualFold(tb.Name, tab.Name) &&
					c.UIA.HasPattern(fresh.Token, tb.index, uia.PatternSelectionItem) &&
					c.UIA.IsSelected(fresh.Token, tb.index) {
					return c.statusFrom(fresh), nil
				}
			}
			if time.Now().After(deadline) {
				return Status{}, fmt.Errorf("tab %q was not selected", tab.Name)
			}
		}
	}
	return c.Status()
}

// Navigate puts url in the address bar and presses Enter, then waits for a
// page-title change or for the omnibox to show something other than the typed
// text (a commit or redirect). Repeating the current URL therefore times out.
func (c *Client) Navigate(url string) (Status, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	snap, err := c.snapshot()
	if err != nil {
		return Status{}, err
	}
	idx := findOmnibox(snap.Elements)
	if idx < 0 {
		return Status{}, errors.New("Edge address bar not found")
	}
	before := c.statusFrom(snap)
	if strings.EqualFold(strings.TrimSpace(before.URL), strings.TrimSpace(url)) {
		return before, fmt.Errorf("already at %q; nothing to navigate", url)
	}
	hasValue := c.UIA.HasPattern(snap.Token, idx, uia.PatternValue)

	if err := c.focusElement(snap, idx); err != nil {
		return Status{}, err
	}
	if hasValue {
		if err := c.UIA.SetValue(snap.Token, idx, url); err != nil {
			return Status{}, fmt.Errorf("set address bar: %w", err)
		}
	} else if err := c.text(url); err != nil {
		return Status{}, err
	}
	time.Sleep(120 * time.Millisecond)
	if err := c.key(w32.VK_RETURN); err != nil {
		return Status{}, err
	}
	target := strings.TrimSpace(url)
	stableURL, stableCount := "", 0
	deadline := time.Now().Add(c.wait(5 * time.Second))
	var st Status
	for time.Now().Before(deadline) {
		time.Sleep(300 * time.Millisecond)
		if st, err = c.Status(); err != nil {
			continue
		}
		// A real change: the page or window title moved, or the omnibox left
		// both the typed text and its previous value (a commit or redirect).
		if (st.PageTitle != "" && !strings.EqualFold(st.PageTitle, before.PageTitle)) ||
			(st.WindowTitle != "" && !strings.EqualFold(st.WindowTitle, before.WindowTitle)) ||
			(st.URL != "" && !strings.EqualFold(st.URL, target) && !strings.EqualFold(st.URL, before.URL)) {
			return st, nil
		}
		// The committed URL may be exactly what was typed (or the title may not
		// change for an SPA): accept the typed URL once it stayed stable for
		// about 1.5s after Enter. Focus was verified, so Enter went to the
		// omnibox; this trades a false success on a broken Enter for not failing
		// real same-title navigations.
		if st.URL != "" && strings.EqualFold(st.URL, target) {
			if strings.EqualFold(stableURL, st.URL) {
				stableCount++
			} else {
				stableURL, stableCount = st.URL, 1
			}
			if stableCount >= 5 {
				return st, nil
			}
		}
	}
	return st, fmt.Errorf("navigation to %q was not verified", url)
}

// Dialog reads the open modal prompt, if any.
func (c *Client) Dialog() (*Dialog, error) {
	snap, err := c.snapshot()
	if err != nil {
		return nil, err
	}
	return parseDialog(snap.Elements), nil
}

// Downloads reads Edge's native Downloads flyout when it is open.
func (c *Client) Downloads() (DownloadsStatus, error) {
	snap, err := c.snapshot()
	if err != nil {
		return DownloadsStatus{}, err
	}
	return parseDownloads(snap), nil
}

func downloadDirectory() (string, error) {
	if dir, _, ok := envx.Lookup("GOUI_EDGE_DOWNLOAD_DIR"); ok {
		return filepath.Clean(dir), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate Edge Downloads folder: %w", err)
	}
	return filepath.Join(home, "Downloads"), nil
}

func downloadFileExists(name string) (bool, error) {
	name = cleanDownloadName(name)
	if name == "" || filepath.Base(name) != name {
		return false, fmt.Errorf("download name %q is not a file basename", name)
	}
	dir, err := downloadDirectory()
	if err != nil {
		return false, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, fmt.Errorf("read Edge Downloads folder: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(entry.Name(), name) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return false, fmt.Errorf("stat downloaded file %q: %w", name, err)
		}
		return info.Size() > 0, nil
	}
	return false, nil
}

func markSaved(status DownloadsStatus) (DownloadsStatus, error) {
	for i := range status.Items {
		if status.Items[i].Warning {
			continue
		}
		saved, err := downloadFileExists(status.Items[i].Name)
		if err != nil {
			return status, err
		}
		status.Items[i].Saved = saved
	}
	return status, nil
}

func verifySavedDownload(status DownloadsStatus, name string) (DownloadsStatus, bool, error) {
	status, err := markSaved(status)
	if err != nil {
		return status, false, err
	}
	target := strings.ToLower(cleanDownloadName(name))
	for _, item := range status.Items {
		if item.Warning {
			continue
		}
		if strings.EqualFold(cleanDownloadName(item.Name), target) && item.Saved {
			return status, true, nil
		}
	}
	return status, false, nil
}

// KeepDownload opens the native Downloads flyout when necessary and approves
// the one blocked download matching name. A blank name is accepted only when
// exactly one download offers Keep.
func (c *Client) KeepDownload(name string) (DownloadsStatus, error) {
	return c.KeepDownloadMatching(DownloadMatch{File: name})
}

// KeepDownloadMatching opens the native Downloads flyout when necessary and
// approves the one blocked download accepted by match.
func (c *Client) KeepDownloadMatching(match DownloadMatch) (DownloadsStatus, error) {
	match, err := downloadMatchDefaults(match)
	if err != nil {
		return DownloadsStatus{}, err
	}
	restore := c.keepMinimizedForAutomation()
	defer restore()

	snap, err := c.snapshot()
	if err != nil {
		return DownloadsStatus{}, err
	}
	downloads := parseDownloads(snap)
	if !downloads.Open {
		idx := downloadsToolbarButton(snap.Elements)
		if idx < 0 {
			return downloads, errors.New("Downloads button is not visible; Edge shows it after a download starts or is blocked")
		}
		if err := c.UIA.Invoke(snap.Token, idx); err != nil {
			if clickErr := c.clickElement(snap, idx); clickErr != nil {
				return downloads, fmt.Errorf("open Downloads: invoke: %v; posted click: %w", err, clickErr)
			}
		}
		deadline := time.Now().Add(c.wait(2 * time.Second))
		for {
			time.Sleep(150 * time.Millisecond)
			snap, err = c.downloadsSnapshot()
			if err != nil {
				return DownloadsStatus{}, err
			}
			downloads = parseDownloads(snap)
			if downloads.Open {
				break
			}
			if time.Now().After(deadline) {
				return downloads, errors.New("Downloads flyout did not open")
			}
		}
	}

	download, err := findKeepDownloadMatching(downloads.Items, match)
	if err != nil {
		return downloads, err
	}
	if err := c.UIA.Invoke(snap.Token, download.keepIdx); err != nil {
		return downloads, fmt.Errorf("keep %q: %w", download.Name, err)
	}
	kept := func(snap uia.Snapshot) (DownloadsStatus, bool, error) {
		status := parseDownloads(snap)
		matches, err := matchingKeepDownloads(status.Items, DownloadMatch{File: cleanDownloadName(download.Name)})
		if err != nil {
			return status, false, err
		}
		return status, len(matches) == 0, nil
	}

	deadline := time.Now().Add(c.wait(2 * time.Second))
	for {
		time.Sleep(150 * time.Millisecond)
		fresh, err := c.downloadsSnapshot()
		if err != nil {
			return DownloadsStatus{}, err
		}
		status, done, err := kept(fresh)
		if err != nil {
			return status, err
		}
		if done {
			return c.waitForSaved(status, download.Name)
		}
		if time.Now().After(deadline) {
			if err := c.clickElement(fresh, download.keepIdx); err != nil {
				return status, fmt.Errorf("post click Keep for %q: %w", download.Name, err)
			}
			deadline = time.Now().Add(c.wait(2 * time.Second))
			for {
				time.Sleep(150 * time.Millisecond)
				fresh, err = c.downloadsSnapshot()
				if err != nil {
					return DownloadsStatus{}, err
				}
				status, done, err = kept(fresh)
				if err != nil {
					return status, err
				}
				if done {
					return c.waitForSaved(status, download.Name)
				}
				if time.Now().After(deadline) {
					return status, fmt.Errorf("download %q still offers Keep after Invoke and posted click", download.Name)
				}
			}
		}
	}
}

func (c *Client) waitForSaved(status DownloadsStatus, name string) (DownloadsStatus, error) {
	deadline := time.Now().Add(c.wait(5 * time.Second))
	for {
		status, saved, err := verifySavedDownload(status, name)
		if err != nil {
			return status, err
		}
		if saved {
			return status, nil
		}
		if time.Now().After(deadline) {
			return status, fmt.Errorf("download %q left the warning state but was not found in the Edge Downloads folder", cleanDownloadName(name))
		}
		time.Sleep(150 * time.Millisecond)
		fresh, err := c.snapshot()
		if err != nil {
			return status, err
		}
		status = parseDownloads(fresh)
	}
}

// AnswerDialog fills fields by name and invokes a button. It re-reads the
// dialog before every field and refuses security prompts (credentials,
// certificates) at any step: those are returned for the user.
func (c *Client) AnswerDialog(values map[string]string, button string) (Status, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	names := make([]string, 0, len(values))
	for k := range values {
		names = append(names, k)
	}
	sort.Strings(names) // deterministic when names overlap

	for _, name := range names {
		snap, err := c.snapshot()
		if err != nil {
			return Status{}, err
		}
		d := parseDialog(snap.Elements)
		if d == nil {
			return Status{}, fmt.Errorf("no dialog is open to fill %q", name)
		}
		if d.Security {
			return c.statusFrom(snap), securityError(d)
		}
		f, err := findField(d, name)
		if err != nil {
			return Status{}, err
		}
		if f.Type == "checkbox" {
			if err := c.toggleCheckbox(snap, f, values[name]); err != nil {
				return Status{}, err
			}
			continue
		}
		if c.UIA.HasPattern(snap.Token, f.index, uia.PatternValue) {
			if err := c.UIA.SetValue(snap.Token, f.index, values[name]); err != nil {
				return Status{}, fmt.Errorf("fill %q: %w", f.Name, err)
			}
		} else {
			if err := c.focusElement(snap, f.index); err != nil {
				return Status{}, err
			}
			if err := c.text(values[name]); err != nil {
				return Status{}, err
			}
		}
		time.Sleep(150 * time.Millisecond)
	}

	if button != "" {
		snap, err := c.snapshot()
		if err != nil {
			return Status{}, err
		}
		d := parseDialog(snap.Elements)
		if d == nil {
			return Status{}, fmt.Errorf("the dialog closed before pressing %q", button)
		}
		if d.Security {
			return c.statusFrom(snap), securityError(d)
		}
		idx, err := findButton(d, button)
		if err != nil {
			return Status{}, err
		}
		if err := c.UIA.Invoke(snap.Token, idx); err != nil {
			return Status{}, fmt.Errorf("press %q: %w", button, err)
		}
	}

	deadline := time.Now().Add(c.wait(2 * time.Second))
	for {
		time.Sleep(200 * time.Millisecond)
		st, err := c.Status()
		if err != nil {
			return Status{}, err
		}
		if button == "" || st.Dialog == nil {
			return st, nil
		}
		if time.Now().After(deadline) {
			return st, fmt.Errorf("a dialog is still open after pressing %q", button)
		}
	}
}

func securityError(d *Dialog) error {
	return fmt.Errorf("the prompt needs the user (%s): it asks for credentials or trust",
		strings.TrimSpace(d.Title+" "+d.Text))
}

func (c *Client) toggleCheckbox(snap uia.Snapshot, f Field, value string) error {
	var want int
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "1", "on", "yes", "checked":
		want = 1
	case "false", "0", "off", "no", "unchecked":
		want = 0
	default:
		return fmt.Errorf("checkbox %q wants true/false, got %q", f.Name, value)
	}
	state, err := c.UIA.ToggleState(snap.Token, f.index)
	if err != nil {
		return fmt.Errorf("read checkbox %q: %w", f.Name, err)
	}
	if state == want {
		return nil
	}
	if err := c.UIA.Toggle(snap.Token, f.index); err != nil {
		return fmt.Errorf("toggle checkbox %q: %w", f.Name, err)
	}
	for i := 0; i < 10; i++ {
		time.Sleep(50 * time.Millisecond)
		if state, err := c.UIA.ToggleState(snap.Token, f.index); err == nil && state == want {
			return nil
		}
	}
	return fmt.Errorf("checkbox %q did not reach the requested state", f.Name)
}

func findField(d *Dialog, name string) (Field, error) {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return Field{}, errors.New("field name is required")
	}
	for _, f := range d.Fields {
		if strings.EqualFold(f.Name, strings.TrimSpace(name)) {
			return f, nil
		}
	}
	var matches []Field
	for _, f := range d.Fields {
		if strings.Contains(strings.ToLower(f.Name), n) {
			matches = append(matches, f)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return Field{}, fmt.Errorf("dialog has no field %q (fields: %s)", name, fieldNames(d))
	default:
		return Field{}, fmt.Errorf("field %q is ambiguous; use a more specific name (fields: %s)", name, fieldNames(d))
	}
}

func fieldNames(d *Dialog) string {
	names := make([]string, len(d.Fields))
	for i, f := range d.Fields {
		names[i] = f.Name
	}
	return strings.Join(names, ", ")
}

func findButton(d *Dialog, name string) (int, error) {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return -1, errors.New("button name is required")
	}
	for i, b := range d.Buttons {
		if strings.EqualFold(b, strings.TrimSpace(name)) {
			return d.buttonIdx[i], nil
		}
	}
	var idx []int
	for i, b := range d.Buttons {
		if strings.Contains(strings.ToLower(b), n) {
			idx = append(idx, d.buttonIdx[i])
		}
	}
	switch len(idx) {
	case 1:
		return idx[0], nil
	case 0:
		return -1, fmt.Errorf("dialog has no button %q (buttons: %s)", name, strings.Join(d.Buttons, ", "))
	default:
		return -1, fmt.Errorf("button %q is ambiguous (buttons: %s)", name, strings.Join(d.Buttons, ", "))
	}
}
