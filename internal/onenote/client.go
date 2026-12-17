//go:build windows

package onenote

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"goui/internal/uia"
	"goui/internal/w32"
)

type Client struct {
	HWND uintptr
	UIA  *uia.Client
}

func FindWindow(hwnd uintptr) (uintptr, error) {
	if hwnd != 0 {
		if w32.IsWindow(hwnd) {
			h := w32.RootWindow(hwnd)
			process := strings.ToLower(w32.ProcessName(w32.WindowPID(h)))
			title := w32.WindowCaption(h)
			class := w32.ClassName(h)
			if process == "onenote.exe" && class == "Framework::CFrame" &&
				strings.Contains(strings.ToLower(title), "onenote") {
				return h, nil
			}
			if process == "onenote.exe" && strings.Contains(strings.ToLower(title), "onenote") {
				return h, nil
			}
			return 0, fmt.Errorf("window %#x is not the OneNote main frame", hwnd)
		}
		return 0, fmt.Errorf("OneNote window %#x does not exist", hwnd)
	}
	var found uintptr
	w32.EnumTopLevel(func(h uintptr) bool {
		process := strings.ToLower(w32.ProcessName(w32.WindowPID(h)))
		title := strings.ToLower(w32.WindowCaption(h))
		class := w32.ClassName(h)
		if w32.IsWindowVisible(h) &&
			(process == "onenote.exe" || process == "onenoteim.exe") &&
			(class == "Framework::CFrame" || strings.Contains(title, "onenote")) {
			found = h
			return false
		}
		return true
	})
	if found == 0 {
		if err := w32.OpenURL("onenote:"); err != nil {
			return 0, fmt.Errorf("open OneNote: %w", err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			w32.EnumTopLevel(func(h uintptr) bool {
				process := strings.ToLower(w32.ProcessName(w32.WindowPID(h)))
				title := strings.ToLower(w32.WindowCaption(h))
				class := w32.ClassName(h)
				if w32.IsWindowVisible(h) &&
					(process == "onenote.exe" || process == "onenoteim.exe") &&
					(class == "Framework::CFrame" || strings.Contains(title, "onenote")) {
					found = h
					return false
				}
				return true
			})
			if found != 0 {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	if found == 0 {
		return 0, errors.New("OneNote window not found; tried the onenote: protocol")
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
		return uia.Snapshot{}, errors.New("OneNote client is closed")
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

func (c *Client) Status() (Status, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	snap, err := c.snapshot()
	if err != nil {
		return Status{}, err
	}
	return c.statusFromSnapshot(snap), nil
}

func (c *Client) statusFromSnapshot(snap uia.Snapshot) Status {
	status := Status{HWND: uint64(snap.HWND)}
	if len(snap.Elements) > 0 {
		status.WindowTitle = strings.TrimSpace(snap.Elements[0].Name)
	}
	var tabs []Tab
	var navigation []NavigationItem
	pageOrdinal := 0
	otherOrdinal := map[string]int{}
	for i, e := range snap.Elements {
		name := strings.TrimSpace(e.Name)
		if name == "" {
			continue
		}
		switch e.Type {
		case "tabitem":
			selected := c.UIA.IsSelected(snap.Token, i)
			tabs = append(tabs, Tab{Name: name, Selected: selected, Index: i})
			if selected {
				status.ActiveTab = name
			}
		case "treeitem", "listitem", "hyperlink":
			ordinal := 0
			switch e.Type {
			case "listitem":
				pageOrdinal++
				ordinal = pageOrdinal
			default:
				otherOrdinal[e.Type]++
				ordinal = otherOrdinal[e.Type]
			}
			id := fmt.Sprintf("%s:%d", e.Type, ordinal)
			navigation = append(navigation, NavigationItem{Name: name, Kind: e.Type, Index: i, ID: id})
			if e.Type == "listitem" && c.UIA.IsSelected(snap.Token, i) {
				status.ActiveTab = name
			}
		}
	}
	status.Tabs = tabs
	status.Navigation = navigation
	if status.ActiveTab == "" {
		title := strings.TrimSpace(status.WindowTitle)
		title = strings.TrimSuffix(title, " - OneNote")
		status.ActiveTab = title
	}
	status.Writable = strings.Contains(status.ActiveTab, "[W]")
	return status
}

func (c *Client) findNavigation(snap uia.Snapshot, name string) (int, string, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, "", false
	}
	lower := strings.ToLower(name)
	for i, e := range snap.Elements {
		if e.Name != "" && strings.EqualFold(strings.TrimSpace(e.Name), name) &&
			(e.Type == "tabitem" || e.Type == "treeitem" || e.Type == "listitem" || e.Type == "hyperlink") {
			return i, e.Type, true
		}
	}
	for i, e := range snap.Elements {
		if e.Name != "" && strings.Contains(strings.ToLower(strings.TrimSpace(e.Name)), lower) &&
			(e.Type == "tabitem" || e.Type == "treeitem" || e.Type == "listitem" || e.Type == "hyperlink") {
			return i, e.Type, true
		}
	}
	return 0, "", false
}

func (c *Client) findNavigationCandidates(snap uia.Snapshot, name string) []NavigationItem {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	var exact []NavigationItem
	var partial []NavigationItem
	pageOrdinal := 0
	otherOrdinal := map[string]int{}
	for i, e := range snap.Elements {
		itemName := strings.TrimSpace(e.Name)
		if itemName == "" || (e.Type != "tabitem" && e.Type != "treeitem" && e.Type != "listitem" && e.Type != "hyperlink") {
			continue
		}
		ordinal := 0
		if e.Type == "listitem" {
			pageOrdinal++
			ordinal = pageOrdinal
		} else {
			otherOrdinal[e.Type]++
			ordinal = otherOrdinal[e.Type]
		}
		item := NavigationItem{Name: itemName, Kind: e.Type, Index: i, ID: fmt.Sprintf("%s:%d", e.Type, ordinal)}
		if strings.EqualFold(itemName, name) {
			exact = append(exact, item)
		} else if strings.Contains(strings.ToLower(itemName), strings.ToLower(name)) {
			partial = append(partial, item)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return partial
}

func (c *Client) findNavigationByID(snap uia.Snapshot, id string) (int, string, bool) {
	id = strings.TrimSpace(id)
	status := c.statusFromSnapshot(snap)
	for _, item := range status.Navigation {
		if item.ID == id {
			return item.Index, item.Kind, true
		}
	}
	return 0, "", false
}

func (c *Client) Open(name string, id ...string) (NavigationResult, error) {
	name = strings.TrimSpace(name)
	selectedID := ""
	if len(id) > 0 {
		selectedID = strings.TrimSpace(id[0])
	}
	if name == "" && selectedID == "" {
		return NavigationResult{}, errors.New("OneNote navigation name is required")
	}
	restoreAutomation := c.keepMinimizedForAutomation()
	defer restoreAutomation()
	originalForeground := w32.RootWindow(w32.GetForegroundWindow())
	originalMinimized := w32.IsIconic(c.HWND)
	originalMaximized := w32.IsZoomed(c.HWND)
	originalVisible := w32.IsWindowVisible(c.HWND)
	restoreState := func() {
		currentMinimized := w32.IsIconic(c.HWND)
		currentMaximized := w32.IsZoomed(c.HWND)
		currentVisible := w32.IsWindowVisible(c.HWND)
		if originalVisible != currentVisible {
			if originalVisible {
				w32.ShowWindow(c.HWND, w32.SW_SHOW)
			} else {
				w32.ShowWindow(c.HWND, w32.SW_HIDE)
			}
		} else if originalMinimized && !currentMinimized {
			w32.ShowWindow(c.HWND, w32.SW_SHOWMIN)
		} else if !originalMinimized && currentMinimized {
			w32.ShowWindow(c.HWND, w32.SW_RESTORE)
		} else if originalMaximized && !currentMaximized {
			w32.ShowWindow(c.HWND, w32.SW_MAXIMIZE)
		} else if !originalMaximized && currentMaximized {
			w32.ShowWindow(c.HWND, w32.SW_RESTORE)
		}

		currentForeground := w32.RootWindow(w32.GetForegroundWindow())
		if originalForeground != 0 && originalForeground != w32.RootWindow(c.HWND) &&
			currentForeground == w32.RootWindow(c.HWND) {
			_ = w32.EnsureForeground(originalForeground, time.Second)
		}
	}
	defer restoreState()
	snap, err := c.snapshot()
	if err != nil {
		return NavigationResult{}, err
	}
	var index int
	var kind string
	var ok bool
	if selectedID != "" {
		index, kind, ok = c.findNavigationByID(snap, selectedID)
		if !ok {
			return NavigationResult{}, fmt.Errorf("OneNote navigation id %q not found", selectedID)
		}
		if name == "" {
			for _, item := range c.statusFromSnapshot(snap).Navigation {
				if item.ID == selectedID {
					name = item.Name
					break
				}
			}
		}
	} else {
		candidates := c.findNavigationCandidates(snap, name)
		if len(candidates) == 0 {
			return NavigationResult{}, fmt.Errorf("OneNote navigation item %q not found", name)
		}
		if len(candidates) > 1 {
			status := c.statusFromSnapshot(snap)
			return NavigationResult{
				Status:     status,
				Ambiguous:  true,
				Candidates: candidates,
			}, nil
		}
		index = candidates[0].Index
		kind = candidates[0].Kind
		name = candidates[0].Name
		ok = true
	}
	if c.UIA.HasPattern(snap.Token, index, uia.PatternScrollItem) {
		if err := c.UIA.ScrollIntoView(snap.Token, index); err == nil {
			time.Sleep(300 * time.Millisecond)
			if fresh, err := c.snapshot(); err == nil {
				snap = fresh
				if selectedID != "" {
					if freshIndex, _, found := c.findNavigationByID(snap, selectedID); found {
						index = freshIndex
					}
				} else if freshIndex, _, found := c.findNavigation(snap, name); found {
					index = freshIndex
				}
			}
		}
	}
	titleMatches := func() bool {
		title := strings.ToLower(strings.TrimSpace(w32.WindowCaption(c.HWND)))
		target := strings.ToLower(name)
		if strings.Contains(title, target) {
			return true
		}
		if fresh, err := c.snapshot(); err == nil {
			status := c.statusFromSnapshot(fresh)
			if strings.EqualFold(strings.TrimSpace(status.ActiveTab), name) {
				return true
			}
		}
		runes := []rune(target)
		prefixLen := 24
		if len(runes) < prefixLen {
			prefixLen = len(runes)
		}
		if prefixLen > 0 && strings.Contains(title, string(runes[:prefixLen])) {
			return true
		}
		return false
	}

	activate := func() error {
		if c.UIA.HasPattern(snap.Token, index, uia.PatternInvoke) {
			return c.UIA.Invoke(snap.Token, index)
		}
		if c.UIA.HasPattern(snap.Token, index, uia.PatternSelectionItem) {
			return c.UIA.Select(snap.Token, index)
		}
		if c.UIA.HasPattern(snap.Token, index, uia.PatternExpandCollapse) {
			return c.UIA.Expand(snap.Token, index, true)
		}
		return fmt.Errorf("OneNote item %q (%s) cannot be invoked or selected", name, kind)
	}

	// OneNote list items sometimes require selection before activation.
	// Try the direct pattern first, then selection plus invoke.
	var firstErr error
	if c.UIA.HasPattern(snap.Token, index, uia.PatternInvoke) {
		firstErr = c.UIA.Invoke(snap.Token, index)
	} else if c.UIA.HasPattern(snap.Token, index, uia.PatternSelectionItem) {
		firstErr = c.UIA.Select(snap.Token, index)
	} else {
		firstErr = activate()
	}
	if firstErr != nil {
		return NavigationResult{}, firstErr
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if titleMatches() {
			fresh, err := c.snapshot()
			if err != nil {
				return NavigationResult{}, err
			}
			status := c.statusFromSnapshot(fresh)
			status.ActiveTab = name
			status.Writable = strings.Contains(status.ActiveTab, "[W]")
			return NavigationResult{Status: status, Opened: name}, nil
		}
		time.Sleep(150 * time.Millisecond)
	}

	// If direct invoke left the UI unchanged, select and invoke through a
	// fresh snapshot. This is necessary for some OneNote page-list listitems.
	if c.UIA.HasPattern(snap.Token, index, uia.PatternSelectionItem) {
		if err := c.UIA.Select(snap.Token, index); err == nil {
			time.Sleep(300 * time.Millisecond)
			if fresh, err := c.snapshot(); err == nil {
				snap = fresh
				if selectedID != "" {
					if freshIndex, _, found := c.findNavigationByID(snap, selectedID); found {
						index = freshIndex
					}
				} else if freshIndex, _, found := c.findNavigation(snap, name); found {
					index = freshIndex
				}
			}
			if c.UIA.HasPattern(snap.Token, index, uia.PatternInvoke) {
				if err := c.UIA.Invoke(snap.Token, index); err != nil {
					return NavigationResult{}, err
				}
			}
		}
	}

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if titleMatches() {
			fresh, err := c.snapshot()
			if err != nil {
				return NavigationResult{}, err
			}
			status := c.statusFromSnapshot(fresh)
			status.ActiveTab = name
			status.Writable = strings.Contains(status.ActiveTab, "[W]")
			return NavigationResult{Status: status, Opened: name}, nil
		}
		time.Sleep(150 * time.Millisecond)
	}

	// OneNote's list items can expose Invoke/Selection patterns that report
	// success without actually changing the page. Use the element rectangle as
	// a verified background mouse fallback.
	if index >= 0 && index < len(snap.Elements) {
		rect := snap.Elements[index].Rect
		if rect.Width > 0 && rect.Height > 0 {
			screen := w32.POINT{
				X: rect.X + rect.Width/2,
				Y: rect.Y + rect.Height/2,
			}
			target := w32.WindowFromPoint(screen)
			if target == 0 {
				target = c.HWND
			}
			if client, err := w32.ScreenToClient(target, screen); err == nil {
				lparam := uintptr(uint32(uint16(client.X)) | uint32(uint16(client.Y))<<16)
				w32.PostMessage(target, w32.WM_LBUTTONDOWN, w32.MK_LBUTTON, lparam)
				time.Sleep(20 * time.Millisecond)
				w32.PostMessage(target, w32.WM_LBUTTONUP, 0, lparam)
				time.Sleep(300 * time.Millisecond)
			}
		}
	}

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if titleMatches() {
			fresh, err := c.snapshot()
			if err != nil {
				return NavigationResult{}, err
			}
			status := c.statusFromSnapshot(fresh)
			status.ActiveTab = name
			status.Writable = strings.Contains(status.ActiveTab, "[W]")
			return NavigationResult{Status: status, Opened: name}, nil
		}
		time.Sleep(150 * time.Millisecond)
	}

	fresh, err := c.snapshot()
	if err != nil {
		return NavigationResult{}, err
	}
	status := c.statusFromSnapshot(fresh)
	return NavigationResult{}, fmt.Errorf("OneNote item %q was activated but the window did not reach that page (still %q)", name, status.ActiveTab)
}

func (c *Client) Read() (Note, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	snap, err := c.snapshot()
	if err != nil {
		return Note{}, err
	}
	status := c.statusFromSnapshot(snap)
	title := status.ActiveTab
	if title == "" {
		title = status.WindowTitle
	}
	var lines []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			lines = append(lines, s)
		}
	}
	for i, e := range snap.Elements {
		if e.Type == "document" || e.Type == "edit" || e.Type == "text" {
			if e.Name != "" {
				add(e.Name)
			}
			if c.UIA.HasPattern(snap.Token, i, uia.PatternValue) {
				if value, err := c.UIA.Value(snap.Token, i); err == nil {
					add(value)
				}
			}
			if e.Type == "document" {
				if descendants, err := c.UIA.RawDescendants(snap.Token, i, 40); err == nil {
					for _, d := range descendants {
						if d.Type == "text" || d.Type == "edit" || d.Type == "document" {
							add(d.Name)
						}
					}
				}
			}
		}
	}
	text := strings.Join(lines, "\n")
	const maxText = 100000
	truncated := len(text) > maxText
	if truncated {
		text = text[:maxText]
	}
	return Note{HWND: uint64(snap.HWND), Title: title, Tab: status.ActiveTab, Text: text, Truncated: truncated}, nil
}

func (c *Client) Write(target, text string, append bool, targetID ...string) (WriteResult, error) {
	if strings.TrimSpace(text) == "" {
		return WriteResult{}, errors.New("text is required")
	}
	restore := c.keepMinimizedForAutomation()
	defer restore()
	if target != "" {
		selectedID := ""
		if len(targetID) > 0 {
			selectedID = strings.TrimSpace(targetID[0])
		}
		result, err := c.Open(target, selectedID)
		if err != nil {
			return WriteResult{}, err
		}
		if result.Ambiguous {
			return WriteResult{}, errors.New("target is ambiguous; pass a navigation id from onenote_open candidates")
		}
	}
	snap, err := c.snapshot()
	if err != nil {
		return WriteResult{}, err
	}
	status := c.statusFromSnapshot(snap)
	if !status.Writable {
		return WriteResult{}, fmt.Errorf("refusing to write: active OneNote tab %q does not contain [W]", status.ActiveTab)
	}

	finalText := text
	if append {
		if existing, err := c.Read(); err == nil {
			if existing.Text != "" {
				finalText = existing.Text + "\n" + text
			}
		}
	}

	var setErr error
	for i, e := range snap.Elements {
		if e.Type != "document" && e.Type != "edit" {
			continue
		}
		if c.UIA.HasPattern(snap.Token, i, uia.PatternValue) {
			if err := c.UIA.SetValue(snap.Token, i, finalText); err == nil {
				time.Sleep(300 * time.Millisecond)
				fresh, ferr := c.snapshot()
				if ferr == nil {
					status = c.statusFromSnapshot(fresh)
				}
				return WriteResult{Status: status, Tab: status.ActiveTab, Text: text, Append: append}, nil
			} else {
				setErr = err
			}
		}
	}
	if setErr != nil {
		return WriteResult{}, fmt.Errorf("OneNote document does not support UIA writing: %w", setErr)
	}
	return WriteResult{}, errors.New("OneNote document or edit control does not support UIA ValuePattern writing")
}
