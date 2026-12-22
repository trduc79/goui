// Package excel drives Microsoft Excel through UI Automation.
//
// It is read-focused, like the Storage Explorer adapter: it finds the Excel
// window, lists the workbook's sheets, reads the cells the accessibility tree
// exposes, and can select a sheet or a cell. It never edits a workbook.
//
// Excel's grid is a UI Automation data grid whose items carry their address
// (A1) in the name, the automation id or the help text, and their content in the
// name or the value pattern. parse.go turns those elements into cells, so the
// mapping is tested without a running Excel.
package excel

// Sheet is one worksheet tab of the workbook.
type Sheet struct {
	Name     string `json:"name"`
	Selected bool   `json:"selected,omitempty"`
	Index    int    `json:"index"` // position in the UI Automation snapshot
}

// Cell is one grid cell read from the accessibility tree.
type Cell struct {
	Address  string `json:"address"` // A1 form, uppercase
	Row      int    `json:"row"`     // 1-based
	Col      int    `json:"col"`     // 1-based
	Value    string `json:"value,omitempty"`
	Selected bool   `json:"selected,omitempty"`
	Index    int    `json:"index,omitempty"` // position in the snapshot
}

// Status describes what Excel is showing right now.
type Status struct {
	HWND        uint64  `json:"hwnd"`
	WindowTitle string  `json:"window_title"`
	Workbook    string  `json:"workbook,omitempty"`
	ActiveSheet string  `json:"active_sheet,omitempty"`
	Sheets      []Sheet `json:"sheets,omitempty"`
	Selection   string  `json:"selection,omitempty"`
	FormulaBar  string  `json:"formula_bar,omitempty"`
	Cells       int     `json:"cells,omitempty"` // cells exposed by the snapshot
}

// ReadResult is the cells read from a sheet, optionally restricted to a range.
type ReadResult struct {
	HWND      uint64 `json:"hwnd"`
	Sheet     string `json:"sheet,omitempty"`
	Range     string `json:"range,omitempty"` // the requested range, or the bounds read
	Rows      int    `json:"rows"`
	Cols      int    `json:"cols"`
	Cells     []Cell `json:"cells"`
	Truncated bool   `json:"truncated,omitempty"`
}

// OpenResult is returned after selecting a sheet.
type OpenResult struct {
	Status Status `json:"status"`
	Opened string `json:"opened"`
}

// SelectResult is returned after selecting a cell.
type SelectResult struct {
	Status   Status `json:"status"`
	Selected string `json:"selected"`
}

// Node is the plain part of one UI Automation element. The client fills it from
// uia.Element (and the value pattern where it can), and the parsing helpers work
// on nodes so they stay independent of Windows.
type Node struct {
	Index        int
	Type         string // lowercase control type, e.g. "dataitem"
	Name         string
	ClassName    string
	AutomationID string
	HelpText     string
	Value        string // ValuePattern value, when readable
	Selected     bool   // SelectionItem state, when readable
	Focused      bool   // HasKeyboardFocus, when readable
	Offscreen    bool
}
