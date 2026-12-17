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

// FindWindow locates the main Slack Desktop window. hwnd may be zero to
// search, or an existing window handle to use directly. When Slack is running
// in the system tray its main window still exists but is hidden; FindWindow
// restores it without activation, just like clicking the tray icon.
func FindWindow(hwnd uintptr) (uintptr, error) {
	if hwnd != 0 {
		if !w32.IsWindow(hwnd) {
			return 0, fmt.Errorf("Slack window %#x does not exist", hwnd)
		}
		h := w32.RootWindow(hwnd)
		if !w32.IsWindowVisible(h) {
			w32.ShowWindow(h, w32.SW_SHOWNOACTIVATE)
			time.Sleep(300 * time.Millisecond)
		}
		return h, nil
	}
	best := uintptr(0)
	bestScore := -1
	bestVisible := false
	w32.EnumTopLevel(func(h uintptr) bool {
		exe := strings.ToLower(w32.ProcessName(w32.WindowPID(h)))
		if exe != "slack.exe" {
			return true
		}
		class := strings.ToLower(w32.ClassName(h))
		title := strings.ToLower(w32.WindowCaption(h))
		if !strings.Contains(class, "chrome_widgetwin") && !strings.Contains(title, "slack") {
			return true
		}
		visible := w32.IsWindowVisible(h)
		score := 0
		if visible {
			score += 10
		}
		if strings.Contains(class, "chrome_widgetwin") {
			score += 2
		}
		if strings.Contains(title, "slack") {
			score += 2
		}
		if title != "" {
			score++ // a real content window, not an empty helper shell
		}
		if score > bestScore {
			best, bestScore, bestVisible = h, score, visible
		}
		return true
	})
	if best == 0 {
		return 0, errors.New("Slack Desktop window not found")
	}
	if !bestVisible {
		// Slack lives in the system tray: restore its main window in the
		// background. UIA needs a shown window for actions.
		w32.ShowWindow(best, w32.SW_SHOWNOACTIVATE)
		time.Sleep(300 * time.Millisecond)
	}
	return w32.RootWindow(best), nil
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

func (c *Client) expandSidebarSections(snap uia.Snapshot) uia.Snapshot {
	changed := false
	for i, e := range snap.Elements {
		if e.Type != "treeitem" || !strings.HasPrefix(e.AutomationID, "sectionHeading-") {
			continue
		}
		if c.UIA.HasPattern(snap.Token, i, uia.PatternExpandCollapse) {
			if err := c.UIA.Expand(snap.Token, i, true); err == nil {
				changed = true
			}
		}
	}
	if changed {
		time.Sleep(300 * time.Millisecond)
		if fresh, err := c.snapshot(); err == nil {
			return fresh
		}
	}
	return snap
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

// PrepareInteraction captures the current Slack view and waits until Slack is
// no longer active or has been idle for ten seconds.
func (c *Client) PrepareInteraction() (View, error) {
	snap, err := c.snapshot()
	if err != nil {
		return View{}, err
	}
	sb, _ := c.sidebar(snap)
	state := ParseView(snap, &sb)
	state.ForegroundHWND = uint64(w32.GetForegroundWindow())
	w32.WaitForSlackIdle(c.HWND, 10*time.Second)
	return state, nil
}

// RestoreView attempts to return Slack to the captured channel/thread/search
// view without sending messages or moving the user's mouse.
func (c *Client) RestoreView(state View) error {
	w32.WaitForSlackIdle(c.HWND, 10*time.Second)

	// UIA navigation must not leave Slack as foreground. If it did, restore
	// the window that was foreground before the interaction.
	if original := uintptr(state.ForegroundHWND); original != 0 &&
		w32.RootWindow(w32.GetForegroundWindow()) == w32.RootWindow(c.HWND) &&
		w32.RootWindow(original) != w32.RootWindow(c.HWND) {
		_ = w32.EnsureForeground(original, time.Second)
	}
	switch state.View {
	case "channel":
		if state.Channel != nil && state.Channel.Name != "" {
			snap, err := c.snapshot()
			if err == nil {
				sb, entries := c.sidebar(snap)
				current := ParseView(snap, &sb)
				if (current.Channel == nil || !strings.EqualFold(current.Channel.ID, state.Channel.ID)) &&
					state.Channel.Name != "" {
					entry, e := findEntry(entries, state.Channel.Name)
					if e != nil {
						entry, e = findEntry(entries, state.Channel.ID)
					}
					if e == nil {
						_ = c.UIA.Invoke(snap.Token, entry.InvokeIndex)
						time.Sleep(300 * time.Millisecond)
					}
				}
			}
		}
	case "threads":
		snap, err := c.snapshot()
		if err == nil {
			sb, _ := c.sidebar(snap)
			if ParseView(snap, &sb).View != "threads" {
				for i, e := range snap.Elements {
					if e.Type == "treeitem" && strings.EqualFold(e.Name, "Threads") ||
						e.Type == "button" && strings.Contains(e.ClassName, "p-channel_sidebar__link") &&
							strings.EqualFold(e.Name, "Threads") {
						_ = c.UIA.Invoke(snap.Token, i)
						time.Sleep(300 * time.Millisecond)
						break
					}
				}
			}
		}
	case "search", "search_results":
		_, _ = c.ClearSearch()
	}

	if state.ThreadOpen && state.Thread != nil && state.Thread.ChannelName != "" {
		snap, err := c.snapshot()
		if err == nil {
			sb, entries := c.sidebar(snap)
			current := ParseView(snap, &sb)
			sameThread := current.ThreadOpen && current.Thread != nil &&
				(state.Thread.RootTS == "" || current.Thread.RootTS == state.Thread.RootTS)
			if !sameThread {
				entry, e := findEntry(entries, state.Thread.ChannelName)
				if e != nil {
					entry, e = findEntry(entries, state.Thread.ChannelID)
				}
				if e == nil {
					_ = c.UIA.Invoke(snap.Token, entry.InvokeIndex)
					time.Sleep(300 * time.Millisecond)
				}
				snap, _ = c.snapshot()
				for i, e := range snap.Elements {
					if e.Type == "button" && strings.Contains(e.ClassName, "c-message__reply_count") {
						_ = c.UIA.Expand(snap.Token, i, true)
						break
					}
				}
			}
		}
	}
	return nil
}

func (c *Client) Status() (View, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	snap, err := c.snapshot()
	if err != nil {
		return View{}, err
	}
	sb, _ := c.sidebar(snap)
	return ParseView(snap, &sb), nil
}

func (c *Client) Channels() (Sidebar, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	snap, err := c.snapshot()
	if err != nil {
		return Sidebar{}, err
	}
	snap = c.expandSidebarSections(snap)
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
	restore := c.keepMinimizedForAutomation()
	defer restore()
	state, err := c.PrepareInteraction()
	if err != nil {
		return ChannelMessages{}, err
	}
	defer c.RestoreView(state)
	snap, err := c.snapshot()
	if err != nil {
		return ChannelMessages{}, err
	}
	sb, entries := c.sidebar(snap)
	entry, err := findEntry(entries, nameOrID)
	if err != nil {
		return ChannelMessages{}, err
	}
	current := ParseView(snap, &sb)
	if current.Channel == nil || !strings.EqualFold(current.Channel.ID, entry.Channel.ID) {
		if err := c.UIA.Invoke(snap.Token, entry.InvokeIndex); err != nil {
			return ChannelMessages{}, fmt.Errorf("open channel %q: %w", nameOrID, err)
		}
	}
	snap, err = c.waitForSnapshot(3 * time.Second)
	if err != nil {
		return ChannelMessages{}, err
	}
	ref := entry.Channel
	return ParseChannelMessages(snap.Elements, ChannelRef{ID: ref.ID, Name: ref.Name, Kind: ref.Kind}), nil
}

func (c *Client) ReadChannel(nameOrID string) (ChannelMessages, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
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
	restore := c.keepMinimizedForAutomation()
	defer restore()
	state, err := c.PrepareInteraction()
	if err != nil {
		return ThreadsList{}, err
	}
	defer c.RestoreView(state)
	snap, err := c.snapshot()
	if err != nil {
		return ThreadsList{}, err
	}
	sb, _ := c.sidebar(snap)
	if ParseView(snap, &sb).View != "threads" {
		for i, e := range snap.Elements {
			if e.Type == "button" && strings.Contains(e.ClassName, "p-channel_sidebar__link") {
				if strings.EqualFold(strings.TrimSpace(e.Name), "Threads") {
					if invokeErr := c.UIA.Invoke(snap.Token, i); invokeErr == nil {
						var waitErr error
						snap, waitErr = c.waitForSnapshot(3 * time.Second)
						if waitErr != nil {
							return ThreadsList{}, waitErr
						}
						break
					}
				}
			}
		}
	}
	snap, err = c.snapshot()
	if err != nil {
		return ThreadsList{}, err
	}
	sb, _ = c.sidebar(snap)
	names := map[string]string{}
	for _, ch := range sb.Channels {
		names[ch.ID] = ch.Name
	}
	return ParseThreadsView(snap.Elements, names), nil
}

func (c *Client) OpenThread(rootTS string) (Thread, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	state, err := c.PrepareInteraction()
	if err != nil {
		return Thread{}, err
	}
	defer c.RestoreView(state)
	snap, err := c.snapshot()
	if err != nil {
		return Thread{}, err
	}
	sb, _ := c.sidebar(snap)
	current := ParseView(snap, &sb)
	alreadyOpen := current.ThreadOpen && current.Thread != nil &&
		(rootTS == "" || current.Thread.RootTS == rootTS)
	if !alreadyOpen {
		for i, e := range snap.Elements {
			if e.Type == "listitem" && strings.Contains(e.AutomationID, "threads_view_"+rootTS) ||
				e.Type == "button" && strings.Contains(e.ClassName, "c-message__reply_count") {
				if err := c.UIA.Invoke(snap.Token, i); err == nil {
					break
				}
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
	restore := c.keepMinimizedForAutomation()
	defer restore()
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
	restore := c.keepMinimizedForAutomation()
	defer restore()
	state, err := c.PrepareInteraction()
	if err != nil {
		return Thread{}, err
	}
	defer c.RestoreView(state)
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
	restore := c.keepMinimizedForAutomation()
	defer restore()
	state, err := c.PrepareInteraction()
	if err != nil {
		return SearchResults{}, err
	}
	defer c.RestoreView(state)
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

// OpenThreadInNewWindow opens a Slack permalink in the default browser. This
// keeps the Slack Desktop main window untouched and does not use foreground
// mouse or keyboard input.
func (c *Client) OpenThreadInNewWindow(channelID, rootTS string) (map[string]any, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	state, err := c.PrepareInteraction()
	if err != nil {
		return nil, err
	}
	defer c.RestoreView(state)

	snap, err := c.snapshot()
	if err != nil {
		return nil, err
	}
	if channelID == "" && state.Channel != nil {
		channelID = state.Channel.ID
	}
	if channelID == "" && state.Thread != nil {
		channelID = state.Thread.ChannelID
	}
	if rootTS == "" && state.Thread != nil {
		rootTS = state.Thread.RootTS
	}
	if channelID == "" || rootTS == "" {
		return nil, errors.New("channel ID and message/thread timestamp are required")
	}

	host := "app.slack.com"
	for _, e := range snap.Elements {
		name := strings.TrimSpace(e.Name)
		if strings.HasPrefix(name, "https://") {
			rest := strings.TrimPrefix(name, "https://")
			if slash := strings.IndexByte(rest, '/'); slash >= 0 {
				host = rest[:slash]
				if strings.HasSuffix(host, ".slack.com") {
					break
				}
			}
		}
	}
	permalink := fmt.Sprintf("https://%s/archives/%s/p%s", host, channelID, strings.ReplaceAll(rootTS, ".", ""))
	if err := w32.OpenURL(permalink); err != nil {
		return nil, err
	}
	return map[string]any{
		"opened":     true,
		"permalink":  permalink,
		"channel_id": channelID,
		"thread_ts":  rootTS,
	}, nil
}

// OpenMessageInNewWindow opens an individual message permalink in the default browser.
func (c *Client) OpenMessageInNewWindow(channelID, messageTS string) (map[string]any, error) {
	return c.OpenThreadInNewWindow(channelID, messageTS)
}

func (c *Client) OpenSearchResult(index int) (View, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	state, err := c.PrepareInteraction()
	if err != nil {
		return View{}, err
	}
	defer c.RestoreView(state)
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
	restore := c.keepMinimizedForAutomation()
	defer restore()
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
