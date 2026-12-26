//go:build windows

package remotedesktop

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"goui/internal/appwin"
	"goui/internal/uia"
	"goui/internal/w32"
)

// Control IDs and classes inside the Remote Desktop Connection dialog
// (mstsc.exe, class "#32770"). They are stable across Windows releases and
// are read even while the General tab is hidden.
const (
	idComputerBox = 5012 // ComboBoxEx32 -> ComboBox -> Edit
	idConnect     = 1    // "Connect" button (IDOK)

	classDialog  = "#32770"
	classSession = "TscShellContainerClass"
	procName     = "mstsc.exe"

	cbGetCount     = 0x0146
	cbGetLBText    = 0x0148
	cbGetLBTextLen = 0x0149
	cbErr          = ^uintptr(0)

	msgTimeoutMS = 2000
	maxRecent    = 50
	smtoFlags    = w32.SMTO_ABORTIFHUNG | w32.SMTO_BLOCK
)

// Client provides access to one Remote Desktop Connection dialog.
type Client struct {
	HWND uintptr
	UIA  *uia.Client
}

func isMSTSC(h uintptr) bool {
	return strings.EqualFold(w32.ProcessName(w32.WindowPID(h)), procName)
}

// findChild returns the first descendant of parent with the given control ID
// and class, or 0.
func findChild(parent uintptr, id int32, class string) uintptr {
	var found uintptr
	w32.EnumChildren(parent, func(ch uintptr) bool {
		if w32.ControlID(ch) == id && strings.EqualFold(w32.ClassName(ch), class) {
			found = ch
			return false
		}
		return true
	})
	return found
}

// isMainDialog reports whether h is the main Remote Desktop Connection dialog.
// The certificate warning uses the same class and caption, so the Computer
// box is what identifies the main one.
func isMainDialog(h uintptr) bool {
	return w32.ClassName(h) == classDialog &&
		w32.WindowCaption(h) == mainTitle &&
		findChild(h, idComputerBox, "Edit") != 0
}

// findMainWindow returns the main dialog, preferring a visible one. A hidden
// one is restored without activation, as the Windows App adapter does.
func findMainWindow() (uintptr, error) {
	var best uintptr
	bestVisible := false
	w32.EnumTopLevel(func(h uintptr) bool {
		if !isMSTSC(h) || !isMainDialog(h) {
			return true
		}
		vis := w32.IsWindowVisible(h)
		if best == 0 || (vis && !bestVisible) {
			best, bestVisible = h, vis
		}
		return true
	})
	if best == 0 {
		return 0, errors.New("Remote Desktop Connection window not found")
	}
	if !bestVisible {
		appwin.RestoreIfHidden(best)
	}
	return w32.RootWindow(best), nil
}

// FindWindow locates the main dialog, or validates hwnd when it is non-zero.
func FindWindow(hwnd uintptr) (uintptr, error) {
	if hwnd == 0 {
		return findMainWindow()
	}
	if !w32.IsWindow(hwnd) {
		return 0, fmt.Errorf("Remote Desktop Connection window %#x does not exist", hwnd)
	}
	h := w32.RootWindow(hwnd)
	if !isMSTSC(h) || !isMainDialog(h) {
		return 0, fmt.Errorf("window %#x is not the Remote Desktop Connection dialog", hwnd)
	}
	appwin.RestoreIfHidden(h)
	return h, nil
}

// New attaches to an already running Remote Desktop Connection dialog.
func New(hwnd uintptr) (*Client, error) {
	h, err := FindWindow(hwnd)
	if err != nil {
		return nil, err
	}
	return &Client{HWND: h, UIA: uia.NewClient()}, nil
}

