// Package onenote provides UI Automation access to the OneNote desktop app.
package onenote

type Tab struct {
	Name     string `json:"name"`
	Selected bool   `json:"selected,omitempty"`
	Index    int    `json:"index"`
}

type NavigationItem struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Index int    `json:"index"`
	ID    string `json:"id,omitempty"`
}

type Status struct {
	HWND        uint64           `json:"hwnd"`
	WindowTitle string           `json:"window_title,omitempty"`
	ActiveTab   string           `json:"active_tab,omitempty"`
	Writable    bool             `json:"writable"`
	Tabs        []Tab            `json:"tabs,omitempty"`
	Navigation  []NavigationItem `json:"navigation,omitempty"`
}

type Note struct {
	HWND      uint64 `json:"hwnd"`
	Title     string `json:"title,omitempty"`
	Tab       string `json:"tab,omitempty"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
}

type NavigationResult struct {
	Status     Status           `json:"status"`
	Opened     string           `json:"opened,omitempty"`
	Ambiguous  bool             `json:"ambiguous,omitempty"`
	Candidates []NavigationItem `json:"candidates,omitempty"`
}

type WriteResult struct {
	Status Status `json:"status"`
	Tab    string `json:"tab"`
	Text   string `json:"text"`
	Append bool   `json:"append"`
}
