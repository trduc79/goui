//go:build windows

package windowsapp

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"goui/internal/appwin"
	"goui/internal/uia"
	"goui/internal/w32"
)

// mainWindow selects the Windows App main window. The app may be running in
// the system tray; appwin restores a hidden window without activation.
var mainWindow = appwin.Match{
	Name:      "Windows App",
	Processes: []string{"windows365.exe"},
	Classes:   []string{"mainwindow"},
	Title:     "windows app",
}

// packagedApp is the shell launch target for the Windows App package.
const packagedApp = `shell:AppsFolder\MicrosoftCorporationII.Windows365_8wekyb3d8bbwe!Windows365`

var errDeviceNameRequired = errors.New("device name is required")

func errDeviceNotFound(name string) error {
	return fmt.Errorf("device %q not found in Windows App", name)
}

// Client provides background UIA access to the Windows App.
type Client struct {
	HWND uintptr
	UIA  *uia.Client
}

// FindWindow locates the Windows App main window. hwnd may be zero to search,
// or an existing window handle to use directly. A hidden (system tray) window
// is restored without activation.
func FindWindow(hwnd uintptr) (uintptr, error) {
	return appwin.Resolve(hwnd, mainWindow)
}

// New attaches to an already running Windows App.
func New(hwnd uintptr) (*Client, error) {
	h, err := FindWindow(hwnd)
	if err != nil {
		return nil, err
	}
	return &Client{HWND: h, UIA: uia.NewClient()}, nil
}

func launch() error {
	// The app execution alias is on PATH; the AUMID is the fallback.
	if err := w32.OpenURL("windows365.exe"); err == nil {
		return nil
	}
	return w32.OpenURL(packagedApp)
}

// Open attaches to the Windows App, starting it first when it is not running.
func Open(hwnd uintptr) (*Client, error) {
	if hwnd != 0 {
		return New(hwnd)
	}
	if h, err := FindWindow(0); err == nil {
		return &Client{HWND: h, UIA: uia.NewClient()}, nil
	}
	if err := launch(); err != nil {
		return nil, fmt.Errorf("open Windows App: %w", err)
	}
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		if h, err := FindWindow(0); err == nil {
			return &Client{HWND: h, UIA: uia.NewClient()}, nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return nil, errors.New("Windows App did not start")
}

func (c *Client) Close() {
	if c != nil && c.UIA != nil {
		c.UIA.Close()
	}
}

func (c *Client) snapshot() (uia.Snapshot, error) {
	if c == nil || c.UIA == nil {
		return uia.Snapshot{}, errors.New("Windows App client is closed")
	}
	return c.UIA.Snapshot(c.HWND)
}

func (c *Client) keepMinimizedForAutomation() func() {
	if c == nil || c.HWND == 0 || !w32.IsIconic(c.HWND) {
		return func() {}
	}
	foreground := w32.RootWindow(w32.GetForegroundWindow())
	w32.ShowWindow(c.HWND, w32.SW_SHOWNOACTIVATE)
	time.Sleep(300 * time.Millisecond)
	return func() {
		w32.ShowWindow(c.HWND, w32.SW_SHOWMIN)
		if foreground != 0 && foreground != w32.RootWindow(c.HWND) &&
			w32.RootWindow(w32.GetForegroundWindow()) == w32.RootWindow(c.HWND) {
			_ = w32.EnsureForeground(foreground, time.Second)
		}
	}
}

// Status describes the Windows App window, the selected page, the devices it
// lists and any verification prompt currently shown.
func (c *Client) Status() (Status, error) {
	snap, err := c.snapshot()
	if err != nil {
		return Status{}, err
	}
	return parseStatus(snap), nil
}

// Devices lists the connectable resource cards on the current page.
func (c *Client) Devices() ([]Device, error) {
	st, err := c.Status()
	if err != nil {
		return nil, err
	}
	return st.Devices, nil
}

func visibleWindowSet() map[uintptr]w32.WindowInfo {
	set := map[uintptr]w32.WindowInfo{}
	w32.EnumTopLevel(func(h uintptr) bool {
		if w32.IsWindowVisible(h) {
			set[h] = w32.BuildWindowInfo(h)
		}
		return true
	})
	return set
}

func isSessionWindow(info w32.WindowInfo) bool {
	class := strings.ToLower(info.Class)
	if strings.Contains(class, "tscshellcontainer") {
		return true
	}
	if strings.Contains(class, "credential") || strings.Contains(class, "dialog") ||
		strings.Contains(strings.ToLower(info.Title), "security") {
		return false
	}
	return strings.EqualFold(info.Exe, "msrdc.exe")
}

// promptFromWindow reads the accessible content of a new dialog so the caller
// can show it to the user. It never answers the dialog.
func (c *Client) promptFromWindow(info w32.WindowInfo) *Prompt {
	p := &Prompt{HWND: uint64(info.HWND), Title: info.Title, Class: info.Class, Process: info.Exe}
	snap, err := c.UIA.Snapshot(info.HWND)
	if err != nil {
		return p
	}
	var texts []string
	for _, e := range snap.Elements {
		if e.Offscreen || e.Type != "text" {
			continue
		}
		t := strings.TrimSpace(e.Name)
		if t == "" || len(t) > 300 {
			continue
		}
		texts = append(texts, t)
		if len(texts) >= 8 {
			break
		}
	}
	p.Text = strings.Join(texts, " ")
	for _, e := range snap.Elements {
		if e.Type != "button" || e.Offscreen {
			continue
		}
		if b := strings.TrimSpace(e.Name); b != "" && len(b) <= 40 {
			p.Buttons = addUnique(p.Buttons, b)
		}
	}
	return p
}

// waitConnection waits briefly for either a remote session window or a
// verification prompt to appear.
func (c *Client) waitConnection(dev Device, before map[uintptr]w32.WindowInfo) ConnectResult {
	res := ConnectResult{Device: dev, State: "connecting"}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(300 * time.Millisecond)
		after := visibleWindowSet()
		var fresh []w32.WindowInfo
		for h, info := range after {
			if _, ok := before[h]; !ok {
				fresh = append(fresh, info)
			}
		}
		sort.Slice(fresh, func(a, b int) bool { return fresh[a].HWND < fresh[b].HWND })
		for _, info := range fresh {
			if isSessionWindow(info) {
				res.State = "session_open"
				res.SessionWindow = uint64(info.HWND)
				res.Message = "remote connection window opened"
				return res
			}
			res.State = "needs_verification"
			res.Prompt = c.promptFromWindow(info)
			return res
		}
		if snap, err := c.snapshot(); err == nil {
			if p := inAppPrompt(snap.Elements); p != nil {
				res.State = "needs_verification"
				res.Prompt = p
				return res
			}
		}
	}
	res.Message = "connection requested; no session or verification window detected yet"
	return res
}