// Open attaches to the Remote Desktop Connection dialog, starting mstsc.exe
// when it is not running.
func Open(hwnd uintptr) (*Client, error) {
	if hwnd != 0 {
		return New(hwnd)
	}
	if h, err := findMainWindow(); err == nil {
		return &Client{HWND: h, UIA: uia.NewClient()}, nil
	}
	if err := w32.OpenURL(procName); err != nil {
		return nil, fmt.Errorf("open Remote Desktop Connection: %w", err)
	}
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		if h, err := findMainWindow(); err == nil {
			return &Client{HWND: h, UIA: uia.NewClient()}, nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return nil, errors.New("Remote Desktop Connection did not start")
}

// Close releases the UI Automation client.
func (c *Client) Close() {
	if c != nil && c.UIA != nil {
		c.UIA.Close()
	}
}

func (c *Client) check() error {
	if c == nil || c.HWND == 0 || !w32.IsWindow(c.HWND) {
		return errors.New("Remote Desktop Connection window is no longer available")
	}
	return nil
}

// Status describes the Computer box, the connection history, the open
// sessions and any prompt that needs the user.
func (c *Client) Status() (Status, error) {
	if err := c.check(); err != nil {
		return Status{}, err
	}
	st := Status{
		HWND:            uint64(c.HWND),
		WindowTitle:     w32.WindowCaption(c.HWND),
		RecentComputers: recentComputers(c.HWND),
		Sessions:        []Session{},
	}
	if box := findChild(c.HWND, idComputerBox, "Edit"); box != 0 {
		st.Computer = w32.TextMessage(box, msgTimeoutMS)
	}
	if btn := findChild(c.HWND, idConnect, "Button"); btn != 0 {
		st.ConnectEnabled = w32.IsWindowEnabled(btn)
	}
	for _, s := range sessionWindows() {
		if s.Host != "" {
			st.Sessions = append(st.Sessions, describeSession(s.Session))
		}
	}
	st.Prompt = c.activePrompt()
	return st, nil
}

// ReadStatus describes mstsc without requiring the connection dialog to be
// open. An ended or blocked session commonly leaves only its session window and
// an owned dialog; callers must still be able to read that state before trying
// the optical link.
func ReadStatus(hwnd uintptr) (Status, error) {
	if hwnd == 0 {
		if h, err := findMainWindow(); err == nil {
			hwnd = h
		}
	} else {
		hwnd = w32.RootWindow(hwnd)
	}
	if hwnd != 0 && isMainDialog(hwnd) {
		c := &Client{HWND: hwnd, UIA: uia.NewClient()}
		defer c.Close()
		return c.Status()
	}
	st := Status{Sessions: []Session{}}
	for _, entry := range sessionWindows() {
		if entry.Host == "" {
			continue
		}
		session := describeSession(entry.Session)
		if hwnd == 0 || uintptr(session.HWND) == hwnd {
			st.Sessions = append(st.Sessions, session)
		}
	}
	st.Prompt = activeRemotePrompt(hwnd)
	if st.Prompt != nil {
		st.HWND = st.Prompt.HWND
		st.WindowTitle = st.Prompt.Title
	}
	if len(st.Sessions) == 0 && st.Prompt == nil {
		return Status{}, errors.New("Remote Desktop Connection window or session not found")
	}
	return st, nil
}

// RecentComputers lists the computers in the Computer box history.
func (c *Client) RecentComputers() ([]string, error) {
	if err := c.check(); err != nil {
		return nil, err
	}
	return recentComputers(c.HWND), nil
}

// recentComputers reads the dropdown history of the Computer box. The inner
// ComboBox answers the CB_* messages even while the General tab is hidden.
func recentComputers(dlg uintptr) []string {
	out := []string{}
	combo := findChild(dlg, idComputerBox, "ComboBox")
	if combo == 0 {
		return out
	}
	n, ok := w32.SendMessageTimeout(combo, cbGetCount, 0, 0, smtoFlags, msgTimeoutMS)
	if !ok || n == cbErr {
		return out
	}
	for i := 0; i < int(n) && len(out) < maxRecent; i++ {
		l, ok := w32.SendMessageTimeout(combo, cbGetLBTextLen, uintptr(i), 0, smtoFlags, msgTimeoutMS)
		if !ok || l == cbErr || l == 0 {
			continue
		}
		buf := make([]uint16, l+1)
		if _, ok := w32.SendMessageTimeout(combo, cbGetLBText, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), smtoFlags, msgTimeoutMS); !ok {
			continue
		}
		out = addUnique(out, strings.TrimSpace(syscall.UTF16ToString(buf)))
	}
	return out
}

