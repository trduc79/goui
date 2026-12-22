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

// Status describes the Edge window.
type Status struct {
	HWND        uint64  `json:"hwnd"`
	WindowTitle string  `json:"window_title"`
	ActiveTab   string  `json:"active_tab,omitempty"`
	URL         string  `json:"url,omitempty"` // omnibox text
	PageTitle   string  `json:"page_title,omitempty"`
	Dialog      *Dialog `json:"dialog,omitempty"`
}
