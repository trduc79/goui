package excel

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// addressRE matches a cell address at the start of a string: optional $ signs,
// one to three letters, digits. A letter after the digits (AB12x) is not an
// address, so the match must end at a non-word character or the end.
var addressRE = regexp.MustCompile(`(?i)^\$?([A-Z]{1,3})\$?([0-9]{1,7})(?:[^A-Za-z0-9_]|$)`)

// ParseAddress parses an A1 address ("B7", "$B$7", "b7:") into 1-based column
// and row.
func ParseAddress(s string) (col, row int, ok bool) {
	s = strings.TrimSpace(s)
	m := addressRE.FindStringSubmatchIndex(s)
	if m == nil {
		return 0, 0, false
	}
	return columnNumber(strings.ToUpper(s[m[2]:m[3]])), atoi(s[m[4]:m[5]]), true
}

// Address renders a 1-based column and row as "A1".
func Address(col, row int) string {
	if col < 1 || row < 1 {
		return ""
	}
	return ColumnName(col) + strconv.Itoa(row)
}

// ColumnName renders a 1-based column number as letters ("A", "Z", "AA").
func ColumnName(col int) string {
	if col < 1 {
		return ""
	}
	var b []byte
	for col > 0 {
		col--
		b = append([]byte{byte('A' + col%26)}, b...)
		col /= 26
	}
	return string(b)
}

// columnNumber is the inverse of ColumnName.
func columnNumber(letters string) int {
	n := 0
	for _, r := range strings.ToUpper(letters) {
		n = n*26 + int(r-'A'+1)
	}
	return n
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// Range is a rectangular block of cells, inclusive.
type Range struct {
	Col1, Row1, Col2, Row2 int
}

// ParseRange accepts "A1", "A1:C10" or "b2:d4" (case-insensitive).
func ParseRange(s string) (Range, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Range{}, fmt.Errorf("empty range")
	}
	parts := strings.SplitN(s, ":", 2)
	c1, r1, ok := ParseAddress(parts[0])
	if !ok {
		return Range{}, fmt.Errorf("bad range %q: want A1 or A1:C10", s)
	}
	if len(parts) == 1 {
		return Range{Col1: c1, Row1: r1, Col2: c1, Row2: r1}, nil
	}
	c2, r2, ok := ParseAddress(parts[1])
	if !ok {
		return Range{}, fmt.Errorf("bad range %q: want A1 or A1:C10", s)
	}
	if c1 > c2 {
		c1, c2 = c2, c1
	}
	if r1 > r2 {
		r1, r2 = r2, r1
	}
	return Range{Col1: c1, Row1: r1, Col2: c2, Row2: r2}, nil
}

// Contains reports whether the cell is inside the range.
func (r Range) Contains(col, row int) bool {
	return col >= r.Col1 && col <= r.Col2 && row >= r.Row1 && row <= r.Row2
}

// String renders the range as "A1:C10" (or "A1" for one cell).
func (r Range) String() string {
	if r.Col1 == r.Col2 && r.Row1 == r.Row2 {
		return Address(r.Col1, r.Row1)
	}
	return Address(r.Col1, r.Row1) + ":" + Address(r.Col2, r.Row2)
}

// isCellType says whether a node can be a grid cell. Excel exposes the grid as
// custom controls (XLSpreadsheetCell) rather than standard data items; some
// builds use the "cell" or "dataitem" control type.
func isCellType(n Node) bool {
	if strings.Contains(strings.ToLower(n.ClassName), "spreadsheetcell") {
		return true
	}
	switch strings.ToLower(n.Type) {
	case "dataitem", "cell":
		return true
	}
	return false
}

