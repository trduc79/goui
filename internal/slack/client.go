//go:build windows

package slack

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"goui/internal/uia"
	"goui/internal/w32"
)

// Client provides read-focused, background UIA access to Slack Desktop.
// Navigation is done only through UIA patterns and is intended not to send
// messages or move focus.
type Client struct {
	HWND uintptr
	UIA  *uia.Client
}

func FindWindow(hwnd uintptr) (uintptr, error) {
	if hwnd != 0 {
		if w32.IsWindow(hwnd) {
			return w32.RootWindow(hwnd), nil
		}
		return 0, fmt.Errorf("Slack window %#x does not exist", hwnd)
	}
	var found uintptr
	w32.EnumTopLevel(func(h uintptr) bool {
		if strings.EqualFold(w32.ProcessName(w32.WindowPID(h)), "slack.exe") ||
			strings.Contains(strings.ToLower(w32.ClassName(h)), "chrome_widgetwin") &&
				strings.Contains(strings.ToLower(w32.WindowCaption(h)), "slack") {
			found = h
			return false
		}
		return true
	})
	if found == 0 {
		return 0, errors.New("Slack Desktop window not found")
	}
	return w32.RootWindow(found), nil
}

func New(hwnd uintptr) (*Client, error) {
	h, err := FindWindow(hwnd)
	if err != nil {
		return nil, err
	}
	return &Client{HWND: h, UIA: uia.NewClient()}, nil
}

func (c *Client) Close() {
	if c != nil && c.UIA != nil {
		c.UIA.Close()
	}
}

func (c *Client) snapshot() (uia.Snapshot, error) {
	if c == nil || c.UIA == nil {
		return uia.Snapshot{}, errors.New("Slack client is closed")
	}
	return c.UIA.Snapshot(c.HWND)
}

func (c *Client) sidebar(snap uia.Snapshot) (Sidebar, []sidebarEntry) {
	sb, entries := ScanSidebar(snap, func(index int) []uia.Element {
		raw, err := c.UIA.RawDescendants(snap.Token, index, 16)
		if err != nil {
			return nil
		}
		return raw
	})
	return sb, entries
}

func (c *Client) waitForSnapshot(timeout time.Duration) (uia.Snapshot, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		snap, err := c.snapshot()
		if err == nil {
			return snap, nil
		}
		lastErr = err
		time.Sleep(100 * time.Millisecond)
	}
	if lastErr == nil {
		lastErr = errors.New("timeout")
	}
	return uia.Snapshot{}, lastErr
}

func (c *Client) Status() (View, error) {
	snap, err := c.snapshot()
	if err != nil {
		return View{}, err
	}
	sb, _ := c.sidebar(snap)
	return ParseView(snap, &sb), nil
}

func (c *Client) Channels() (Sidebar, error) {
	snap, err := c.snapshot()
	if err != nil {
		return Sidebar{}, err
	}
	sb, _ := c.sidebar(snap)
	if len(sb.Channels) == 0 && len(sb.Links) == 0 {
		return Sidebar{}, errors.New("Slack sidebar is unavailable; exit search/Home/other view or invoke slack_clear_search")
	}
	return sb, nil
}

func findEntry(entries []sidebarEntry, nameOrID string) (sidebarEntry, error) {
	n := strings.TrimSpace(nameOrID)
	if n == "" {
		return sidebarEntry{}, errors.New("channel name or ID is required")
	}
	lower := strings.ToLower(n)
	for _, entry := range entries {
		if entry.IsChannel {
			if strings.EqualFold(entry.Channel.ID, n) ||
				strings.EqualFold(entry.Channel.Name, n) ||
				strings.Contains(strings.ToLower(entry.Channel.Name), lower) {
				return entry, nil
			}
		}
	}
	return sidebarEntry{}, fmt.Errorf("channel %q not found in the Slack sidebar", n)
}

func (c *Client) OpenChannel(nameOrID string) (ChannelMessages, error) {
	snap, err := c.snapshot()
	if err != nil {
		return ChannelMessages{}, err
	}
	_, entries := c.sidebar(snap)
	entry, err := findEntry(entries, nameOrID)
	if err != nil {
		return ChannelMessages{}, err
	}
	if err := c.UIA.Invoke(snap.Token, entry.InvokeIndex); err != nil {
		return ChannelMessages{}, fmt.Errorf("open channel %q: %w", nameOrID, err)
	}
	snap, err = c.waitForSnapshot(3 * time.Second)
	if err != nil {
		return ChannelMessages{}, err
	}
	ref := entry.Channel
	return ParseChannelMessages(snap.Elements, ChannelRef{ID: ref.ID, Name: ref.Name, Kind: ref.Kind}), nil
}

