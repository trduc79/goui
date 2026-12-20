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

// Search runs a Teams search the way a person does: it brings Teams forward,
// opens search with Ctrl+E, types query and presses Enter, then reads the
// results tab (Messages when tab is empty). The Teams search box does not run a
// search from a value set through UI Automation, so real keystrokes are needed;
// the window the user had is brought back afterwards. Nothing is sent or
// changed in any conversation. limit caps the entries returned (0 = all).
func (c *Client) Search(query, tab string, limit int) (SearchResults, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return SearchResults{}, errors.New("search query is required")
	}
	if tab == "" {
		tab = "Messages"
	}
	prev := w32.GetForegroundWindow()
	defer func() {
		if prev != 0 && w32.RootWindow(prev) != w32.RootWindow(c.HWND) {
			_ = w32.EnsureForeground(prev, time.Second)
		}
	}()
	if err := w32.EnsureForeground(c.HWND, 3*time.Second); err != nil {
		return SearchResults{}, fmt.Errorf("bring Teams to the front: %w", err)
	}
	if err := sendChord("ctrl+e"); err != nil {
		return SearchResults{}, err
	}
	time.Sleep(500 * time.Millisecond)
	if err := w32.SendText(query); err != nil {
		return SearchResults{}, err
	}
	time.Sleep(800 * time.Millisecond)
	if err := sendChord("enter"); err != nil {
		return SearchResults{}, err
	}

	snap, err := c.waitFor(8*time.Second, func(s uia.Snapshot) bool { return len(searchTabs(s.Elements)) > 0 })
	if err != nil {
		return SearchResults{}, err
	}
	tabs := searchTabs(snap.Elements)
	if len(tabs) == 0 {
		return SearchResults{}, errors.New("Teams showed no search results page (is a search already open or Teams busy?)")
	}
	idx := -1
	for _, i := range tabs {
		if strings.EqualFold(snap.Elements[i].Name, tab) {
			idx = i
		}
	}
	if idx < 0 {
		return SearchResults{}, fmt.Errorf("search tab %q not found (have: %s)", tab, strings.Join(tabNames(snap.Elements, tabs), ", "))
	}
	if err := c.UIA.Select(snap.Token, idx); err != nil {
		return SearchResults{}, fmt.Errorf("select tab %q: %w", tab, err)
	}
	time.Sleep(2500 * time.Millisecond)
	snap, err = c.snapshot()
	if err != nil {
		return SearchResults{}, err
	}
	res := SearchResults{Query: query, Tab: tab, Tabs: tabNames(snap.Elements, searchTabs(snap.Elements)), Window: w32.WindowCaption(c.HWND)}
	res.Items = searchItems(snap.Elements, limit)
	return res, nil
}

// ClearSearch closes the search results with Escape and leaves the search box
// empty, returning Teams to its previous view.
func (c *Client) ClearSearch() (View, error) {
	prev := w32.GetForegroundWindow()
	defer func() {
		if prev != 0 && w32.RootWindow(prev) != w32.RootWindow(c.HWND) {
			_ = w32.EnsureForeground(prev, time.Second)
		}
	}()
	if err := w32.EnsureForeground(c.HWND, 3*time.Second); err != nil {
		return View{}, fmt.Errorf("bring Teams to the front: %w", err)
	}
	for i := 0; i < 2; i++ {
		if err := sendChord("esc"); err != nil {
			return View{}, err
		}
		time.Sleep(300 * time.Millisecond)
	}
	return c.Status()
}

func sendChord(s string) error {
	ch, err := w32.ParseChord(s)
	if err != nil {
		return err
	}
	return w32.SendChord(ch)
}

// waitFor polls snapshots until ok returns true or the timeout passes; it
// returns the last snapshot either way.
func (c *Client) waitFor(timeout time.Duration, ok func(uia.Snapshot) bool) (uia.Snapshot, error) {
	deadline := time.Now().Add(timeout)
	var last uia.Snapshot
	var lastErr error
	for {
		s, err := c.snapshot()
		if err != nil {
			lastErr = err
		} else {
			last = s
			if ok(s) {
				return s, nil
			}
		}
		if time.Now().After(deadline) {
			if lastErr != nil && len(last.Elements) == 0 {
				return uia.Snapshot{}, lastErr
			}
			return last, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// searchTabs returns the indexes of the results tabs (People, Messages, ...).
func searchTabs(elems []uia.Element) []int {
	var out []int
	for i, e := range elems {
		if e.Type != "tabitem" || e.Offscreen {
			continue
		}
		switch strings.ToLower(e.Name) {
		case "people", "messages", "files", "communities", "all", "channels", "teams", "chats":
			out = append(out, i)
		}
	}
	return out
}

func tabNames(elems []uia.Element, idx []int) []string {
	names := make([]string, 0, len(idx))
	for _, i := range idx {
		names = append(names, elems[i].Name)
	}
	return names
}

// searchItems lists the visible, named entries below the results tabs, up to
// the window chrome. Filter buttons and the tab strip are skipped.
func searchItems(elems []uia.Element, limit int) []SearchItem {
	tabs := searchTabs(elems)
	if len(tabs) == 0 {
		return nil
	}
	var items []SearchItem
	for i := tabs[len(tabs)-1] + 1; i < len(elems); i++ {
		e := elems[i]
		if e.Type == "control(50010)" || e.AutomationID == "MenuBar" {
			break // window title bar: end of the app content
		}
		name := strings.TrimSpace(e.Name)
		if e.Offscreen || name == "" {
			continue
		}
		switch e.Type {
		case "toolbar", "tabitem", "pane", "image":
			continue
		case "button":
			if strings.HasSuffix(name, "filter") || name == "More filters" {
				continue
			}
		}
		items = append(items, SearchItem{Type: e.Type, Name: name})
		if limit > 0 && len(items) >= limit {
			break
		}
	}
	return items
}
