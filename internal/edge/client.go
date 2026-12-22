//go:build windows

package edge

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"goui/internal/uia"
	"goui/internal/w32"
)

// Client drives one Edge window through UI Automation.
type Client struct {
	HWND uintptr
	UIA  *uia.Client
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
	if c != nil && c.UIA != nil {
		c.UIA.Close()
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

// postFocusClick focuses an element with a posted left click.
func (c *Client) postFocusClick(r uia.Rect) error {
	pos, err := w32.ScreenToClient(c.HWND, elementCenter(r))
	if err != nil {
		return err
	}
	return w32.PostMouseClick(c.HWND, pos.X, pos.Y, "left", false)
}

func (c *Client) statusFrom(snap uia.Snapshot) Status {
	st := parseStatus(snap)
	st.HWND = uint64(snap.HWND)
	if idx := findOmnibox(snap.Elements); idx >= 0 && c.UIA.HasPattern(snap.Token, idx, uia.PatternValue) {
		if v, err := c.UIA.Value(snap.Token, idx); err == nil {
			st.URL = v
		}
	}
	return st
}

// Status describes the window: title, active tab, omnibox text, page title and
// any open dialog.
func (c *Client) Status() (Status, error) {
	snap, err := c.snapshot()
	if err != nil {
		return Status{}, err
	}
	return c.statusFrom(snap), nil
}

// Tabs lists the tab strip.
func (c *Client) Tabs() ([]Tab, error) {
	snap, err := c.snapshot()
	if err != nil {
		return nil, err
	}
	return parseTabs(snap.Elements), nil
}

// ActivateTab selects a tab by name (index is 1-based when > 0).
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
	if !tab.Selected {
		if err := c.UIA.Select(snap.Token, tab.index); err != nil {
			return Status{}, fmt.Errorf("activate tab %q: %w", tab.Name, err)
		}
		time.Sleep(400 * time.Millisecond)
	}
	return c.Status()
}

// Navigate puts url in the address bar and presses Enter, then waits until the
// omnibox or page title changes. It returns an error when nothing changed.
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
	beforeURL, beforeTitle := "", ""
	hasValue := c.UIA.HasPattern(snap.Token, idx, uia.PatternValue)
	if hasValue {
		beforeURL, _ = c.UIA.Value(snap.Token, idx)
	}
	beforeTitle = pageTitle(snap.Elements)

	if err := c.postFocusClick(snap.Elements[idx].Rect); err != nil {
		return Status{}, err
	}
	time.Sleep(120 * time.Millisecond)
	if hasValue {
		if err := c.UIA.SetValue(snap.Token, idx, url); err != nil {
			return Status{}, fmt.Errorf("set address bar: %w", err)
		}
	} else if err := w32.PostText(c.HWND, url, false); err != nil {
		return Status{}, err
	}
	time.Sleep(120 * time.Millisecond)
	if err := w32.SendKeyBackground(c.HWND, w32.VK_RETURN, false); err != nil {
		return Status{}, err
	}
	deadline := time.Now().Add(5 * time.Second)
	var st Status
	for time.Now().Before(deadline) {
		time.Sleep(300 * time.Millisecond)
		if st, err = c.Status(); err != nil {
			continue
		}
		if (st.URL != "" && !strings.EqualFold(st.URL, beforeURL)) ||
			(st.PageTitle != "" && st.PageTitle != beforeTitle) {
			return st, nil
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

// AnswerDialog fills fields by name and invokes a button. It refuses security
// prompts (credentials, certificates): those are returned for the user.
func (c *Client) AnswerDialog(values map[string]string, button string) (Status, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	snap, err := c.snapshot()
	if err != nil {
		return Status{}, err
	}
	d := parseDialog(snap.Elements)
	if d == nil {
		return Status{}, errors.New("no dialog is open in the Edge window")
	}
	if d.Security {
		return c.statusFrom(snap), fmt.Errorf("the prompt needs the user (%s): it asks for credentials or trust", strings.TrimSpace(d.Title+" "+d.Text))
	}
	for name, value := range values {
		f, err := findField(d, name)
		if err != nil {
			return Status{}, err
		}
		if c.UIA.HasPattern(snap.Token, f.index, uia.PatternValue) {
			if err := c.UIA.SetValue(snap.Token, f.index, value); err != nil {
				return Status{}, fmt.Errorf("fill %q: %w", f.Name, err)
			}
			continue
		}
		if err := c.postFocusClick(snap.Elements[f.index].Rect); err != nil {
			return Status{}, err
		}
		time.Sleep(80 * time.Millisecond)
		if err := w32.PostText(c.HWND, value, false); err != nil {
			return Status{}, err
		}
	}
	if button != "" {
		idx, err := findButton(d, button)
		if err != nil {
			return Status{}, err
		}
		if err := c.UIA.Invoke(snap.Token, idx); err != nil {
			return Status{}, fmt.Errorf("press %q: %w", button, err)
		}
	}
	time.Sleep(500 * time.Millisecond)
	return c.Status()
}

func findField(d *Dialog, name string) (Field, error) {
	n := strings.ToLower(strings.TrimSpace(name))
	for _, f := range d.Fields {
		if strings.Contains(strings.ToLower(f.Name), n) {
			return f, nil
		}
	}
	return Field{}, fmt.Errorf("dialog has no field %q (fields: %s)", name, fieldNames(d))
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
	for i, b := range d.Buttons {
		if strings.EqualFold(b, name) || strings.Contains(strings.ToLower(b), n) {
			return d.buttonIdx[i], nil
		}
	}
	return -1, fmt.Errorf("dialog has no button %q (buttons: %s)", name, strings.Join(d.Buttons, ", "))
}
