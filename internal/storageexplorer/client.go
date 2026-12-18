//go:build windows

// Package storageexplorer drives Microsoft Azure Storage Explorer through UI
// Automation.
package storageexplorer

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"goui/internal/appwin"
	"goui/internal/uia"
	"goui/internal/w32"
)

// mainWindow selects the Azure Storage Explorer main window.
var mainWindow = appwin.Match{
	Name:      "Microsoft Azure Storage Explorer",
	Processes: []string{"storageexplorer.exe"},
	Classes:   []string{"chrome_widgetwin"},
	Title:     "storage explorer",
}

// FindWindow locates the Azure Storage Explorer main window. hwnd may be zero
// to search, or an existing window handle to use directly.
func FindWindow(hwnd uintptr) (uintptr, error) {
	return appwin.Resolve(hwnd, mainWindow)
}

var errNodeNameRequired = errors.New("node name is required")

func errNodeNotFound(name string) error {
	return fmt.Errorf("node %q not found in the resource tree", name)
}

// Client provides background UIA access to Azure Storage Explorer.
type Client struct {
	HWND uintptr
	UIA  *uia.Client
}

// New attaches to an already running Azure Storage Explorer.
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
		return uia.Snapshot{}, errors.New("Azure Storage Explorer client is closed")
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

// readProperties reads the Properties panel label/value pairs.
func (c *Client) readProperties(snap uia.Snapshot) []Property {
	props := []Property{}
	for i, e := range snap.Elements {
		if e.Type != "edit" || !strings.HasPrefix(e.AutomationID, "property-label-") {
			continue
		}
		if !c.UIA.HasPattern(snap.Token, i, uia.PatternValue) {
			continue
		}
		v, err := c.UIA.Value(snap.Token, i)
		if err != nil {
			continue
		}
		props = append(props, Property{Name: strings.TrimSpace(e.Name), Value: v})
	}
	return props
}

// Status describes the current Azure Storage Explorer view.
func (c *Client) Status() (Status, error) {
	snap, err := c.snapshot()
	if err != nil {
		return Status{}, err
	}
	st := parseStatus(snap.Elements)
	st.HWND = uint64(snap.HWND)
	st.Properties = c.readProperties(snap)
	return st, nil
}

// Nodes lists the resource tree with depth and selection state.
func (c *Client) Nodes() ([]Node, error) {
	snap, err := c.snapshot()
	if err != nil {
		return nil, err
	}
	nodes := parseNodes(snap.Elements)
	if nodes == nil {
		nodes = []Node{}
	}
	return nodes, nil
}

// Properties reads the Properties panel for the current selection.
func (c *Client) Properties() ([]Property, error) {
	snap, err := c.snapshot()
	if err != nil {
		return nil, err
	}
	return c.readProperties(snap), nil
}

// SelectNode selects a resource-tree node by name or id, reads its properties,
// then restores the previously selected node.
func (c *Client) SelectNode(nameOrID string) (NodeStatus, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	snap, err := c.snapshot()
	if err != nil {
		return NodeStatus{}, err
	}
	nodes := parseNodes(snap.Elements)
	target, err := findNode(nodes, nameOrID)
	if err != nil {
		return NodeStatus{}, err
	}
	previous := selectedNode(nodes)
	prevName := ""
	if previous != nil {
		prevName = previous.Name
	}
	if target.Offscreen {
		_ = c.UIA.ScrollIntoView(snap.Token, target.Index)
		time.Sleep(300 * time.Millisecond)
		if snap, err = c.snapshot(); err != nil {
			return NodeStatus{}, err
		}
		if fresh, ferr := findNode(parseNodes(snap.Elements), nameOrID); ferr == nil {
			target = fresh
		}
	}
	if !target.Selected {
		if err := c.UIA.Select(snap.Token, target.Index); err != nil {
			return NodeStatus{}, fmt.Errorf("select node %q: %w", nameOrID, err)
		}
		time.Sleep(600 * time.Millisecond)
	}
	res := NodeStatus{Node: target, Properties: []Property{}}
	if snap, err = c.snapshot(); err == nil {
		freshNodes := parseNodes(snap.Elements)
		if cur := selectedNode(freshNodes); cur != nil {
			res.Node = *cur
		}
		res.Properties = c.readProperties(snap)
		// Restore the user's previous selection.
		if prevName != "" && !strings.EqualFold(prevName, res.Node.Name) {
			if prev, perr := findNode(freshNodes, prevName); perr == nil {
				if c.UIA.Select(snap.Token, prev.Index) == nil {
					time.Sleep(200 * time.Millisecond)
				}
			}
		}
	}
	return res, nil
}