// cellAddress finds a cell's address in the automation id, the help text or the
// start of the name, and returns the inline value left in the name.
func cellAddress(n Node) (addr, inline string, ok bool) {
	name := strings.TrimSpace(n.Name)
	// A name that is just an address ("A1") is not a value.
	nameIsAddress := false
	if _, _, ok := ParseAddress(name); ok {
		nameIsAddress = true
	}
	if _, _, ok := ParseAddress(n.AutomationID); ok {
		if !nameIsAddress {
			inline = name
		}
		return AddressFromPrefix(n.AutomationID), inline, true
	}
	if help := strings.TrimSpace(n.HelpText); help != "" {
		// Help text is prose ("Cell C3"), so drop a leading "cell".
		if len(help) > 4 && strings.EqualFold(help[:4], "cell") && (help[4] == ' ' || help[4] == ':') {
			help = strings.TrimSpace(help[5:])
		}
		if _, _, ok := ParseAddress(help); ok {
			if !nameIsAddress {
				inline = name
			}
			return AddressFromPrefix(help), inline, true
		}
	}
	if end := addressRE.FindStringIndex(name); end != nil {
		col, row, _ := ParseAddress(name[:end[1]])
		return Address(col, row), strings.TrimSpace(name[end[1]:]), true
	}
	return "", "", false
}

// AddressFromPrefix normalizes the address at the start of s.
func AddressFromPrefix(s string) string {
	col, row, ok := ParseAddress(s)
	if !ok {
		return ""
	}
	return Address(col, row)
}

// ExtractCells turns snapshot nodes into cells, one per grid item with an
// address. The value is the value pattern when the client read it, else the
// text after the address in the name. Empty cells are dropped unless they carry
// the selection, so a read returns content rather than the whole visible grid.
func ExtractCells(nodes []Node) []Cell {
	var out []Cell
	at := map[string]int{}
	for _, n := range nodes {
		if !isCellType(n) {
			continue
		}
		addr, inline, ok := cellAddress(n)
		if !ok || addr == "" {
			continue
		}
		col, row, _ := ParseAddress(addr)
		value := strings.TrimSpace(n.Value)
		if value == "" {
			value = inline
		}
		c := Cell{Address: Address(col, row), Row: row, Col: col, Value: value, Selected: n.Selected, Index: n.Index}
		if i, dup := at[c.Address]; dup {
			// Excel can expose one cell as several elements. Merge what each
			// carries instead of dropping one aspect.
			if out[i].Value == "" {
				out[i].Value = c.Value
			}
			out[i].Selected = out[i].Selected || c.Selected
			continue
		}
		at[c.Address] = len(out)
		out = append(out, c)
	}
	// Drop the empty cells so a read returns content rather than the whole
	// visible grid; the selection is reported separately (FocusedCell).
	kept := out[:0]
	for _, c := range out {
		if c.Value != "" {
			kept = append(kept, c)
		}
	}
	out = kept
	SortCells(out)
	return out
}

// SortCells orders cells by row, then column, then snapshot index.
func SortCells(cells []Cell) {
	sort.SliceStable(cells, func(i, j int) bool {
		if cells[i].Row != cells[j].Row {
			return cells[i].Row < cells[j].Row
		}
		if cells[i].Col != cells[j].Col {
			return cells[i].Col < cells[j].Col
		}
		return cells[i].Index < cells[j].Index
	})
}

// FilterCells keeps the cells inside r.
func FilterCells(cells []Cell, r Range) []Cell {
	out := make([]Cell, 0, len(cells))
	for _, c := range cells {
		if r.Contains(c.Col, c.Row) {
			out = append(out, c)
		}
	}
	return out
}

// CellBounds returns the range that covers the cells, and whether there is one.
func CellBounds(cells []Cell) (Range, bool) {
	if len(cells) == 0 {
		return Range{}, false
	}
	r := Range{Col1: cells[0].Col, Row1: cells[0].Row, Col2: cells[0].Col, Row2: cells[0].Row}
	for _, c := range cells[1:] {
		if c.Col < r.Col1 {
			r.Col1 = c.Col
		}
		if c.Col > r.Col2 {
			r.Col2 = c.Col
		}
		if c.Row < r.Row1 {
			r.Row1 = c.Row
		}
		if c.Row > r.Row2 {
			r.Row2 = c.Row
		}
	}
	return r, true
}

