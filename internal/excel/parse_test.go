package excel

import (
	"strings"
	"testing"
)

func TestParseAddress(t *testing.T) {
	cases := []struct {
		in   string
		col  int
		row  int
		want bool
	}{
		{"A1", 1, 1, true},
		{"B7", 2, 7, true},
		{"$B$7", 2, 7, true},
		{"b7: extra", 2, 7, true},
		{" B7", 2, 7, true},
		{"  $aa$10  ", 27, 10, true},
		{"AA10", 27, 10, true},
		{"XFD1048576", 16384, 1048576, true},
		{"7B", 0, 0, false},
		{"AB12x", 0, 0, false},
		{"", 0, 0, false},
		{"hello", 0, 0, false},
	}
	for _, c := range cases {
		col, row, ok := ParseAddress(c.in)
		if ok != c.want || (ok && (col != c.col || row != c.row)) {
			t.Errorf("ParseAddress(%q) = %d, %d, %v; want %d, %d, %v", c.in, col, row, ok, c.col, c.row, c.want)
		}
	}
}

func TestColumnNames(t *testing.T) {
	for col, want := range map[int]string{1: "A", 26: "Z", 27: "AA", 52: "AZ", 53: "BA", 702: "ZZ", 703: "AAA", 16384: "XFD"} {
		if got := ColumnName(col); got != want {
			t.Errorf("ColumnName(%d) = %q, want %q", col, got, want)
		}
		if got := columnNumber(want); got != col {
			t.Errorf("columnNumber(%q) = %d, want %d", want, got, col)
		}
	}
	if Address(2, 7) != "B7" || Address(0, 1) != "" || Address(1, 0) != "" {
		t.Errorf("Address = %q / %q / %q", Address(2, 7), Address(0, 1), Address(1, 0))
	}
}

func TestParseRange(t *testing.T) {
	r, err := ParseRange("b2:d4")
	if err != nil {
		t.Fatal(err)
	}
	if r.Col1 != 2 || r.Row1 != 2 || r.Col2 != 4 || r.Row2 != 4 {
		t.Errorf("range = %+v", r)
	}
	if r.String() != "B2:D4" {
		t.Errorf("String = %q", r.String())
	}
	if !r.Contains(3, 3) || r.Contains(1, 3) || r.Contains(5, 3) {
		t.Error("Contains is wrong")
	}
	rev, err := ParseRange("D4:B2")
	if err != nil || rev != r {
		t.Errorf("reversed range = %+v, %v; want %+v", rev, err, r)
	}
	spaced, err := ParseRange(" b2 : d4 ")
	if err != nil || spaced != r {
		t.Errorf("spaced range = %+v, %v; want %+v", spaced, err, r)
	}
	single, err := ParseRange("C3")
	if err != nil || single.String() != "C3" {
		t.Errorf("single = %+v, %v", single, err)
	}
	for _, bad := range []string{"", "3C", "A1:", "A1:zz"} {
		if _, err := ParseRange(bad); err == nil {
			t.Errorf("ParseRange(%q) succeeded", bad)
		}
	}
}

func TestExtractCells(t *testing.T) {
	nodes := []Node{
		{Index: 0, Type: "dataitem", Name: "A1 10"},
		{Index: 1, Type: "dataitem", AutomationID: "B2"},
		{Index: 2, Type: "dataitem", Name: "C3", HelpText: "Cell C3", Value: "hello"},
		{Index: 3, Type: "dataitem", Name: "A"},                                                                            // column header
		{Index: 4, Type: "dataitem", Name: "12"},                                                                           // row header
		{Index: 5, Type: "header", Name: "A1 header"},                                                                      // not a cell type
		{Index: 6, Type: "cell", Name: "b2", Value: "x"},                                                                   // duplicate of B2 with content
		{Index: 7, Type: "dataitem", Name: "AB12x"},                                                                        // not an address
		{Index: 8, Type: "control(50029)", ClassName: "XLSpreadsheetCell", Name: "D4", AutomationID: "D4"},                 // empty: dropped
		{Index: 9, Type: "control(50029)", ClassName: "XLSpreadsheetCell", Name: "E5", AutomationID: "E5", Selected: true}, // empty: dropped
		{Index: 10, Type: "dataitem", Name: " B7 hello"},                                                                   // leading space
		{Index: 11, Type: "dataitem", AutomationID: "F6", Value: "v"},                                                      // split across two elements
		{Index: 12, Type: "dataitem", AutomationID: "F6", Selected: true},
	}
	cells := ExtractCells(nodes)
	if len(cells) != 5 {
		t.Fatalf("cells = %+v, want 5", cells)
	}
	if cells[0].Address != "A1" || cells[0].Value != "10" {
		t.Errorf("A1 = %+v", cells[0])
	}
	if cells[1].Address != "B2" || cells[1].Value != "x" {
		t.Errorf("B2 = %+v (duplicate should keep the entry with content)", cells[1])
	}
	if cells[2].Address != "C3" || cells[2].Value != "hello" {
		t.Errorf("C3 = %+v", cells[2])
	}
	if cells[3].Address != "F6" || cells[3].Value != "v" || !cells[3].Selected {
		t.Errorf("F6 = %+v (duplicate should merge value and selection)", cells[3])
	}
	if cells[4].Address != "B7" || cells[4].Value != "hello" {
		t.Errorf("B7 = %+v", cells[4])
	}
}