// connectViaMenu opens the device card's "..." menu and invokes Connect.
func (c *Client) connectViaMenu(deviceName string) error {
	snap, err := c.snapshot()
	if err != nil {
		return err
	}
	idx := findMoreOptions(snap.Elements, deviceName)
	if idx < 0 {
		return errors.New("device options button not found")
	}
	if err := c.UIA.Invoke(snap.Token, idx); err != nil {
		return err
	}
	time.Sleep(400 * time.Millisecond)
	menuSnap, err := c.snapshot()
	if err != nil {
		return err
	}
	mi := findConnectMenuItem(menuSnap.Elements)
	if mi < 0 {
		return errors.New("Connect menu item not found")
	}
	return c.UIA.Invoke(menuSnap.Token, mi)
}

// connectViaCardButton invokes the card's direct Connect button.
func (c *Client) connectViaCardButton(nameOrID string) error {
	snap, err := c.snapshot()
	if err != nil {
		return err
	}
	fresh, err := findDevice(parseDevices(snap.Elements), nameOrID)
	if err != nil {
		return err
	}
	if !fresh.Connectable {
		return errors.New("device card has no direct Connect button")
	}
	return c.UIA.Invoke(snap.Token, fresh.connectIndex)
}

// Connect opens device by name (or card ID) and starts the remote connection.
// If the app asks for verification, the prompt is returned unanswered in
// ConnectResult.Prompt so the caller can ask the user.
func (c *Client) Connect(nameOrID string) (ConnectResult, error) {
	restore := c.keepMinimizedForAutomation()
	defer restore()
	w32.WaitForAppIdle(c.HWND, 10*time.Second)
	before := visibleWindowSet()
	snap, err := c.snapshot()
	if err != nil {
		return ConnectResult{}, err
	}
	dev, err := findDevice(parseDevices(snap.Elements), nameOrID)
	if err != nil {
		return ConnectResult{}, err
	}
	if dev.Offscreen {
		_ = c.UIA.ScrollIntoView(snap.Token, dev.cardIndex)
		time.Sleep(300 * time.Millisecond)
		if snap, err = c.snapshot(); err != nil {
			return ConnectResult{}, err
		}
		if fresh, ferr := findDevice(parseDevices(snap.Elements), nameOrID); ferr == nil {
			dev = fresh
		}
	}
	// Background-first: the app's own menu action, then the card button.
	// Neither takes the foreground.
	method, err := appwin.Prefer(
		appwin.Step{Method: "menu", Run: func() error { return c.connectViaMenu(dev.Name) }},
		appwin.Step{Method: "card_button", Run: func() error { return c.connectViaCardButton(nameOrID) }},
	)
	if err != nil {
		return ConnectResult{Device: dev}, fmt.Errorf("connect device %q: %w", dev.Name, err)
	}
	res := c.waitConnection(dev, before)
	if res.Message == "" {
		res.Message = "via " + method
	} else {
		res.Message += " (via " + method + ")"
	}
	return res, nil
}
