//go:build windows

package edge

// Tab is one browser tab from the tab strip.
type Tab struct {
	Name     string `json:"name"`
	Position int    `json:"position"` // 1-based position in the tab strip
	Selected bool   `json:"selected,omitempty"`

	index int // snapshot index for UIA actions
}

// Field is one editable field of a dialog. Values are never read or returned:
// they can hold credentials.
type Field struct {
	Name string `json:"name"`
	Type string `json:"type"` // edit, combobox, checkbox

	index int
}

// Dialog is a modal prompt in the Edge window (HTTP auth, JS prompt,
// certificate warning, permission prompt, ...).
type Dialog struct {
	Title     string   `json:"title,omitempty"`
	Text      string   `json:"text,omitempty"`
	Fields    []Field  `json:"fields,omitempty"`
	Buttons   []string `json:"buttons,omitempty"`
	Security  bool     `json:"security"` // credential/certificate prompt: never answer it
	buttonIdx []int
}

// Download is one item shown in Edge's Downloads flyout.
type Download struct {
	Name    string   `json:"name"`
	Status  string   `json:"status,omitempty"`
	Warning bool     `json:"warning,omitempty"`
	Actions []string `json:"actions,omitempty"`
	Saved   bool     `json:"saved,omitempty"`

	keepIdx int
}

// DownloadMatch narrows which blocked download an approval may affect. The
// optional extension and regex lists are allowlists; supplied fields are
// combined with AND, while entries within each list are OR.
type DownloadMatch struct {
	File       string   `json:"file,omitempty"`
	Extensions []string `json:"extensions,omitempty"`
	Patterns   []string `json:"patterns,omitempty"`
}

// DownloadsStatus describes the native Downloads flyout.
type DownloadsStatus struct {
	HWND  uint64     `json:"hwnd"`
	Open  bool       `json:"open"`
	Items []Download `json:"items,omitempty"`
}

// Status describes the Edge window.
type Status struct {
	HWND        uint64  `json:"hwnd"`
	WindowTitle string  `json:"window_title"`
	ActiveTab   string  `json:"active_tab,omitempty"`
	URL         string  `json:"url,omitempty"` // omnibox text
	PageTitle   string  `json:"page_title,omitempty"`
	Dialog      *Dialog `json:"dialog,omitempty"`
}
