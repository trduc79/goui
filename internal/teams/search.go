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

// Search runs a Teams search and reads the results tab (Messages when tab is
// empty). How the query gets in depends on SearchMode (see search_input.go): in
// the background (search box filled through UI Automation, Enter posted to the
// window, Teams never comes forward) or in the foreground (real keystrokes, the
// window the user had is brought back afterwards). Nothing is sent or changed in
// any conversation. limit caps the entries returned (0 = all).
func (c *Client) Search(query, tab string, limit int) (SearchResults, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return SearchResults{}, errors.New("search query is required")
	}
	if tab == "" {
		tab = "Messages"
	}
	if restore, err := c.enterSearch(query); err != nil {
		return SearchResults{}, err
	} else {
		defer restore()
	}

	// The results page builds up while we look: find the tab and select it, trying
	// again on a fresh snapshot when the tab is not ready yet.
	var snap uia.Snapshot
	var err error
	for attempt := 0; ; attempt++ {
		snap, err = c.waitFor(8*time.Second, func(s uia.Snapshot) bool { return len(searchTabs(s.Elements)) > 0 })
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
		if err = c.selectResultTab(snap, idx); err == nil {
			break
		}
		if attempt >= 3 {
			return SearchResults{}, fmt.Errorf("select tab %q: %w", tab, err)
		}
		time.Sleep(700 * time.Millisecond)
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
	if err := c.escapeSearch(); err != nil {
		return View{}, err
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

// waitFor polls snapshots until ok returns true or the timeout passes.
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
			return last, fmt.Errorf("timed out after %s waiting for Teams search state", timeout)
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