// SelectedCell returns the address of the first selected cell.
func SelectedCell(cells []Cell) string {
	for _, c := range cells {
		if c.Selected {
			return c.Address
		}
	}
	return ""
}

// FocusedCell returns the address of the grid cell that holds the keyboard
// focus, which is Excel's active cell. Excel's cell SelectionItem is unreliable,
// so this is the selection source.
func FocusedCell(nodes []Node) string {
	for _, n := range nodes {
		if !n.Focused || !isCellType(n) {
			continue
		}
		if addr, _, ok := cellAddress(n); ok {
			return addr
		}
	}
	return ""
}

// markSelected flags the cell at the selection. The Name Box may hold a range
// ("B2:D5"); the first address is the active cell.
func markSelected(cells []Cell, selection string) {
	addr := AddressFromPrefix(selection)
	if addr == "" {
		return
	}
	for i := range cells {
		if strings.EqualFold(cells[i].Address, addr) {
			cells[i].Selected = true
			return
		}
	}
}

// SheetsFrom returns the worksheet tabs of a snapshot as sheets. Ribbon tabs
// ("Home", "Insert", ...) are tab items too, so they are skipped: Excel marks
// them with the NetUIRibbonTab class and Tab*/HelpTab automation ids, while
// worksheet tabs carry the SheetTab id.
func SheetsFrom(nodes []Node) []Sheet {
	var out []Sheet
	for _, n := range nodes {
		if !strings.EqualFold(n.Type, "tabitem") {
			continue
		}
		name := strings.TrimSpace(n.Name)
		if name == "" || isRibbonTab(n) {
			continue
		}
		out = append(out, Sheet{Name: name, Selected: n.Selected, Index: n.Index})
	}
	return out
}

func isRibbonTab(n Node) bool {
	if strings.Contains(strings.ToLower(n.ClassName), "ribbon") {
		return true
	}
	id := strings.ToLower(n.AutomationID)
	return strings.HasPrefix(id, "tab") || strings.HasPrefix(id, "help")
}

// ActiveSheet returns the name of the selected sheet ("" if none).
func ActiveSheet(sheets []Sheet) string {
	for _, s := range sheets {
		if s.Selected {
			return s.Name
		}
	}
	return ""
}

// FindSheet picks a sheet tab by exact name first, then by substring. It
// returns the sheet and whether the match was exact.
func FindSheet(sheets []Sheet, name string) (Sheet, bool, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Sheet{}, false, false
	}
	for _, s := range sheets {
		if strings.EqualFold(s.Name, name) {
			return s, true, true
		}
	}
	for _, s := range sheets {
		if strings.Contains(strings.ToLower(s.Name), strings.ToLower(name)) {
			return s, true, false
		}
	}
	return Sheet{}, false, false
}

// WorkbookName strips Excel's window suffix from a title ("Book1 - Excel" ->
// "Book1").
func WorkbookName(title string) string {
	t := strings.TrimSpace(title)
	for _, suffix := range []string{" - Excel", " - Microsoft Excel"} {
		if strings.HasSuffix(strings.ToLower(t), strings.ToLower(suffix)) {
			return strings.TrimSpace(t[:len(t)-len(suffix)])
		}
	}
	return t
}

// FindNamedEdit returns the index of the first edit node whose name or
// automation id contains one of the words (case-insensitive), or -1.
func FindNamedEdit(nodes []Node, words ...string) int {
	for _, n := range nodes {
		if strings.ToLower(n.Type) != "edit" {
			continue
		}
		hay := strings.ToLower(n.Name + " " + n.AutomationID + " " + n.HelpText)
		for _, w := range words {
			if w != "" && strings.Contains(hay, strings.ToLower(w)) {
				return n.Index
			}
		}
	}
	return -1
}