// sessionEntry is a session window with the state needed to detect a new one.
type sessionEntry struct {
	Session
	hasHost bool
}

// sessionWindows lists every mstsc.exe session window, including the hidden
// placeholder that exists before a connection (its title has no host yet).
func sessionWindows() []sessionEntry {
	out := []sessionEntry{}
	w32.EnumTopLevel(func(h uintptr) bool {
		if !isMSTSC(h) || w32.ClassName(h) != classSession {
			return true
		}
		title := w32.WindowCaption(h)
		host, ok := sessionHost(title)
		out = append(out, sessionEntry{
			Session: Session{HWND: uint64(h), Host: host, Title: title, Visible: w32.IsWindowVisible(h)},
			hasHost: ok,
		})
		return true
	})
	return out
}

// VisibleSessions lists the connected, visible mstsc session windows. Unlike
// Status it does not need the Remote Desktop Connection dialog to be open.
func VisibleSessions() []Session {
	out := []Session{}
	for _, s := range sessionWindows() {
		if s.Host != "" && s.Visible {
			out = append(out, describeSession(s.Session))
		}
	}
	return out
}

// SessionBlocker returns the visible mstsc dialog that prevents a session from
// accepting input. Reading its standard controls is enough; the remote pixels
// are never captured.
func SessionBlocker(session uintptr) *Prompt {
	return activeRemotePrompt(session)
}

func describeSession(s Session) Session {
	if s.Prompt = activeRemotePrompt(uintptr(s.HWND)); s.Prompt != nil {
		s.State = s.Prompt.State
	}
	return s
}

