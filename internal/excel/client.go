//go:build windows

package excel

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"goui/internal/appwin"
	"goui/internal/uia"
	"goui/internal/w32"
)

// Client drives one Excel window through UI Automation.
type Client struct {
	HWND uintptr
	UIA  *uia.Client
}

// mainWindow selects the Excel main frame (XLMAIN). Several workbooks can be
// open in one window; Excel also opens a second XLMAIN window for some dialogs.
var mainWindow = appwin.Match{
	Name:      "Microsoft Excel",
	Processes: []string{"excel.exe"},
	Classes:   []string{"xlmain"},
}

// FindWindow returns hwnd's root window when it is Excel, else the best Excel
// main window. It never starts Excel: open a workbook first.
func FindWindow(hwnd uintptr) (uintptr, error) {
	if hwnd != 0 {
		if !w32.IsWindow(hwnd) {
			return 0, fmt.Errorf("Excel window %#x does not exist", hwnd)
		}
		h := w32.RootWindow(hwnd)
		if p := strings.ToLower(w32.ProcessName(w32.WindowPID(h))); p != "excel.exe" {
			return 0, fmt.Errorf("window %#x is not Microsoft Excel (process %q)", hwnd, p)
		}
		appwin.RestoreIfHidden(h)
		return h, nil
	}
	found, err := appwin.Find(mainWindow)
	if err != nil {
		return 0, fmt.Errorf("%w: open a workbook first", err)
	}
	return found, nil
}

// New finds the Excel window and returns a client for it.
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
		return uia.Snapshot{}, errors.New("Excel client is closed")
	}
	return c.UIA.Snapshot(c.HWND)
}

// keepMinimizedForAutomation shows a minimized Excel window without activation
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

// maxValueReads bounds the per-cell value pattern calls in one snapshot.
const maxValueReads = 2000

// nodes converts a snapshot, reading the value and selection state of grid
// cells and the selection state of tab items.
func (c *Client) nodes(snap uia.Snapshot) []Node {
	nodes := make([]Node, 0, len(snap.Elements))
	for i, e := range snap.Elements {
		nodes = append(nodes, Node{
			Index:        i,
			Type:         e.Type,
			Name:         e.Name,
			ClassName:    e.ClassName,
			AutomationID: e.AutomationID,
			HelpText:     e.HelpText,
			Offscreen:    e.Offscreen,
		})
	}
	valueReads := 0
	for i := range nodes {
		n := &nodes[i]
		cell := isCellType(n.Type)
		tab := strings.EqualFold(n.Type, "tabitem")
		if !cell && !tab {
			continue
		}
		if c.UIA.HasPattern(snap.Token, n.Index, uia.PatternSelectionItem) {
			n.Selected = c.UIA.IsSelected(snap.Token, n.Index)
		}
		if cell && valueReads < maxValueReads && c.UIA.HasPattern(snap.Token, n.Index, uia.PatternValue) {
			valueReads++
			if v, err := c.UIA.Value(snap.Token, n.Index); err == nil {
				n.Value = v
			}
		}
	}
	return nodes
}

func (c *Client) statusLocked() (Status, error) {
	snap, err := c.snapshot()
	if err != nil {
		return Status{}, err
	}
	nodes := c.nodes(snap)
	st := Status{
		HWND:        uint64(snap.HWND),
		WindowTitle: strings.TrimSpace(w32.WindowCaption(c.HWND)),
	}
	st.Workbook = WorkbookName(st.WindowTitle)
	st.Sheets = SheetsFrom(nodes)
	st.ActiveSheet = ActiveSheet(st.Sheets)
	cells := ExtractCells(nodes)
	st.Cells = len(cells)
	st.Selection = SelectedCell(cells)
	if i := FindNamedEdit(nodes, "formula"); i >= 0 && c.UIA.HasPattern(snap.Token, i, uia.PatternValue) {
		if v, err := c.UIA.Value(snap.Token, i); err == nil {
			st.FormulaBar = v
		}
	}
	return st, nil
}

// Status returns the workbook, sheets, active sheet, selection and formula bar.
func (c *Client) Status() (Status, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	return c.statusLocked()
}

// Sheets lists the worksheet tabs.
func (c *Client) Sheets() ([]Sheet, error) {
	st, err := c.Status()
	if err != nil {
		return nil, err
	}
	return st.Sheets, nil
}

// Open selects a worksheet tab by name (exact first, then substring) and waits
// until it is the active sheet.
func (c *Client) Open(sheet string) (OpenResult, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	return c.openLocked(sheet)
}

