//go:build windows

package word

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"goui/internal/appwin"
	"goui/internal/uia"
	"goui/internal/w32"
)

// Client drives one Word window through UI Automation.
type Client struct {
	HWND uintptr
	UIA  *uia.Client
}

// mainWindow selects the Word main frame (OpusApp).
var mainWindow = appwin.Match{
	Name:      "Microsoft Word",
	Processes: []string{"winword.exe"},
	Classes:   []string{"opusapp"},
}

// FindWindow returns hwnd's root window when it is Word, else the best Word
// main window. It never starts Word: open a document first.
func FindWindow(hwnd uintptr) (uintptr, error) {
	if hwnd != 0 {
		if !w32.IsWindow(hwnd) {
			return 0, fmt.Errorf("Word window %#x does not exist", hwnd)
		}
		h := w32.RootWindow(hwnd)
		if p := strings.ToLower(w32.ProcessName(w32.WindowPID(h))); p != "winword.exe" {
			return 0, fmt.Errorf("window %#x is not Microsoft Word (process %q)", hwnd, p)
		}
		appwin.RestoreIfHidden(h)
		return h, nil
	}
	found, err := appwin.Find(mainWindow)
	if err != nil {
		return 0, fmt.Errorf("%w: open a document first", err)
	}
	return found, nil
}

// New finds the Word window and returns a client for it.
func New(hwnd uintptr) (*Client, error) {
	h, err := FindWindow(hwnd)
	if err != nil {
		return nil, err
	}
	return &Client{HWND: h, UIA: uia.NewClient()}, nil
}

// Close releases the UI Automation client.
func (c *Client) Close() {
	if c != nil && c.UIA != nil {
		c.UIA.Close()
	}
}

func (c *Client) snapshot() (uia.Snapshot, error) {
	if c == nil || c.UIA == nil {
		return uia.Snapshot{}, errors.New("Word client is closed")
	}
	return c.UIA.Snapshot(c.HWND)
}

// windowLocks serializes the calls of one Word window: the MCP server runs tool
// calls concurrently, and two calls must not show/minimize the window or drive
// its document at the same time.
var (
	windowLocksMu sync.Mutex
	windowLocks   = map[uintptr]*sync.Mutex{}
)

func (c *Client) lockWindow() func() {
	windowLocksMu.Lock()
	mu := windowLocks[c.HWND]
	if mu == nil {
		mu = &sync.Mutex{}
		windowLocks[c.HWND] = mu
	}
	windowLocksMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

// keepMinimizedForAutomation shows a minimized Word window without activation
// for the duration of one call and puts it back afterwards.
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

// documentIndex finds Word's document element (the TextPattern source). It is
// the document control with the _WwG class, or the Body edit in some builds.
func documentIndex(snap uia.Snapshot) (int, error) {
	fallback := -1
	for i, e := range snap.Elements {
		if strings.EqualFold(e.Type, "document") && strings.EqualFold(e.ClassName, "_WwG") {
			return i, nil
		}
		if fallback < 0 && strings.EqualFold(e.AutomationID, "Body") && strings.EqualFold(e.Type, "edit") {
			fallback = i
		}
	}
	if fallback >= 0 {
		return fallback, nil
	}
	return 0, errors.New("Word document element not found; is a document open?")
}

func (c *Client) nodes(snap uia.Snapshot) []Node {
	nodes := make([]Node, 0, len(snap.Elements))
	for i, e := range snap.Elements {
		nodes = append(nodes, Node{
			Index:        i,
			Type:         e.Type,
			Name:         e.Name,
			ClassName:    e.ClassName,
			AutomationID: e.AutomationID,
			Offscreen:    e.Offscreen,
		})
	}
	return nodes
}

func (c *Client) statusLocked() (Status, error) {
	snap, err := c.snapshot()
	if err != nil {
		return Status{}, err
	}
	st := Status{
		HWND:        uint64(snap.HWND),
		WindowTitle: strings.TrimSpace(w32.WindowCaption(c.HWND)),
	}
	st.Document = DocumentName(st.WindowTitle)
	var names []string
	for _, e := range snap.Elements {
		if strings.EqualFold(e.Type, "text") && e.Name != "" {
			names = append(names, e.Name)
		}
	}
	st.Words, st.ReadOnly = StatusInfo(names)
	if st.Words == 0 {
		if text, err := c.documentText(snap); err == nil {
			st.Words = CountWords(text)
		}
	}
	return st, nil
}

// documentText reads the document's text through TextPattern.
func (c *Client) documentText(snap uia.Snapshot) (string, error) {
	i, err := documentIndex(snap)
	if err != nil {
		return "", err
	}
	if !c.UIA.HasPattern(snap.Token, i, uia.PatternText) {
		return "", errors.New("Word document does not support the UI Automation TextPattern")
	}
	return c.UIA.Text(snap.Token, i)
}

// Status returns the open document, its word count and whether it is
// read-only.
func (c *Client) Status() (Status, error) {
	unlock := c.lockWindow()
	defer unlock()
	restore := c.keepMinimizedForAutomation()
	defer restore()
	return c.statusLocked()
}

// Read returns the open document's text. A max of 0 means 100000 characters;
// the hard cap is 1000000.
func (c *Client) Read(max int) (ReadResult, error) {
	unlock := c.lockWindow()
	defer unlock()
	restore := c.keepMinimizedForAutomation()
	defer restore()
	snap, err := c.snapshot()
	if err != nil {
		return ReadResult{}, err
	}
	text, err := c.documentText(snap)
	if err != nil {
		return ReadResult{}, err
	}
	if max <= 0 {
		max = 100000
	}
	if max > 1000000 {
		max = 1000000
	}
	text, truncated := Truncate(text, max)
	res := ReadResult{
		HWND:       uint64(snap.HWND),
		Document:   DocumentName(strings.TrimSpace(w32.WindowCaption(c.HWND))),
		Text:       text,
		Paragraphs: Paragraphs(text),
		Words:      CountWords(text),
		Chars:      len(text),
		Truncated:  truncated,
	}
	return res, nil
}

// Snapshot returns the plain UI Automation tree.
func (c *Client) Snapshot(max int) ([]Node, error) {
	unlock := c.lockWindow()
	defer unlock()
	restore := c.keepMinimizedForAutomation()
	defer restore()
	snap, err := c.snapshot()
	if err != nil {
		return nil, err
	}
	nodes := c.nodes(snap)
	if max > 0 && len(nodes) > max {
		nodes = nodes[:max]
	}
	return nodes, nil
}
