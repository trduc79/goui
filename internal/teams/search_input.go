//go:build windows

package teams

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"goui/internal/uia"
	"goui/internal/w32"
)

// Search modes. SearchAuto (the default) tries the background way first and uses
// the foreground way only when the background one is not safe or did not work.
const (
	SearchAuto       = "auto"
	SearchBackground = "background"
	SearchForeground = "foreground"
)

const searchBoxID = "ms-searchux-input"

func (c *Client) searchMode() string {
	switch c.SearchMode {
	case SearchBackground, SearchForeground:
		return c.SearchMode
	}
	return SearchAuto
}

func searchBoxIndex(snap uia.Snapshot) int {
	for i, e := range snap.Elements {
		if e.Type == "combobox" && e.AutomationID == searchBoxID {
			return i
		}
	}
	return -1
}

// renderWindow returns the Chromium widget of the Teams window, which takes the
// posted key messages.
func (c *Client) renderWindow() uintptr {
	var render uintptr
	w32.EnumChildren(c.HWND, func(h uintptr) bool {
		if render == 0 && w32.ClassName(h) == "Chrome_RenderWidgetHostHWND" {
			render = h
		}
		return true
	})
	return render
}

// enterSearch puts query in the search box and starts the search. It returns a
// function that undoes what it changed (the foreground window), to call when the
// search has been read.
func (c *Client) enterSearch(query string) (func(), error) {
	mode := c.searchMode()
	if mode != SearchForeground {
		err := c.searchInBackground(query)
		if err == nil {
			return func() {}, nil
		}
		if mode == SearchBackground {
			return nil, fmt.Errorf("background search: %w", err)
		}
	}
	return c.searchInForeground(query)
}

// searchInBackground runs the search without Teams ever coming forward. A posted
// mouse click puts the keyboard focus in the search box (Chromium takes it even
// in an inactive window), the query is posted as characters and Enter as a key.
// Every step that could land in the wrong place waits for the search box to
// report the keyboard focus first, so nothing is typed or sent elsewhere.
func (c *Client) searchInBackground(query string) error {
	snap, err := c.snapshot()
	if err != nil {
		return err
	}
	idx := searchBoxIndex(snap)
	if idx < 0 {
		return errors.New("Teams search box not found")
	}
	render := c.renderWindow()
	if render == 0 {
		return errors.New("Teams render window not found")
	}
	previous := ""
	if c.UIA.HasPattern(snap.Token, idx, uia.PatternValue) {
		previous, _ = c.UIA.Value(snap.Token, idx)
	}
	undo := func() {
		s, e := c.snapshot()
		if e != nil {
			return
		}
		if i := searchBoxIndex(s); i >= 0 {
			_ = c.UIA.SetValue(s.Token, i, previous)
		}
	}
	// Start from an empty box.
	if previous != "" {
		if b := buttonIndex(snap, "Clear query"); b >= 0 {
			_ = c.clickElement(snap, b)
			time.Sleep(400 * time.Millisecond)
		}
	}
	r := snap.Elements[idx].Rect
	pt, err := w32.ScreenToClient(render, w32.POINT{X: r.X + r.Width/2, Y: r.Y + r.Height/2})
	if err != nil {
		undo()
		return err
	}
	if err := w32.PostMouseClick(render, pt.X, pt.Y, "left", false); err != nil {
		undo()
		return err
	}
	focused := func() bool {
		for i := 0; i < 8; i++ {
			if c.UIA.HasKeyboardFocus(snap.Token, idx) {
				return true
			}
			time.Sleep(200 * time.Millisecond)
		}
		return false
	}
	if !focused() {
		undo()
		return errors.New("the search box did not take the keyboard focus; nothing was typed")
	}
	if err := w32.PostText(render, query, false); err != nil {
		undo()
		return err
	}
	typed := false
	for i := 0; i < 8 && !typed; i++ {
		time.Sleep(200 * time.Millisecond)
		v, _ := c.UIA.Value(snap.Token, idx)
		typed = v == query
	}
	if !typed || !c.UIA.HasKeyboardFocus(snap.Token, idx) {
		undo()
		return errors.New("the search text did not arrive in the search box")
	}
	if err := w32.SendKeyBackground(render, w32.VK_RETURN, false); err != nil {
		undo()
		return err
	}
	if s, err := c.waitFor(5*time.Second, func(s uia.Snapshot) bool { return len(searchTabs(s.Elements)) > 0 }); err != nil || len(searchTabs(s.Elements)) == 0 {
		undo()
		return errors.New("Teams showed no results page after the posted Enter")
	}
	return nil
}

