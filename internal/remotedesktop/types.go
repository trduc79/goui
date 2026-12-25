// Package remotedesktop drives the classic Windows Remote Desktop Connection
// client (mstsc.exe) through Win32 and UI Automation.
//
// It is navigation-focused, like the windowsapp adapter: it reads the
// Computer box and the connection history, starts a connection to a computer
// name, and lists open sessions. It never types credentials and never answers
// certificate or sign-in dialogs: when one appears it is returned unanswered
// so the caller can ask the user.
package remotedesktop

// Session is one open remote session window opened by mstsc.exe.
type Session struct {
	HWND    uint64  `json:"hwnd"`
	Host    string  `json:"host"`
	Title   string  `json:"title"`
	Visible bool    `json:"visible"`
	State   string  `json:"state,omitempty"`
	Prompt  *Prompt `json:"prompt,omitempty"`
}

// Prompt is a credential, certificate or other dialog that needs the user's
// answer. Its text and buttons are read, never clicked.
type Prompt struct {
	HWND    uint64   `json:"hwnd,omitempty"`
	Title   string   `json:"title,omitempty"`
	Class   string   `json:"class,omitempty"`
	Process string   `json:"process,omitempty"`
	State   string   `json:"state,omitempty"`
	Text    string   `json:"text,omitempty"`
	Buttons []string `json:"buttons,omitempty"`
}

// Status describes the Remote Desktop Connection window: the computer in the
// Computer box, the connection history, open sessions and any prompt.
type Status struct {
	HWND            uint64    `json:"hwnd"`
	WindowTitle     string    `json:"window_title"`
	Computer        string    `json:"computer"`
	ConnectEnabled  bool      `json:"connect_enabled"`
	RecentComputers []string  `json:"recent_computers"`
	Sessions        []Session `json:"sessions"`
	Prompt          *Prompt   `json:"prompt,omitempty"`
}

// ConnectResult is returned after asking mstsc to connect to a computer.
type ConnectResult struct {
	Computer      string  `json:"computer"`
	State         string  `json:"state"` // session_open, needs_verification, connecting
	Prompt        *Prompt `json:"prompt,omitempty"`
	SessionWindow uint64  `json:"session_window,omitempty"`
	Message       string  `json:"message,omitempty"`
}

// RDPCheck is one checkbox on the confirmation shown after opening an RDP file.
type RDPCheck struct {
	Name    string `json:"name"`
	Checked bool   `json:"checked"`
}

// RDPFileResult reports an RDP file handoff and the confirmation that followed.
type RDPFileResult struct {
	Path                string         `json:"path"`
	Opened              bool           `json:"opened,omitempty"`
	Preview             bool           `json:"preview,omitempty"`
	Connected           bool           `json:"connected,omitempty"`
	WarningAcknowledged bool           `json:"warningAcknowledged,omitempty"`
	Expired             bool           `json:"expired,omitempty"`
	SessionWindow       uint64         `json:"sessionWindow,omitempty"`
	Checks              []RDPCheck     `json:"checks,omitempty"`
	Prompt              *Prompt        `json:"prompt,omitempty"`
	Result              *ConnectResult `json:"result,omitempty"`
	Message             string         `json:"message,omitempty"`
}

type CloseVMResult struct {
	VM        string    `json:"vm"`
	Preview   bool      `json:"preview,omitempty"`
	Closed    []Session `json:"closed,omitempty"`
	Matched   []Session `json:"matched,omitempty"`
	Remaining int       `json:"remaining,omitempty"`
	Message   string    `json:"message,omitempty"`
}