func (c *Client) ReadChannel(nameOrID string) (ChannelMessages, error) {
	snap, err := c.snapshot()
	if err != nil {
		return ChannelMessages{}, err
	}
	sb, entries := c.sidebar(snap)
	ref := ChannelRef{}
	if nameOrID != "" {
		entry, err := findEntry(entries, nameOrID)
		if err != nil {
			return ChannelMessages{}, err
		}
		ref = ChannelRef{ID: entry.Channel.ID, Name: entry.Channel.Name, Kind: entry.Channel.Kind}
	} else if sel := selectedChannel(&sb); sel != nil {
		ref = ChannelRef{ID: sel.ID, Name: sel.Name, Kind: sel.Kind}
	} else {
		for _, e := range snap.Elements {
			if e.Type == "list" && strings.Contains(e.ClassName, "sr-only") {
				ref.Name = strings.TrimSpace(strings.TrimSpace(e.Name))
				break
			}
		}
	}
	return ParseChannelMessages(snap.Elements, ref), nil
}

func (c *Client) Threads() (ThreadsList, error) {
	snap, err := c.snapshot()
	if err != nil {
		return ThreadsList{}, err
	}
	for i, e := range snap.Elements {
		if e.Type == "button" && strings.Contains(e.ClassName, "p-channel_sidebar__link") {
			if strings.EqualFold(strings.TrimSpace(e.Name), "Threads") {
				if err := c.UIA.Invoke(snap.Token, i); err == nil {
					snap, err = c.waitForSnapshot(3 * time.Second)
					if err != nil {
						return ThreadsList{}, err
					}
					break
				}
			}
		}
	}
	snap, err = c.snapshot()
	if err != nil {
		return ThreadsList{}, err
	}
	sb, _ := c.sidebar(snap)
	names := map[string]string{}
	for _, ch := range sb.Channels {
		names[ch.ID] = ch.Name
	}
	return ParseThreadsView(snap.Elements, names), nil
}

func (c *Client) OpenThread(rootTS string) (Thread, error) {
	snap, err := c.snapshot()
	if err != nil {
		return Thread{}, err
	}
	for i, e := range snap.Elements {
		if e.Type == "listitem" && strings.Contains(e.AutomationID, "threads_view_"+rootTS) ||
			e.Type == "button" && strings.Contains(e.ClassName, "c-message__reply_count") {
			if err := c.UIA.Invoke(snap.Token, i); err == nil {
				break
			}
		}
	}
	snap, err = c.waitForSnapshot(3 * time.Second)
	if err != nil {
		return Thread{}, err
	}
	th, ok := ParseThreadPane(snap.Elements)
	if !ok {
		return Thread{}, fmt.Errorf("thread %q could not be opened", rootTS)
	}
	return th, nil
}

func (c *Client) ReadThread() (Thread, error) {
	snap, err := c.snapshot()
	if err != nil {
		return Thread{}, err
	}
	th, ok := ParseThreadPane(snap.Elements)
	if !ok {
		return Thread{}, errors.New("Slack thread pane is not open")
	}
	return th, nil
}