func (c *Client) searchInForeground(query string) (func(), error) {
	previous := ""
	if snap, err := c.snapshot(); err == nil {
		previous = c.searchQuery(snap)
	}
	undo := func() {
		snap, err := c.snapshot()
		if err != nil {
			return
		}
		if idx := searchBoxIndex(snap); idx >= 0 {
			_ = c.UIA.SetValue(snap.Token, idx, previous)
		}
	}
	prev := w32.GetForegroundWindow()
	restore := func() {
		if prev != 0 && w32.RootWindow(prev) != w32.RootWindow(c.HWND) {
			_ = w32.EnsureForeground(prev, time.Second)
		}
	}
	if err := w32.EnsureForeground(c.HWND, 3*time.Second); err != nil {
		return nil, fmt.Errorf("bring Teams to the front: %w", err)
	}
	if err := sendChord("ctrl+e"); err != nil {
		undo()
		restore()
		return nil, err
	}
	// Type only once the search box really has the keyboard focus: if Ctrl+E did
	// nothing, the text and Enter would land in a message box.
	focused := false
	for i := 0; i < 8 && !focused; i++ {
		time.Sleep(250 * time.Millisecond)
		snap, err := c.snapshot()
		if err != nil {
			continue
		}
		if idx := searchBoxIndex(snap); idx >= 0 {
			focused = c.UIA.HasKeyboardFocus(snap.Token, idx)
		}
	}
	if !focused {
		undo()
		restore()
		return nil, errors.New("Teams search box did not take the keyboard focus; nothing was typed")
	}
	if err := w32.SendText(query); err != nil {
		undo()
		restore()
		return nil, err
	}
	time.Sleep(800 * time.Millisecond)
	if err := sendChord("enter"); err != nil {
		undo()
		restore()
		return nil, err
	}
	return restore, nil
}

// buttonIndex finds a visible button by its exact accessible name.
func buttonIndex(snap uia.Snapshot, name string) int {
	for i, e := range snap.Elements {
		if e.Type == "button" && !e.Offscreen && e.Name == name {
			return i
		}
	}
	return -1
}

// escapeSearch empties the search box and leaves the results page when it can.
// The background way uses UI Automation only (no focus needed): "Clear query",
// then "Back" while the Search page is still showing. It succeeds when the box is
// empty; Teams may keep showing the Search page, as it does after Escape.
func (c *Client) escapeSearch() error {
	mode := c.searchMode()
	if mode != SearchForeground {
		boxEmpty := func() bool {
			snap, err := c.snapshot()
			if err != nil {
				return false
			}
			idx := searchBoxIndex(snap)
			if idx < 0 {
				return true
			}
			v, _ := c.UIA.Value(snap.Token, idx)
			return v == ""
		}
		if snap, err := c.snapshot(); err == nil {
			if b := buttonIndex(snap, "Clear query"); b >= 0 {
				_ = c.clickElement(snap, b)
				time.Sleep(600 * time.Millisecond)
			}
		}
		for i := 0; i < 3 && strings.HasPrefix(w32.WindowCaption(c.HWND), "Search"); i++ {
			snap, err := c.snapshot()
			if err != nil {
				break
			}
			b := buttonIndex(snap, "Back")
			if b < 0 {
				break
			}
			_ = c.clickElement(snap, b)
			time.Sleep(700 * time.Millisecond)
		}
		if boxEmpty() {
			return nil
		}
		if mode == SearchBackground {
			return errors.New("background clear-search could not empty the search box")
		}
	}
	prev := w32.GetForegroundWindow()
	defer func() {
		if prev != 0 && w32.RootWindow(prev) != w32.RootWindow(c.HWND) {
			_ = w32.EnsureForeground(prev, time.Second)
		}
	}()
	if err := w32.EnsureForeground(c.HWND, 3*time.Second); err != nil {
		return fmt.Errorf("bring Teams to the front: %w", err)
	}
	for i := 0; i < 2; i++ {
		if err := sendChord("esc"); err != nil {
			return err
		}
		time.Sleep(300 * time.Millisecond)
	}
	return nil
}

// clickElement posts a left click at the middle of snapshot element idx to the
// Teams render window. It needs no focus and never brings Teams forward, unlike
// the UI Automation patterns, which make Chromium activate its window.
func (c *Client) clickElement(snap uia.Snapshot, idx int) error {
	render := c.renderWindow()
	if render == 0 {
		return errors.New("Teams render window not found")
	}
	r := snap.Elements[idx].Rect
	pt, err := w32.ScreenToClient(render, w32.POINT{X: r.X + r.Width/2, Y: r.Y + r.Height/2})
	if err != nil {
		return err
	}
	return w32.PostMouseClick(render, pt.X, pt.Y, "left", false)
}

// selectResultTab selects a search results tab. In the background it posts a
// click and waits for the tab to report being selected; in auto mode it falls
// back to the UI Automation Select when that does not work.
func (c *Client) selectResultTab(snap uia.Snapshot, idx int) error {
	if c.UIA.IsSelected(snap.Token, idx) {
		return nil
	}
	mode := c.searchMode()
	if mode != SearchForeground {
		if err := c.clickElement(snap, idx); err == nil {
			for i := 0; i < 10; i++ {
				time.Sleep(200 * time.Millisecond)
				if c.UIA.IsSelected(snap.Token, idx) {
					return nil
				}
			}
		}
		if mode == SearchBackground {
			return errors.New("the results tab did not get selected by a posted click")
		}
	}
	return c.UIA.Select(snap.Token, idx)
}
