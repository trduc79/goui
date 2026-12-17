// Package windowsapp drives the Microsoft Windows App (Windows 365 / Azure
// Virtual Desktop / remote desktop client) through UI Automation.
//
// It is navigation-focused: it opens the app, lists devices, and starts a
// connection by invoking the device card's Connect action. It never answers
// credential or certificate prompts: when the app asks for verification, the
// prompt is returned so the caller can ask the user.
package windowsapp

// Device is one connectable resource card (AVD, Cloud PC, remote desktop).
type Device struct {
	ID          string `json:"id,omitempty"` // UIA automation id of the card
	Name        string `json:"name"`
	Workspace   string `json:"workspace,omitempty"`
	Kind        string `json:"kind,omitempty"` // avd, cpc, pc, ...
	Favorite    bool   `json:"favorite,omitempty"`
	Connectable bool   `json:"connectable"`
	Offscreen   bool   `json:"offscreen,omitempty"`

	connectIndex int
	cardIndex    int
}

// Prompt is a verification/credential dialog that needs the user's answer.
type Prompt struct {
	HWND    uint64   `json:"hwnd,omitempty"`
	Title   string   `json:"title,omitempty"`
	Class   string   `json:"class,omitempty"`
	Process string   `json:"process,omitempty"`
	Text    string   `json:"text,omitempty"`
	Buttons []string `json:"buttons,omitempty"`
}

// Status describes the Windows App window and what it is showing.
type Status struct {
	HWND        uint64   `json:"hwnd"`
	WindowTitle string   `json:"window_title"`
	View        string   `json:"view"` // devices, favorites, settings, ...
	Devices     []Device `json:"devices"`
	Prompt      *Prompt  `json:"prompt,omitempty"`
}

// ConnectResult is returned after asking the app to connect to a device.
type ConnectResult struct {
	Device        Device  `json:"device"`
	State         string  `json:"state"` // session_open, needs_verification, connecting
	Prompt        *Prompt `json:"prompt,omitempty"`
	SessionWindow uint64  `json:"session_window,omitempty"`
	Message       string  `json:"message,omitempty"`
}
