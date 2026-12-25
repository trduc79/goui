//go:build windows

package teams

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"goui/internal/appwin"
	"goui/internal/uia"
	"goui/internal/w32"
)

// Client provides read-focused, background UIA access to Microsoft Teams.
// Navigation is done only through UIA patterns and is intended not to send
// messages or move focus.
type Client struct {
	HWND uintptr
	UIA  *uia.Client
	// SearchMode is auto (default), background or foreground; see search_input.go.
	SearchMode string
	// TeamMode controls Teams-and-channels navigation. It defaults to strict
	// background; auto may fall back to foreground, and foreground forces it.
	TeamMode string
}

// mainWindow selects the Microsoft Teams content window. When Teams runs in
// the system tray its main window is hidden; appwin restores it without
// activation.
var mainWindow = appwin.Match{
	Name:      "Microsoft Teams",
	Processes: []string{"ms-teams.exe", "teams.exe"},
	Classes:   []string{"teamswebview", "chrome_widgetwin"},
	Title:     "microsoft teams",
}

// FindWindow locates the main Microsoft Teams window. hwnd may be zero to
// search, or an existing window handle to use directly. A Teams window hidden
// in the system tray is restored without activation.
func FindWindow(hwnd uintptr) (uintptr, error) {
	return appwin.Resolve(hwnd, mainWindow)
}