func (c *Client) ScrollThread(direction string, steps int) (Thread, error) {
	if steps <= 0 {
		steps = 1
	}
	snap, err := c.snapshot()
	if err != nil {
		return Thread{}, err
	}
	listIndex := -1
	var itemIndexes []int
	for i, e := range snap.Elements {
		if e.Type == "list" && strings.HasPrefix(e.Name, "Thread in ") {
			listIndex = i
		}
		if listIndex >= 0 && e.Type == "listitem" {
			itemIndexes = append(itemIndexes, i)
		}
		if listIndex >= 0 && e.Type == "list" && i > listIndex {
			break
		}
	}
	if listIndex < 0 || len(itemIndexes) == 0 {
		return Thread{}, errors.New("Slack thread list is not open")
	}
	index := itemIndexes[len(itemIndexes)-1]
	if direction == "up" {
		index = itemIndexes[0]
	}
	for n := 0; n < steps; n++ {
		if err := c.UIA.ScrollIntoView(snap.Token, index); err != nil {
			break
		}
		time.Sleep(75 * time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond)
	return c.ReadThread()
}

func (c *Client) Search(query, channelFilter string) (SearchResults, error) {
	snap, err := c.snapshot()
	if err != nil {
		return SearchResults{}, err
	}
	searchIndex := -1
	for i, e := range snap.Elements {
		if e.Type == "button" && strings.Contains(e.ClassName, "p-top_nav__search") {
			searchIndex = i
			break
		}
	}
	if searchIndex < 0 {
		return SearchResults{}, errors.New("Slack search button not found")
	}
	if err := c.UIA.Invoke(snap.Token, searchIndex); err != nil {
		return SearchResults{}, fmt.Errorf("open search: %w", err)
	}
	snap, err = c.waitForSnapshot(3 * time.Second)
	if err != nil {
		return SearchResults{}, err
	}
	effective := strings.TrimSpace(query)
	if channelFilter != "" {
		effective = effective + " in:" + channelFilter
	}
	queryIndex := -1
	for i, e := range snap.Elements {
		if e.Type == "combobox" && strings.Contains(e.ClassName, "ql-editor") {
			queryIndex = i
			break
		}
	}
	if queryIndex < 0 {
		return SearchResults{}, errors.New("Slack search query combobox not found")
	}
	if err := c.UIA.SetValue(snap.Token, queryIndex, effective); err != nil {
		return SearchResults{}, fmt.Errorf("set search query: %w", err)
	}
	time.Sleep(150 * time.Millisecond)
	snap, err = c.waitForSnapshot(3 * time.Second)
	if err != nil {
		return SearchResults{}, err
	}
	// Prefer the exact suggestion that includes the effective channel filter.
	for i, e := range snap.Elements {
		if e.Type != "listitem" {
			continue
		}
		name := strings.TrimSpace(e.Name)
		if strings.Contains(name, "Search for:") && (channelFilter == "" || strings.Contains(name, " in:"+channelFilter) || strings.Contains(name, "in "+channelFilter)) {
			if err := c.UIA.Invoke(snap.Token, i); err == nil {
				break
			}
		}
	}
	time.Sleep(500 * time.Millisecond)
	snap, err = c.waitForSnapshot(3 * time.Second)
	if err != nil {
		return SearchResults{}, err
	}
	return ParseSearchResults(snap.Elements, query, effective, channelFilter), nil
}

func (c *Client) OpenSearchResult(index int) (View, error) {
	snap, err := c.snapshot()
	if err != nil {
		return View{}, err
	}
	listIndex := -1
	for i, e := range snap.Elements {
		if e.Type == "list" && strings.HasPrefix(e.Name, "Message results") {
			listIndex = i
			break
		}
	}
	if listIndex < 0 {
		return View{}, errors.New("Slack search results list not found")
	}
	current := 0
	for i, e := range snap.Elements {
		if i > listIndex && e.Type == "list" {
			break
		}
		if i > listIndex && e.Type == "listitem" {
			current++
			if current == index {
				if err := c.UIA.Invoke(snap.Token, i); err != nil {
					return View{}, err
				}
				snap, err = c.waitForSnapshot(3 * time.Second)
				if err != nil {
					return View{}, err
				}
				sb, _ := c.sidebar(snap)
				return ParseView(snap, &sb), nil
			}
		}
	}
	return View{}, fmt.Errorf("search result %d not found", index)
}

func (c *Client) ClearSearch() (View, error) {
	snap, err := c.snapshot()
	if err != nil {
		return View{}, err
	}
	for i, e := range snap.Elements {
		if e.Type == "button" && strings.Contains(e.ClassName, "p-top_nav__search__clear") {
			if err := c.UIA.Invoke(snap.Token, i); err != nil {
				return View{}, err
			}
			time.Sleep(300 * time.Millisecond)
			break
		}
		if e.Type == "button" && e.Name == "Back in history" {
			// Try history after clear, but do not invoke it unconditionally.
		}
	}
	snap, err = c.waitForSnapshot(3 * time.Second)
	if err != nil {
		return View{}, err
	}
	sb, _ := c.sidebar(snap)
	if len(sb.Channels) == 0 {
		for i, e := range snap.Elements {
			if e.Type == "button" && e.Name == "Back in history" {
				_ = c.UIA.Invoke(snap.Token, i)
				time.Sleep(300 * time.Millisecond)
				snap, _ = c.snapshot()
				sb, _ = c.sidebar(snap)
				break
			}
		}
	}
	return ParseView(snap, &sb), nil
}
