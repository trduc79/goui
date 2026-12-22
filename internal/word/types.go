// Package word drives Microsoft Word through UI Automation.
//
// It is read-focused, like the Excel adapter: it finds the Word window, reports
// the open document with its word count, and reads the document text through
// the TextPattern Word exposes on its document element. It never types into or
// edits a document.
package word

// Status describes what Word is showing right now.
type Status struct {
	HWND        uint64 `json:"hwnd"`
	WindowTitle string `json:"window_title"`
	Document    string `json:"document,omitempty"`
	Words       int    `json:"words,omitempty"`
	ReadOnly    bool   `json:"read_only,omitempty"`
}

// ReadResult is the text of the open document. Words, Paragraphs and Chars
// describe the returned text, so they are lower bounds when Truncated is set.
type ReadResult struct {
	HWND       uint64   `json:"hwnd"`
	Document   string   `json:"document,omitempty"`
	Text       string   `json:"text"`
	Paragraphs []string `json:"paragraphs,omitempty"`
	Words      int      `json:"words"`
	Chars      int      `json:"chars"` // characters (runes), not bytes
	Truncated  bool     `json:"truncated,omitempty"`
}

// Node is the plain part of one UI Automation element, for the raw snapshot.
type Node struct {
	Index        int    `json:"index"`
	Type         string `json:"type"`
	Name         string `json:"name,omitempty"`
	ClassName    string `json:"class,omitempty"`
	AutomationID string `json:"automation_id,omitempty"`
	HelpText     string `json:"help_text,omitempty"`
	Offscreen    bool   `json:"offscreen,omitempty"`
}