// Windows lists every Microsoft Teams top-level window (main window, other
// signed-in accounts and popped-out chats), best candidate first. Each hwnd is
// a separate target, so parallel jobs can drive separate windows.
func Windows() []appwin.Window {
	return appwin.List(mainWindow)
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
		return uia.Snapshot{}, errors.New("Teams client is closed")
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

// waitForConversation polls until the conversation header shows name (or
// changes away from previous for rows whose header label differs, such as
// channels), or the timeout expires.
func (c *Client) waitForConversation(name, previous string, timeout time.Duration) (uia.Snapshot, error) {
	deadline := time.Now().Add(timeout)
	var last uia.Snapshot
	var lastErr error
	for {
		snap, err := c.snapshot()
		if err != nil {
			lastErr = err
		} else {
			last = snap
			if h := parseHeader(snap.Elements); h != nil {
				if name == "" || strings.EqualFold(h.Name, name) {
					return snap, nil
				}
				if previous != "" && !strings.EqualFold(h.Name, previous) {
					return snap, nil
				}
			}
		}
		if time.Now().After(deadline) {
			if lastErr != nil && len(last.Elements) == 0 {
				return uia.Snapshot{}, lastErr
			}
			current := ""
			if h := parseHeader(last.Elements); h != nil {
				current = h.Name
			}
			return last, fmt.Errorf("timed out after %s opening Teams conversation %q (still showing %q)", timeout, name, current)
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// PrepareInteraction captures the current Teams view and waits until Teams is
// no longer active or has been idle for ten seconds.
func (c *Client) PrepareInteraction() (View, error) {
	snap, err := c.snapshot()
	if err != nil {
		return View{}, err
	}
	sb, _ := scanSidebar(snap, "")
	state := parseView(snap, &sb)
	state.ForegroundHWND = uint64(w32.GetForegroundWindow())
	w32.WaitForAppIdle(c.HWND, 10*time.Second)
	return state, nil
}

// RestoreView attempts to return Teams to the captured conversation without
// sending messages or moving the user's mouse.
func (c *Client) RestoreView(state View) error {
	original := uintptr(state.ForegroundHWND)
	// Wait for the user only when they were working in Teams. When another
	// window was in front, Teams is in front now only because goui's UI
	// Automation call activated it: waiting for "idle" then kept it there for
	// the whole timeout before the user's window came back.
	if original == 0 || w32.RootWindow(original) == w32.RootWindow(c.HWND) {
		w32.WaitForAppIdle(c.HWND, 10*time.Second)
	}
	w32.GiveBackForeground(c.HWND, original)
	// Selecting the previous conversation below can activate Teams again.
	defer w32.GiveBackForeground(c.HWND, original)
	if state.Conversation == nil || state.Conversation.Name == "" {
		return nil
	}
	snap, err := c.snapshot()
	if err != nil {
		return nil
	}
	sb, entries := scanSidebar(snap, "")
	current := parseView(snap, &sb)
	if current.Conversation != nil && strings.EqualFold(current.Conversation.Name, state.Conversation.Name) {
		return nil
	}
	entry, ferr := findEntry(entries, state.Conversation.Name)
	if ferr != nil {
		return nil
	}
	if err := c.UIA.Select(snap.Token, entry.Index); err == nil {
		time.Sleep(300 * time.Millisecond)
	}
	return nil
}

func (c *Client) searchQuery(snap uia.Snapshot) string {
	for i, e := range snap.Elements {
		if e.Type != "combobox" || e.AutomationID != "ms-searchux-input" {
			continue
		}
		if !c.UIA.HasPattern(snap.Token, i, uia.PatternValue) {
			return ""
		}
		v, err := c.UIA.Value(snap.Token, i)
		if err != nil {
			return ""
		}
		return v
	}
	return ""
}

// Status describes the current Teams window, app, view and conversation.
func (c *Client) Status() (View, error) {
	snap, err := c.snapshot()
	if err != nil {
		return View{}, err
	}
	sb, _ := scanSidebar(snap, "")
	v := parseView(snap, &sb)
	v.SearchQuery = c.searchQuery(snap)
	return v, nil
}

// expandSections expands collapsed left-rail sections and returns a restore
// function that collapses only the sections it expanded.
func (c *Client) expandSections(snap uia.Snapshot) (uia.Snapshot, func()) {
	var names []string
	for i, e := range snap.Elements {
		if e.Type != "treeitem" || !sectionNames[strings.TrimSpace(e.Name)] {
			continue
		}
		if !c.UIA.HasPattern(snap.Token, i, uia.PatternExpandCollapse) {
			continue
		}
		state, err := c.UIA.ExpandState(snap.Token, i)
		if err != nil || state != 0 { // 0 = collapsed
			continue
		}
		if err := c.UIA.Expand(snap.Token, i, true); err == nil {
			names = append(names, strings.TrimSpace(e.Name))
		}
	}
	restore := func() {
		if len(names) == 0 {
			return
		}
		s, err := c.snapshot()
		if err != nil {
			return
		}
		for _, name := range names {
			for i, e := range s.Elements {
				if e.Type == "treeitem" && strings.TrimSpace(e.Name) == name {
					_ = c.UIA.Expand(s.Token, i, false)
					break
				}
			}
		}
	}
	if len(names) > 0 {
		time.Sleep(300 * time.Millisecond)
		if fresh, err := c.snapshot(); err == nil {
			snap = fresh
		}
	}
	return snap, restore
}

// Chats lists the left rail: chats, teams, channels and communities with
// unread/pinned/presence decorations.
func (c *Client) Chats() (Sidebar, error) {
	snap, err := c.snapshot()
	if err != nil {
		return Sidebar{}, err
	}
	snap, restoreSections := c.expandSections(snap)
	defer restoreSections()
	selectedName := ""
	if h := parseHeader(snap.Elements); h != nil {
		selectedName = h.Name
	}
	sb, _ := scanSidebar(snap, selectedName)
	if len(sb.Chats) == 0 {
		return Sidebar{}, errors.New("Teams left rail is unavailable; open the Chat or Teams app first")
	}
	return sb, nil
}

func matchEntry(entry sidebarEntry, n, lower string) bool {
	ch := entry.Chat
	if ch.ID != "" && strings.EqualFold(ch.ID, n) {
		return true
	}
	candidates := []string{ch.Name}
	if ch.Team != "" {
		candidates = append(candidates, ch.Team+"/"+ch.Name, ch.Team+" "+ch.Name)
	}
	for _, cand := range candidates {
		if cand == "" {
			continue
		}
		if strings.EqualFold(cand, n) || strings.Contains(strings.ToLower(cand), lower) {
			return true
		}
	}
	return false
}

func findEntry(entries []sidebarEntry, nameOrID string) (sidebarEntry, error) {
	n := strings.TrimSpace(nameOrID)
	if n == "" {
		return sidebarEntry{}, errors.New("chat, team or channel name is required")
	}
	lower := strings.ToLower(n)
	// Exact matches win over substring matches anywhere in the rail.
	for _, entry := range entries {
		ch := entry.Chat
		if (ch.ID != "" && strings.EqualFold(ch.ID, n)) || strings.EqualFold(ch.Name, n) ||
			(ch.Team != "" && strings.EqualFold(ch.Team+"/"+ch.Name, n)) {
			return entry, nil
		}
	}
	for _, entry := range entries {
		if matchEntry(entry, n, lower) {
			return entry, nil
		}
	}
	return sidebarEntry{}, fmt.Errorf("chat, team or channel %q not found in the Teams left rail", n)
}

// OpenChat selects a chat, team or channel in the left rail, reads the
// conversation and then restores the previously open conversation.
func (c *Client) OpenChat(nameOrID string, limit int) (Conversation, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	state, err := c.PrepareInteraction()
	if err != nil {
		return Conversation{}, err
	}
	defer c.RestoreView(state)
	snap, err := c.snapshot()
	if err != nil {
		return Conversation{}, err
	}
	snap, restoreSections := c.expandSections(snap)
	defer restoreSections()
	sb, entries := scanSidebar(snap, "")
	entry, err := findEntry(entries, nameOrID)
	if err != nil {
		return Conversation{}, err
	}
	current := parseView(snap, &sb)
	if current.Conversation == nil || !strings.EqualFold(current.Conversation.Name, entry.Chat.Name) {
		err := c.UIA.Select(snap.Token, entry.Index)
		// Select activates Teams; the conversation is read through UI
		// Automation, which does not need it in front.
		w32.GiveBackForeground(c.HWND, uintptr(state.ForegroundHWND))
		if err != nil {
			return Conversation{}, fmt.Errorf("open %q: %w", nameOrID, err)
		}
	}
	previous := ""
	if current.Conversation != nil {
		previous = current.Conversation.Name
	}
	snap, err = c.waitForConversation(entry.Chat.Name, previous, 4*time.Second)
	if err != nil {
		return Conversation{}, err
	}
	conv := ParseConversation(snap.Elements, limit)
	if conv.Chat.Name == "" {
		conv.Chat.Name = entry.Chat.Name
	}
	if conv.Chat.Kind == "" {
		conv.Chat.Kind = entry.Chat.Kind
	}
	return conv, nil
}

// ReadChat reads the open conversation, or opens nameOrID first when given.
func (c *Client) ReadChat(nameOrID string, limit int) (Conversation, error) {
	if strings.TrimSpace(nameOrID) != "" {
		return c.OpenChat(nameOrID, limit)
	}
	snap, err := c.snapshot()
	if err != nil {
		return Conversation{}, err
	}
	conv := ParseConversation(snap.Elements, limit)
	if conv.Chat.Name == "" && len(conv.Messages) == 0 {
		return Conversation{}, errors.New("Microsoft Teams conversation pane is not open")
	}
	return conv, nil
}

// scrollTarget picks the nearest offscreen message in the scroll direction so
// ScrollIntoView actually moves the virtualized list.
func scrollTarget(elems []uia.Element, direction string) int {
	var bodies []int
	first, last := -1, -1
	for i, e := range elems {
		if e.Type != "group" || !strings.HasPrefix(e.AutomationID, "message-body-") {
			continue
		}
		bodies = append(bodies, i)
		if !e.Offscreen {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if len(bodies) == 0 {
		return -1
	}
	if direction == "up" {
		if first < 0 {
			return bodies[len(bodies)-1]
		}
		for _, b := range bodies {
			if b < first {
				return b
			}
		}
		return first
	}
	if last < 0 {
		return bodies[0]
	}
	for i := len(bodies) - 1; i >= 0; i-- {
		if bodies[i] > last {
			return bodies[i]
		}
	}
	return last
}

// ScrollMessages scrolls the conversation message list up or down using
// ScrollIntoView on the message bodies at the viewport edge.
func (c *Client) ScrollMessages(direction string, steps, limit int) (Conversation, error) {
	direction = strings.ToLower(strings.TrimSpace(direction))
	if direction != "up" && direction != "down" {
		return Conversation{}, fmt.Errorf("direction must be up or down")
	}
	restore := c.keepMinimizedForAutomation()
	defer restore()
	state, err := c.PrepareInteraction()
	if err != nil {
		return Conversation{}, err
	}
	defer c.RestoreView(state)
	if steps <= 0 {
		steps = 1
	}
	for n := 0; n < steps; n++ {
		snap, err := c.snapshot()
		if err != nil {
			return Conversation{}, fmt.Errorf("scroll %s step %d of %d: %w", direction, n+1, steps, err)
		}
		target := scrollTarget(snap.Elements, direction)
		if target < 0 {
			return Conversation{}, fmt.Errorf("could not scroll %s: no message target found on step %d of %d", direction, n+1, steps)
		}
		if err := c.UIA.ScrollIntoView(snap.Token, target); err != nil {
			return Conversation{}, fmt.Errorf("scroll %s step %d of %d: %w", direction, n+1, steps, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	snap, err := c.snapshot()
	if err != nil {
		return Conversation{}, err
	}
	return ParseConversation(snap.Elements, limit), nil
}