func TestFocusedCell(t *testing.T) {
	nodes := []Node{
		{Index: 0, Type: "control(50029)", ClassName: "XLSpreadsheetCell", Name: "B2", AutomationID: "B2"},
		{Index: 1, Type: "control(50029)", ClassName: "XLSpreadsheetCell", Name: "D4", AutomationID: "D4", Focused: true},
		{Index: 2, Type: "edit", Name: "Name Box", Focused: true},
	}
	if got := FocusedCell(nodes); got != "D4" {
		t.Errorf("FocusedCell = %q, want D4", got)
	}
	if got := FocusedCell(nil); got != "" {
		t.Errorf("FocusedCell(nil) = %q", got)
	}
}

func TestMarkSelected(t *testing.T) {
	cells := []Cell{{Address: "B2", Row: 2, Col: 2}, {Address: "D5", Row: 5, Col: 4}}
	markSelected(cells, "B2:D5")
	if !cells[0].Selected || cells[1].Selected {
		t.Errorf("markSelected(range) = %+v", cells)
	}
	markSelected(cells, "")
	markSelected(cells, "nonsense")
	if got := SelectedCell(cells); got != "B2" {
		t.Errorf("SelectedCell = %q", got)
	}
}

func TestSelectedAndBounds(t *testing.T) {
	cells := []Cell{
		{Address: "B2", Row: 2, Col: 2},
		{Address: "D5", Row: 5, Col: 4, Selected: true},
	}
	if got := SelectedCell(cells); got != "D5" {
		t.Errorf("SelectedCell = %q", got)
	}
	r, ok := CellBounds(cells)
	if !ok || r.String() != "B2:D5" {
		t.Errorf("bounds = %+v, %v", r, ok)
	}
	if _, ok := CellBounds(nil); ok {
		t.Error("empty bounds reported ok")
	}
	if got := FilterCells(cells, Range{Col1: 3, Row1: 1, Col2: 4, Row2: 9}); len(got) != 1 || got[0].Address != "D5" {
		t.Errorf("filtered = %+v", got)
	}
}

func TestSheets(t *testing.T) {
	nodes := []Node{
		{Index: 0, Type: "tabitem", Name: "Home", ClassName: "NetUIRibbonTab", AutomationID: "TabHome"},
		{Index: 1, Type: "tabitem", Name: "Sheet1", Selected: true, AutomationID: "SheetTab"},
		{Index: 2, Type: "tabitem", Name: "Invoices Q4", AutomationID: "SheetTab"},
		{Index: 3, Type: "tabitem", Name: ""},
		{Index: 4, Type: "dataitem", Name: "Sheet9"},
	}
	sheets := SheetsFrom(nodes)
	if len(sheets) != 2 {
		t.Fatalf("sheets = %+v", sheets)
	}
	if got := ActiveSheet(sheets); got != "Sheet1" {
		t.Errorf("active = %q", got)
	}
	if s, found, exact := FindSheet(sheets, "invoices"); !found || exact || s.Name != "Invoices Q4" {
		t.Errorf("partial = %+v %v %v", s, found, exact)
	}
	if s, found, exact := FindSheet(sheets, "sheet1"); !found || !exact || s.Name != "Sheet1" {
		t.Errorf("exact = %+v %v %v", s, found, exact)
	}
	if _, found, _ := FindSheet(sheets, "nope"); found {
		t.Error("found a missing sheet")
	}
}

func TestWorkbookName(t *testing.T) {
	for in, want := range map[string]string{
		"Book1 - Excel":                 "Book1",
		"budget.xlsx - Microsoft Excel": "budget.xlsx",
		"Invoices - Excel":              "Invoices",
		"Nothing":                       "Nothing",
	} {
		if got := WorkbookName(in); got != want {
			t.Errorf("WorkbookName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFindNamedEdit(t *testing.T) {
	nodes := []Node{
		{Index: 0, Type: "edit", Name: "Name Box"},
		{Index: 1, Type: "edit", Name: "Formula Bar", AutomationID: "FormulaBar"},
		{Index: 2, Type: "text", Name: "Formula Bar label"},
	}
	if got := FindNamedEdit(nodes, "formula"); got != 1 {
		t.Errorf("formula edit = %d, want 1", got)
	}
	if got := FindNamedEdit(nodes, "missing"); got != -1 {
		t.Errorf("missing edit = %d, want -1", got)
	}
}

func TestAddressRegexDoesNotMatchInsideWord(t *testing.T) {
	if _, _, ok := ParseAddress("SUM(A1)"); ok {
		t.Error("SUM(A1) should not parse as a cell address")
	}
	if _, _, ok := ParseAddress(strings.Repeat("A", 4) + "1"); ok {
		t.Error("AAAA1 should not parse (at most 3 letters)")
	}
}