func (c *Client) openLocked(sheet string) (OpenResult, error) {
	sheet = strings.TrimSpace(sheet)
	if sheet == "" {
		return OpenResult{}, errors.New("Excel sheet name is required")
	}
	snap, err := c.snapshot()
	if err != nil {
		return OpenResult{}, err
	}
	nodes := c.nodes(snap)
	sheets := SheetsFrom(nodes)
	target, found, _ := FindSheet(sheets, sheet)
	if !found {
		var names []string
		for _, s := range sheets {
			names = append(names, s.Name)
		}
		return OpenResult{}, fmt.Errorf("Excel sheet %q not found (sheets: %s)", sheet, strings.Join(names, ", "))
	}
	if active := ActiveSheet(sheets); strings.EqualFold(active, target.Name) {
		st, err := c.statusLocked()
		if err != nil {
			return OpenResult{}, err
		}
		return OpenResult{Status: st, Opened: target.Name}, nil
	}
	i := target.Index
	switch {
	case c.UIA.HasPattern(snap.Token, i, uia.PatternSelectionItem):
		err = c.UIA.Select(snap.Token, i)
	case c.UIA.HasPattern(snap.Token, i, uia.PatternInvoke):
		err = c.UIA.Invoke(snap.Token, i)
	default:
		err = fmt.Errorf("Excel sheet %q cannot be selected through UI Automation", target.Name)
	}
	if err != nil {
		return OpenResult{}, err
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st, err := c.statusLocked()
		if err != nil {
			return OpenResult{}, err
		}
		if strings.EqualFold(st.ActiveSheet, target.Name) {
			return OpenResult{Status: st, Opened: target.Name}, nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	st, err := c.statusLocked()
	if err != nil {
		return OpenResult{}, err
	}
	return OpenResult{}, fmt.Errorf("selected Excel sheet %q but the active sheet is still %q", target.Name, st.ActiveSheet)
}

// Read returns the cells of a sheet (optionally selecting it first), filtered
// to rangeExpr when it is not empty. A limit of 0 means 200; the hard cap is
// 5000.
func (c *Client) Read(sheet, rangeExpr string, limit int) (ReadResult, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	if sheet != "" {
		if _, err := c.openLocked(sheet); err != nil {
			return ReadResult{}, err
		}
	}
	snap, err := c.snapshot()
	if err != nil {
		return ReadResult{}, err
	}
	nodes := c.nodes(snap)
	cells := ExtractCells(nodes)
	if strings.TrimSpace(rangeExpr) != "" {
		r, err := ParseRange(rangeExpr)
		if err != nil {
			return ReadResult{}, err
		}
		cells = FilterCells(cells, r)
	}
	SortCells(cells)
	res := ReadResult{HWND: uint64(snap.HWND), Sheet: ActiveSheet(SheetsFrom(nodes))}
	if bounds, ok := CellBounds(cells); ok {
		res.Range = bounds.String()
		res.Rows = bounds.Row2 - bounds.Row1 + 1
		res.Cols = bounds.Col2 - bounds.Col1 + 1
	}
	if limit <= 0 {
		limit = 200
	}
	if limit > 5000 {
		limit = 5000
	}
	if len(cells) > limit {
		cells = cells[:limit]
		res.Truncated = true
	}
	if cells == nil {
		cells = []Cell{}
	}
	res.Cells = cells
	return res, nil
}

// Select moves the selection to a cell (A1 form) and waits until it is
// selected.
func (c *Client) Select(address string) (SelectResult, error) {
	col, row, ok := ParseAddress(address)
	if !ok {
		return SelectResult{}, fmt.Errorf("bad cell address %q: want A1", address)
	}
	address = Address(col, row)
	restore := c.keepMinimizedForAutomation()
	defer restore()
	snap, err := c.snapshot()
	if err != nil {
		return SelectResult{}, err
	}
	nodes := c.nodes(snap)
	cells := ExtractCells(nodes)
	var target *Cell
	for i := range cells {
		if strings.EqualFold(cells[i].Address, address) {
			target = &cells[i]
			break
		}
	}
	if target == nil {
		bounds, _ := CellBounds(cells)
		return SelectResult{}, fmt.Errorf("Excel cell %s is not in the visible grid (visible: %s); use the caller's window to scroll it into view", address, bounds.String())
	}
	i := target.Index
	if c.UIA.HasPattern(snap.Token, i, uia.PatternScrollItem) {
		_ = c.UIA.ScrollIntoView(snap.Token, i)
		time.Sleep(150 * time.Millisecond)
		snap, _ = c.snapshot()
	}
	switch {
	case c.UIA.HasPattern(snap.Token, i, uia.PatternSelectionItem):
		err = c.UIA.Select(snap.Token, i)
	case c.UIA.HasPattern(snap.Token, i, uia.PatternInvoke):
		err = c.UIA.Invoke(snap.Token, i)
	default:
		err = fmt.Errorf("Excel cell %s cannot be selected through UI Automation", address)
	}
	if err != nil {
		return SelectResult{}, err
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st, err := c.statusLocked()
		if err != nil {
			return SelectResult{}, err
		}
		if strings.EqualFold(st.Selection, address) {
			return SelectResult{Status: st, Selected: address}, nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	st, err := c.statusLocked()
	if err != nil {
		return SelectResult{}, err
	}
	return SelectResult{}, fmt.Errorf("selected %s but the reported selection is %q", address, st.Selection)
}

// Snapshot returns the plain UI Automation tree, for when a caller needs to
// see the raw structure (element type, name, automation id).
func (c *Client) Snapshot(max int) ([]Node, error) {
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