// Blobs lists the Blob Explorer grid rows, optionally filtered by a
// case-insensitive name substring. limit <= 0 returns all rows.
func (c *Client) Blobs(filter string, limit int) ([]Blob, error) {
	snap, err := c.snapshot()
	if err != nil {
		return nil, err
	}
	blobs := parseBlobs(snap.Elements)
	lower := strings.ToLower(strings.TrimSpace(filter))
	out := []Blob{}
	for _, b := range blobs {
		if lower != "" && !strings.Contains(strings.ToLower(b.Name), lower) {
			continue
		}
		out = append(out, b)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

// OpenContainer selects an account/container node in the resource tree and
// reports the tab serving it. Existing tabs are reused by the app; TabReused
// says whether the container already had one. The selection is intentionally
// left on the opened node.
func (c *Client) OpenContainer(nameOrID string) (ContainerResult, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	snap, err := c.snapshot()
	if err != nil {
		return ContainerResult{}, err
	}
	nodes := parseNodes(snap.Elements)
	target, err := findNode(nodes, nameOrID)
	if err != nil {
		return ContainerResult{}, err
	}
	before := contentTabs(snap.Elements)
	if target.Offscreen {
		_ = c.UIA.ScrollIntoView(snap.Token, target.Index)
		time.Sleep(300 * time.Millisecond)
		if snap, err = c.snapshot(); err != nil {
			return ContainerResult{}, err
		}
		if fresh, ferr := findNode(parseNodes(snap.Elements), nameOrID); ferr == nil {
			target = fresh
		}
	}
	if !target.Selected {
		if err := c.UIA.Select(snap.Token, target.Index); err != nil {
			return ContainerResult{}, fmt.Errorf("open container %q: %w", nameOrID, err)
		}
	}
	time.Sleep(800 * time.Millisecond)
	res := ContainerResult{Node: target}
	if snap, err = c.snapshot(); err == nil {
		res.ActiveTab = activeTab(snap.Elements)
		res.BlobPath = parseBlobPath(snap.Elements)
		res.BlobCount = len(parseBlobs(snap.Elements))
		for _, tab := range before {
			if strings.EqualFold(tab, res.ActiveTab) {
				res.TabReused = true
				break
			}
		}
	}
	return res, nil
}

// CurrentPath returns the Blob Explorer breadcrumb path (container/.../dir).
func (c *Client) CurrentPath() (string, error) {
	snap, err := c.snapshot()
	if err != nil {
		return "", err
	}
	return parseBlobPath(snap.Elements), nil
}

// Navigate types path into the Blob Explorer address bar and waits until the
// breadcrumb matches (exactly or as a suffix). It restores a minimized window
// while working.
func (c *Client) Navigate(path string) (string, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	return c.navigate(path)
}

func (c *Client) navigate(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return c.CurrentPath()
	}
	snap, err := c.snapshot()
	if err != nil {
		return "", err
	}
	barIdx := -1
	for i, e := range snap.Elements {
		if e.Type == "button" && e.Name == "address bar" {
			barIdx = i
			break
		}
	}
	if barIdx < 0 {
		return "", errors.New("Blob Explorer address bar not found")
	}
	editIdx := -1
	var edit uia.Element
	for j := barIdx + 1; j < len(snap.Elements) && j < barIdx+30; j++ {
		if snap.Elements[j].Type == "edit" {
			editIdx, edit = j, snap.Elements[j]
			break
		}
	}
	if editIdx < 0 {
		return "", errors.New("Blob Explorer address edit not found")
	}
	pt := w32.POINT{X: edit.Rect.X + 20, Y: edit.Rect.Y + edit.Rect.Height/2}
	pos, err := w32.ScreenToClient(c.HWND, pt)
	if err != nil {
		return "", err
	}
	if err := w32.PostMouseClick(c.HWND, pos.X, pos.Y, "left", false); err != nil {
		return "", err
	}
	time.Sleep(250 * time.Millisecond)
	for i := 0; i < 120; i++ {
		_ = w32.SendKeyBackground(c.HWND, w32.VK_BACK, false)
	}
	if err := w32.PostText(c.HWND, path, true); err != nil {
		return "", err
	}
	want := strings.ToLower(strings.Trim(path, "/"))
	deadline := time.Now().Add(12 * time.Second)
	current := ""
	for time.Now().Before(deadline) {
		time.Sleep(400 * time.Millisecond)
		if snap, err = c.snapshot(); err != nil {
			continue
		}
		current = parseBlobPath(snap.Elements)
		cur := strings.ToLower(strings.Trim(current, "/"))
		if cur == want || strings.HasSuffix(cur, "/"+want) || (want != "" && strings.HasSuffix(want, cur)) {
			return current, nil
		}
	}
	return current, fmt.Errorf("path %q did not open (current %q)", path, current)
}

// Tree lists everything under path recursively (path is a suffix of the Blob
// Explorer path; empty means the current directory). maxDepth limits directory
// descent (-1 = unlimited) and limit caps items (0 = unlimited). The original
// path is restored afterwards.
func (c *Client) Tree(path string, maxDepth, limit int) (TreeResult, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	orig, err := c.CurrentPath()
	if err != nil {
		return TreeResult{}, err
	}
	start := orig
	if strings.TrimSpace(path) != "" {
		if start, err = c.navigate(path); err != nil {
			return TreeResult{}, err
		}
	}
	cache := map[string][]Blob{}
	list := func(p string) ([]Blob, error) {
		if rows, ok := cache[p]; ok {
			return rows, nil
		}
		if cur, _ := c.CurrentPath(); !strings.EqualFold(cur, p) {
			if _, err := c.navigate(p); err != nil {
				return nil, err
			}
		}
		snap, err := c.snapshot()
		if err != nil {
			return nil, err
		}
		rows := parseBlobs(snap.Elements)
		cache[p] = rows
		return rows, nil
	}
	res := walk(start, maxDepth, limit, list)
	res.EndPath, _ = c.CurrentPath()
	if !strings.EqualFold(orig, res.EndPath) {
		if _, err := c.navigate(orig); err == nil {
			res.Restored = true
		}
	} else {
		res.Restored = true
	}
	return res, nil
}

// SetFilter sets the Blob Explorer prefix filter (case-sensitive) by focusing
// the filter box and typing into it, then returns the matching rows. An empty
// prefix clears the filter. The app filters on typed input, not on a
// programmatic value change.
func (c *Client) SetFilter(prefix string) ([]Blob, error) {
	snap, err := c.snapshot()
	if err != nil {
		return nil, err
	}
	editIdx := -1
	var edit uia.Element
	for i, e := range snap.Elements {
		if e.Type == "edit" && e.AutomationID == "hns-prefix-search-box" {
			editIdx, edit = i, e
			break
		}
	}
	if editIdx < 0 {
		return nil, errors.New("Blob Explorer prefix filter not found")
	}
	pt := w32.POINT{X: edit.Rect.X + edit.Rect.Width/2, Y: edit.Rect.Y + edit.Rect.Height/2}
	pos, err := w32.ScreenToClient(c.HWND, pt)
	if err != nil {
		return nil, err
	}
	if err := w32.PostMouseClick(c.HWND, pos.X, pos.Y, "left", false); err != nil {
		return nil, err
	}
	time.Sleep(200 * time.Millisecond)
	// Posted key messages cannot carry modifier state, so a posted Ctrl+A
	// would type a literal "a". Clear the box with Backspace instead.
	for i := 0; i < 80; i++ {
		_ = w32.SendKeyBackground(c.HWND, w32.VK_BACK, false)
	}
	if prefix != "" {
		if err := w32.PostText(c.HWND, prefix, true); err != nil {
			return nil, err
		}
	} else {
		_ = w32.SendKeyBackground(c.HWND, w32.VK_RETURN, false)
	}
	// The grid reloads asynchronously; poll until rows appear (or give up for
	// a legitimately empty prefix).
	var blobs []Blob
	for i := 0; i < 15; i++ {
		time.Sleep(400 * time.Millisecond)
		if snap, err = c.snapshot(); err != nil {
			return nil, err
		}
		blobs = parseBlobs(snap.Elements)
		if len(blobs) > 0 || prefix == "" && i >= 3 {
			break
		}
	}
	return blobs, nil
}

// SortBlobs sorts the Blob Explorer grid by the Last Modified column,
// descending or ascending, by invoking the column header until the row order
// matches. It returns the rows (optionally limited).
func (c *Client) SortBlobs(descending bool, limit int) ([]Blob, error) {
	for attempt := 0; attempt < 3; attempt++ {
		snap, err := c.snapshot()
		if err != nil {
			return nil, err
		}
		blobs := parseBlobs(snap.Elements)
		if desc, ok := blobOrder(blobs); ok && desc == descending {
			return trimBlobs(blobs, limit), nil
		}
		hdr := -1
		for i, e := range snap.Elements {
			if e.Type == "button" && strings.Contains(e.ClassName, "cell header") &&
				strings.EqualFold(strings.TrimSpace(e.Name), "Last Modified") {
				hdr = i
				break
			}
		}
		if hdr < 0 {
			return nil, errors.New("Last Modified column header not found")
		}
		if err := c.UIA.Invoke(snap.Token, hdr); err != nil {
			return nil, fmt.Errorf("sort by Last Modified: %w", err)
		}
		time.Sleep(700 * time.Millisecond)
	}
	snap, err := c.snapshot()
	if err != nil {
		return nil, err
	}
	return trimBlobs(parseBlobs(snap.Elements), limit), nil
}

// BreakLease right-clicks a blob row and inspects the Break Lease action. With
// confirm=false it only reports availability (the context menu is dismissed).
// With confirm=true it invokes Break Lease and answers the app's confirmation
// dialog's affirmative button. The caller is responsible for having asked the
// user before confirming.
func (c *Client) BreakLease(blobName string, confirm bool) (LeaseResult, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	snap, err := c.snapshot()
	if err != nil {
		return LeaseResult{}, err
	}
	blob, err := findBlob(parseBlobs(snap.Elements), blobName)
	if err != nil {
		return LeaseResult{}, err
	}
	res := LeaseResult{Blob: blob}
	if blob.Offscreen {
		_ = c.UIA.ScrollIntoView(snap.Token, blob.rowIndex)
		time.Sleep(400 * time.Millisecond)
		if snap, err = c.snapshot(); err != nil {
			return res, err
		}
		if fresh, ferr := findBlob(parseBlobs(snap.Elements), blobName); ferr == nil {
			blob, res.Blob = fresh, fresh
		}
	}
	row := snap.Elements[blob.rowIndex]
	pt := w32.POINT{X: row.Rect.X + 60, Y: row.Rect.Y + row.Rect.Height/2}
	client, err := w32.ScreenToClient(c.HWND, pt)
	if err != nil {
		return res, err
	}
	if err := w32.PostMouseClick(c.HWND, client.X, client.Y, "right", false); err != nil {
		return res, err
	}
	time.Sleep(700 * time.Millisecond)
	menu, err := c.snapshot()
	if err != nil {
		return res, err
	}
	dismiss := func() { _ = w32.SendKeyBackground(c.HWND, w32.VK_ESCAPE, false) }
	leaseIdx := -1
	for i, e := range menu.Elements {
		if strings.Contains(e.ClassName, "MenuItemView") && strings.EqualFold(strings.TrimSpace(e.Name), "Break Lease") {
			leaseIdx = i
			break
		}
	}
	if leaseIdx < 0 {
		dismiss()
		return res, errors.New("Break Lease not found in the blob context menu")
	}
	res.MenuEnabled = !menu.Elements[leaseIdx].Disabled
	if !res.MenuEnabled {
		dismiss()
		res.Action = "unavailable"
		res.Message = "Break Lease is disabled; the blob has no active lease"
		return res, nil
	}
	if !confirm {
		dismiss()
		res.Action = "needs_confirmation"
		res.Message = "Break Lease is available; call again with confirm=true to break the lease"
		return res, nil
	}
	if err := c.UIA.Invoke(menu.Token, leaseIdx); err != nil {
		dismiss()
		return res, fmt.Errorf("break lease: %w", err)
	}
	time.Sleep(800 * time.Millisecond)
	if dlg, derr := c.snapshot(); derr == nil {
		if p, okIdx := findLeaseDialog(dlg.Elements); p != nil {
			res.Prompt = p
			if okIdx >= 0 {
				if err := c.UIA.Invoke(dlg.Token, okIdx); err != nil {
					res.Action = "dialog_pending"
					res.Message = "the app is asking for confirmation; answer it in the app"
					return res, nil
				}
				time.Sleep(800 * time.Millisecond)
				res.Action = "broken"
				res.Message = "lease break confirmed"
				return res, nil
			}
			res.Action = "dialog_pending"
			res.Message = "the app is asking for confirmation; answer it in the app"
			return res, nil
		}
	}
	res.Action = "broken"
	res.Message = "Break Lease invoked"
	return res, nil
}