// CloseVM closes existing mstsc session windows whose title starts with vm.
// With confirm false it reports the exact matches and changes nothing.
func CloseVM(vm string, confirm bool) (CloseVMResult, error) {
	vm = strings.TrimSpace(vm)
	if vm == "" {
		return CloseVMResult{}, errors.New("VM name is required")
	}
	result := CloseVMResult{VM: vm, Preview: !confirm}
	for _, entry := range sessionWindows() {
		if entry.hasHost && sessionMatchesVM(entry.Title, vm) {
			result.Matched = append(result.Matched, entry.Session)
		}
	}
	if len(result.Matched) == 0 {
		result.Message = "no existing Remote Desktop session matches the VM"
		return result, nil
	}
	if !confirm {
		result.Message = "matching sessions found; call again with confirm=true before downloading a replacement RDP"
		return result, nil
	}
	for _, session := range result.Matched {
		if !w32.PostMessage(uintptr(session.HWND), w32.WM_CLOSE, 0, 0) {
			return result, fmt.Errorf("close Remote Desktop session %#x", session.HWND)
		}
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		confirmCloseOwnedDialogs(result.Matched)
		result.Remaining = 0
		for _, entry := range sessionWindows() {
			if entry.hasHost && sessionMatchesVM(entry.Title, vm) {
				result.Remaining++
			}
		}
		if result.Remaining == 0 {
			result.Closed = result.Matched
			result.Message = "matching Remote Desktop sessions closed; it is safe to download a fresh RDP"
			return result, nil
		}
		if time.Now().After(deadline) {
			return result, fmt.Errorf("%d matching Remote Desktop session(s) did not close", result.Remaining)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func confirmCloseOwnedDialogs(sessions []Session) {
	owners := make(map[uintptr]bool, len(sessions))
	for _, session := range sessions {
		owners[uintptr(session.HWND)] = true
	}
	w32.EnumTopLevel(func(h uintptr) bool {
		if !isMSTSC(h) || w32.ClassName(h) != classDialog ||
			!w32.IsWindowVisible(h) || !owners[w32.OwnerWindow(h)] {
			return true
		}
		var ok uintptr
		w32.EnumChildren(h, func(ch uintptr) bool {
			if w32.ClassName(ch) != "Button" {
				return true
			}
			label := cleanText(w32.TextMessage(ch, msgTimeoutMS))
			if strings.EqualFold(label, "OK") || strings.EqualFold(label, "Yes") {
				ok = ch
				return false
			}
			return true
		})
		if ok != 0 && w32.IsWindowEnabled(ok) {
			_ = w32.PostMessage(ok, w32.BM_CLICK, 0, 0)
		}
		return true
	})
}

// tabPageCaptions returns the labels of the Settings tab items. Each tab page
// is a child #32770 dialog captioned with its label, so a visible page would
// otherwise look like a prompt. It returns an empty set when UI Automation is
// unavailable, which only means child dialogs are not filtered.
func (c *Client) tabPageCaptions() map[string]bool {
	out := map[string]bool{}
	if c.UIA == nil {
		return out
	}
	snap, err := c.UIA.Snapshot(c.HWND)
	if err != nil {
		return out
	}
	for _, e := range snap.Elements {
		if e.Type == "tabitem" {
			out[cleanText(e.Name)] = true
		}
	}
	return out
}

// activePrompt returns a visible dialog that needs the user's answer: a child
// dialog of the main window (such as "Credentials") or another visible mstsc
// dialog (such as the certificate warning). Settings tab pages are skipped.
// It never answers a dialog.
func (c *Client) activePrompt() *Prompt {
	return c.activePromptExcept(nil)
}

func (c *Client) activePromptExcept(excluded map[uint64]bool) *Prompt {
	tabs := c.tabPageCaptions()
	var child uintptr
	w32.EnumChildren(c.HWND, func(ch uintptr) bool {
		if w32.ClassName(ch) == classDialog && w32.IsWindowVisible(ch) &&
			!tabs[cleanText(w32.WindowCaption(ch))] && !excluded[uint64(ch)] {
			child = ch
			return false
		}
		return true
	})
	if child != 0 {
		return promptFromWindow(child)
	}
	var other uintptr
	w32.EnumTopLevel(func(h uintptr) bool {
		if h != c.HWND && isMSTSC(h) && w32.ClassName(h) == classDialog &&
			w32.IsWindowVisible(h) && !isMainDialog(h) && !excluded[uint64(h)] {
			other = h
			return false
		}
		return true
	})
	if other != 0 {
		return promptFromWindow(other)
	}
	return nil
}

// activeRemotePrompt finds a visible mstsc dialog. session restricts the result
// to a dialog owned by that session; zero accepts any non-main prompt.
func activeRemotePrompt(session uintptr) *Prompt {
	var found uintptr
	w32.EnumTopLevel(func(h uintptr) bool {
		if !isMSTSC(h) || w32.ClassName(h) != classDialog ||
			!w32.IsWindowVisible(h) || isMainDialog(h) {
			return true
		}
		owner := w32.RootWindow(w32.OwnerWindow(h))
		if session != 0 && owner != 0 && owner != session {
			return true
		}
		found = h
		return false
	})
	if found == 0 {
		return nil
	}
	return promptFromWindow(found)
}

// promptFromWindow reads the static text and buttons of a dialog so the
// caller can show them to the user. It never clicks a button.
func promptFromWindow(h uintptr) *Prompt {
	p := &Prompt{
		HWND:    uint64(h),
		Title:   cleanText(w32.WindowCaption(h)),
		Class:   w32.ClassName(h),
		Process: w32.ProcessName(w32.WindowPID(h)),
	}
	var statics []string
	w32.EnumChildren(h, func(ch uintptr) bool {
		switch w32.ClassName(ch) {
		case "Static":
			if t := w32.TextMessage(ch, msgTimeoutMS); t != "" {
				statics = append(statics, t)
			}
		case "Button":
			if b := cleanText(w32.TextMessage(ch, msgTimeoutMS)); b != "" && len(b) <= 40 {
				p.Buttons = addUnique(p.Buttons, b)
			}
		}
		return true
	})
	client := uia.NewClient()
	if snap, err := client.Snapshot(h); err == nil {
		for _, e := range snap.Elements {
			switch e.Type {
			case "text", "document":
				if e.Name != "" {
					statics = append(statics, e.Name)
				}
			case "button":
				if e.Name != "" && len(e.Name) <= 40 {
					p.Buttons = addUnique(p.Buttons, cleanText(e.Name))
				}
			}
		}
	}
	client.Close()
	p.Text = promptText(statics, 8)
	p.State = promptState(p.Title, p.Text)
	return p
}

// sessionSnapshot records which session windows already exist before a
// connection, and whether each already showed a host.
func sessionSnapshot() map[uint64]bool {
	set := map[uint64]bool{}
	for _, s := range sessionWindows() {
		set[s.HWND] = s.hasHost
	}
	return set
}

// newSession reports a visible session window that did not show a host
// before the connection started.
func newSession(before map[uint64]bool) (Session, bool) {
	for _, s := range sessionWindows() {
		if !s.hasHost || !s.Visible {
			continue
		}
		if hadHost, seen := before[s.HWND]; !seen || !hadHost {
			return s.Session, true
		}
	}
	return Session{}, false
}

// waitConnection waits briefly for a session window or a verification dialog.
func (c *Client) waitConnection(name string, before map[uint64]bool) ConnectResult {
	res := ConnectResult{Computer: name, State: "connecting"}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(300 * time.Millisecond)
		if p := c.activePrompt(); p != nil {
			res.State = "needs_verification"
			res.Prompt = p
			res.Message = "verification dialog shown in Remote Desktop Connection; answer it in the app"
			return res
		}
		if s, ok := newSession(before); ok {
			res.State = "session_open"
			res.SessionWindow = s.HWND
			res.Message = "remote session window opened"
			return res
		}
	}
	res.Message = "connection requested; no session or verification window detected yet"
	return res
}

func findConnectButton(dlg uintptr) uintptr {
	return findChild(dlg, idConnect, "Button")
}

// invokeConnect invokes the Connect button through UI Automation.
func (c *Client) invokeConnect() error {
	if c.UIA == nil {
		return errors.New("UI Automation is not available")
	}
	snap, err := c.UIA.Snapshot(c.HWND)
	if err != nil {
		return err
	}
	for i, e := range snap.Elements {
		if e.Type == "button" && strings.EqualFold(strings.TrimSpace(e.Name), "Connect") {
			return c.UIA.Invoke(snap.Token, i)
		}
	}
	return errors.New("Connect button not in the UI Automation tree")
}

// clickConnect posts BM_CLICK to the Connect button, which needs no focus.
func clickConnect(dlg uintptr) error {
	btn := findConnectButton(dlg)
	if btn == 0 {
		return errors.New("Connect button not found")
	}
	if !w32.IsWindowEnabled(btn) {
		return errors.New("Connect button is disabled")
	}
	if !w32.PostMessage(btn, w32.BM_CLICK, 0, 0) {
		return errors.New("PostMessage BM_CLICK failed")
	}
	return nil
}

// Connect types computer into the Computer box and starts the connection
// through the Connect button. If a credential or certificate dialog appears,
// it is returned unanswered in ConnectResult.Prompt.
func (c *Client) Connect(computer string) (ConnectResult, error) {
	name, err := validateComputer(computer)
	if err != nil {
		return ConnectResult{}, err
	}
	if err := c.check(); err != nil {
		return ConnectResult{}, err
	}
	if p := c.activePrompt(); p != nil {
		return ConnectResult{
			Computer: name,
			State:    "needs_verification",
			Prompt:   p,
			Message:  "a dialog is already open in Remote Desktop Connection; answer it in the app first",
		}, nil
	}
	box := findChild(c.HWND, idComputerBox, "Edit")
	if box == 0 {
		return ConnectResult{}, errors.New("Computer box not found")
	}
	if err := w32.SetTextMessage(box, name, msgTimeoutMS); err != nil {
		return ConnectResult{}, fmt.Errorf("set computer name: %w", err)
	}
	if shown := w32.TextMessage(box, msgTimeoutMS); !sameComputer(shown, name) {
		return ConnectResult{}, fmt.Errorf("Computer box shows %q, not %q", shown, name)
	}
	before := sessionSnapshot()
	method, err := appwin.Prefer(
		appwin.Step{Method: "uia_invoke", Run: c.invokeConnect},
		appwin.Step{Method: "button_click", Run: func() error { return clickConnect(c.HWND) }},
	)
	if err != nil {
		return ConnectResult{Computer: name}, fmt.Errorf("connect to %q: %w", name, err)
	}
	res := c.waitConnection(name, before)
	if res.Message == "" {
		res.Message = "via " + method
	} else {
		res.Message += " (via " + method + ")"
	}
	return res, nil
}

type rdpFileControl struct {
	index int
	check bool
	name  string
}

type rdpFileDialog struct {
	hwnd       uintptr
	snapshot   uia.Snapshot
	connect    int
	checkboxes []rdpFileControl
}

func mstscDialogSnapshot() map[uint64]bool {
	out := map[uint64]bool{}
	w32.EnumTopLevel(func(h uintptr) bool {
		if isMSTSC(h) && w32.ClassName(h) == classDialog && w32.IsWindowVisible(h) {
			out[uint64(h)] = true
		}
		return true
	})
	return out
}

func findRDPFileDialog(ui *uia.Client, excluded map[uint64]bool) (*rdpFileDialog, error) {
	var found *rdpFileDialog
	check := func(h uintptr) bool {
		snap, err := ui.Snapshot(h)
		if err != nil {
			return true
		}
		connect := -1
		checks := []rdpFileControl{}
		for i, e := range snap.Elements {
			if e.Disabled || e.Offscreen {
				continue
			}
			switch e.Type {
			case "checkbox":
				checks = append(checks, rdpFileControl{index: i, name: cleanText(e.Name), check: true})
			case "button":
				if connect < 0 && strings.EqualFold(cleanText(e.Name), "Connect") {
					connect = i
				}
			}
		}
		if connect >= 0 && found == nil {
			found = &rdpFileDialog{hwnd: h, snapshot: snap, connect: connect, checkboxes: checks}
			return false
		}
		return true
	}
	w32.EnumTopLevel(func(h uintptr) bool {
		if isMSTSC(h) && w32.ClassName(h) == classDialog && w32.IsWindowVisible(h) &&
			!excluded[uint64(h)] {
			return check(h)
		}
		return true
	})
	return found, nil
}

func waitRDPFileDialog(ui *uia.Client, excluded map[uint64]bool, timeout time.Duration) (*rdpFileDialog, error) {
	deadline := time.Now().Add(timeout)
	for {
		dialog, err := findRDPFileDialog(ui, excluded)
		if err != nil {
			return nil, err
		}
		if dialog != nil {
			return dialog, nil
		}
		if time.Now().After(deadline) {
			return nil, errors.New("mstsc did not show a Connect confirmation")
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func (d *rdpFileDialog) checks(ui *uia.Client) ([]RDPCheck, error) {
	out := make([]RDPCheck, 0, len(d.checkboxes))
	for _, control := range d.checkboxes {
		state, err := ui.ToggleState(d.snapshot.Token, control.index)
		if err != nil {
			return nil, fmt.Errorf("read checkbox %q: %w", control.name, err)
		}
		out = append(out, RDPCheck{Name: control.name, Checked: state == 1})
	}
	return out, nil
}

func acceptRDPCertificateWarning(ui *uia.Client, prompt *Prompt) ([]RDPCheck, error) {
	if prompt == nil || !isRDPCertificateWarning(prompt.Title, prompt.Text) {
		return nil, errors.New("mstsc showed a prompt that is not the RDP certificate warning")
	}
	hwnd := uintptr(prompt.HWND)
	snap, err := ui.Snapshot(hwnd)
	if err != nil {
		return nil, fmt.Errorf("read RDP certificate warning: %w", err)
	}
	yes := -1
	var checks []rdpFileControl
	for i, e := range snap.Elements {
		if e.Disabled || e.Offscreen {
			continue
		}
		switch e.Type {
		case "checkbox":
			checks = append(checks, rdpFileControl{index: i, name: cleanText(e.Name), check: true})
		case "button":
			if yes < 0 && strings.EqualFold(cleanText(e.Name), "Yes") {
				yes = i
			}
		}
	}
	if yes < 0 {
		return nil, errors.New("RDP certificate warning has no Yes button")
	}
	known := make([]RDPCheck, 0, len(checks))
	for _, control := range checks {
		state, err := ui.ToggleState(snap.Token, control.index)
		if err != nil {
			return nil, fmt.Errorf("read certificate checkbox %q: %w", control.name, err)
		}
		check := RDPCheck{Name: control.name, Checked: state == 1}
		if !check.Checked {
			if err := ui.Toggle(snap.Token, control.index); err != nil {
				return nil, fmt.Errorf("check certificate checkbox %q: %w", control.name, err)
			}
			state, err = ui.ToggleState(snap.Token, control.index)
			if err != nil {
				return nil, err
			}
			if state != 1 {
				return nil, fmt.Errorf("certificate checkbox %q did not become checked", control.name)
			}
			check.Checked = true
		}
		known = append(known, check)
	}
	if err := ui.Invoke(snap.Token, yes); err != nil {
		return nil, fmt.Errorf("click Yes on RDP certificate warning: %w", err)
	}
	return known, nil
}

func (c *Client) waitRDPFileConnection(name string, before map[uint64]bool, excluded map[uint64]bool) ConnectResult {
	res := ConnectResult{Computer: name, State: "connecting"}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(300 * time.Millisecond)
		if c.HWND != 0 && w32.ClassName(c.HWND) == classDialog && w32.IsWindowVisible(c.HWND) &&
			!isMainDialog(c.HWND) && !excluded[uint64(c.HWND)] {
			res.State = "needs_verification"
			res.Prompt = promptFromWindow(c.HWND)
			res.Message = "verification dialog shown in Remote Desktop Connection; answer it in the app"
			return res
		}
		if p := c.activePromptExcept(excluded); p != nil {
			res.State = "needs_verification"
			res.Prompt = p
			res.Message = "verification dialog shown in Remote Desktop Connection; answer it in the app"
			return res
		}
		if s, ok := newSession(before); ok {
			res.State = "session_open"
			res.SessionWindow = s.HWND
			res.Message = "remote session window opened"
			return res
		}
	}
	res.Message = "connection requested; no new session or verification window detected yet"
	return res
}

// OpenRDPFile validates and opens an RDP file. With confirm, it checks every
// checkbox on the resulting mstsc Connect dialog and invokes Connect. Without
// confirm it performs no shell action.
func OpenRDPFile(ref string, confirm bool, acknowledge func(uintptr) error) (RDPFileResult, error) {
	path, display, err := resolveRDPFile(ref)
	if err != nil {
		return RDPFileResult{}, err
	}
	result := RDPFileResult{Path: display, Preview: !confirm}
	if !confirm {
		result.Message = "RDP file validated; call again with confirm=true to open it and start the confirmation"
		return result, nil
	}
	beforeSessions := sessionSnapshot()
	beforeDialogs := mstscDialogSnapshot()
	if err := w32.OpenURL(path); err != nil {
		return result, fmt.Errorf("open RDP file: %w", err)
	}
	result.Opened = true
	ui := uia.NewClient()
	defer ui.Close()
	dialog, err := waitRDPFileDialog(ui, beforeDialogs, 20*time.Second)
	if err != nil {
		return result, err
	}
	result.Checks, err = dialog.checks(ui)
	if err != nil {
		return result, err
	}
	for i := range result.Checks {
		if result.Checks[i].Checked {
			continue
		}
		control := dialog.checkboxes[i]
		if err := ui.Toggle(dialog.snapshot.Token, control.index); err != nil {
			return result, fmt.Errorf("check %q: %w", control.name, err)
		}
		state, err := ui.ToggleState(dialog.snapshot.Token, control.index)
		if err != nil {
			return result, err
		}
		if state != 1 {
			return result, fmt.Errorf("checkbox %q did not become checked", control.name)
		}
		result.Checks[i].Checked = true
	}
	if err := ui.Invoke(dialog.snapshot.Token, dialog.connect); err != nil {
		return result, fmt.Errorf("click Connect: %w", err)
	}
	client := &Client{HWND: dialog.hwnd, UIA: ui}
	connection := client.waitRDPFileConnection(filepath.Base(path), beforeSessions, beforeDialogs)
	certificateAccepted := false
	warningDeadline := time.Now().Add(45 * time.Second)
	for {
		switch {
		case connection.Prompt != nil && isRDPCertificateWarning(connection.Prompt.Title, connection.Prompt.Text):
			certificateChecks, err := acceptRDPCertificateWarning(ui, connection.Prompt)
			if err != nil {
				return result, err
			}
			result.Checks = append(result.Checks, certificateChecks...)
			certificateAccepted = true
			time.Sleep(500 * time.Millisecond)
			connection = client.waitRDPFileConnection(filepath.Base(path), beforeSessions, beforeDialogs)
		case connection.Prompt != nil && isRDPConnectionProgress(connection.Prompt.Text) &&
			time.Now().Before(warningDeadline):
			time.Sleep(500 * time.Millisecond)
			connection = client.waitRDPFileConnection(filepath.Base(path), beforeSessions, beforeDialogs)
		default:
			goto connectionSettled
		}
	}
connectionSettled:
	if connection.SessionWindow == 0 {
		deadline := time.Now().Add(45 * time.Second)
		for time.Now().Before(deadline) {
			if session, ok := newSession(beforeSessions); ok {
				connection.State = "session_open"
				connection.SessionWindow = session.HWND
				connection.Prompt = nil
				connection.Message = "remote session window opened"
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
	result.Result = &connection
	result.SessionWindow = connection.SessionWindow
	result.Connected = connection.SessionWindow != 0
	result.Message = "all checkboxes were checked and Connect was clicked"
	if certificateAccepted {
		result.Message += "; the RDP certificate warning checkbox was checked and Yes was clicked"
	}
	if connection.SessionWindow != 0 && acknowledge != nil {
		time.Sleep(8 * time.Second)
		if err := acknowledge(uintptr(connection.SessionWindow)); err != nil {
			return result, fmt.Errorf("acknowledge PAM warning: %w", err)
		}
		result.WarningAcknowledged = true
		time.Sleep(5 * time.Second)
		if !w32.IsWindow(uintptr(connection.SessionWindow)) {
			result.Expired = true
			result.Connected = false
			result.Message = "PAM warning was acknowledged, but the RDP token expired and the session closed; download a fresh file and retry"
		} else {
			result.Connected = true
			result.Message = "all checkboxes were checked and Connect was clicked"
			if certificateAccepted {
				result.Message += "; the RDP certificate warning checkbox was checked and Yes was clicked"
			}
			result.Message += "; the PAM warning was acknowledged"
		}
	}
	return result, nil
}
