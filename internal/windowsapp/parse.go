//go:build windows

package windowsapp

import (
	"strings"

	"goui/internal/uia"
)

var promptKeywords = []string{
	"certificate", "credentials", "password", "verification code",
	"trust this", "connect anyway", "sign in", "authentication",
	"user account", "don't ask again",
}

// navView reports the selected left-rail page, e.g. "Devices".
func navView(elems []uia.Element) string {
	for _, e := range elems {
		if e.Type != "button" || !strings.HasPrefix(e.AutomationID, "nav-") {
			continue
		}
		if strings.Contains(e.Name, " Selected") {
			v := strings.TrimSuffix(e.Name, " Selected")
			v = strings.TrimSuffix(v, " Button")
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func deviceNameFromCard(name string) string {
	n := strings.TrimSpace(strings.TrimPrefix(name, "Connect to "))
	if idx := strings.Index(n, ". Press Enter"); idx >= 0 {
		n = n[:idx]
	}
	return strings.TrimSpace(strings.TrimSuffix(n, "."))
}

// parseDevices extracts connectable resource cards from the devices page.
func parseDevices(elems []uia.Element) []Device {
	out := []Device{}
	workspace := ""
	for i := 0; i < len(elems); i++ {
		e := elems[i]
		if e.Type == "button" && strings.HasPrefix(e.AutomationID, "group-header-") {
			workspace = strings.TrimPrefix(e.AutomationID, "group-header-")
			continue
		}
		if e.Type != "group" || !strings.Contains(e.AutomationID, "-card-") {
			continue
		}
		name := strings.TrimSpace(e.Name)
		if !strings.HasPrefix(name, "Connect to ") {
			continue
		}
		kind := e.AutomationID[:strings.Index(e.AutomationID, "-card-")]
		ws := workspace
		if strings.EqualFold(ws, deviceNameFromCard(name)) {
			ws = ""
		}
		d := Device{
			ID:        e.AutomationID,
			Name:      deviceNameFromCard(name),
			Workspace: ws,
			Kind:      strings.ToLower(kind),
			Offscreen: e.Offscreen,
			cardIndex: i,
		}
		for j := i + 1; j < len(elems); j++ {
			ce := elems[j]
			if ce.Type == "group" && strings.Contains(ce.AutomationID, "-card-") {
				break
			}
			if ce.Type == "button" && strings.HasPrefix(ce.Name, "Favorite ") {
				d.Favorite = true
			}
			if ce.Type == "button" && strings.HasPrefix(ce.Name, "Connect to ") {
				d.Connectable = true
				d.connectIndex = j
			}
		}
		out = append(out, d)
	}
	return out
}

func addUnique(list []string, s string) []string {
	for _, v := range list {
		if v == s {
			return list
		}
	}
	return append(list, s)
}

func mentionsPromptKeyword(s string) bool {
	low := strings.ToLower(s)
	for _, k := range promptKeywords {
		if strings.Contains(low, k) {
			return true
		}
	}
	return false
}

// inAppPrompt looks for a verification/credential prompt inside the Windows
// App window and collects its nearby text and buttons. It never answers it.
func inAppPrompt(elems []uia.Element) *Prompt {
	for i, e := range elems {
		if e.Type != "text" || !mentionsPromptKeyword(e.Name) {
			continue
		}
		p := &Prompt{Text: strings.TrimSpace(e.Name)}
		for j := i + 1; j < len(elems) && j <= i+25; j++ {
			ce := elems[j]
			if ce.Offscreen {
				continue
			}
			switch ce.Type {
			case "text":
				t := strings.TrimSpace(ce.Name)
				if t == "" || len(t) > 200 || strings.Contains(p.Text, t) {
					continue
				}
				if len(p.Text) < 600 {
					p.Text += " " + t
				}
			case "button":
				b := strings.TrimSpace(ce.Name)
				if b != "" && len(b) <= 40 {
					p.Buttons = addUnique(p.Buttons, b)
				}
			}
		}
		return p
	}
	return nil
}

func parseStatus(snap uia.Snapshot) Status {
	st := Status{HWND: uint64(snap.HWND), Devices: []Device{}}
	if len(snap.Elements) > 0 {
		st.WindowTitle = snap.Elements[0].Name
	}
	st.View = navView(snap.Elements)
	st.Devices = parseDevices(snap.Elements)
	st.Prompt = inAppPrompt(snap.Elements)
	return st
}

func findMoreOptions(elems []uia.Element, deviceName string) int {
	want := strings.ToLower("More options for " + deviceName)
	for i, e := range elems {
		if e.Type == "button" && strings.ToLower(strings.TrimSpace(e.Name)) == want {
			return i
		}
	}
	return -1
}

// findConnectMenuItem finds the Connect entry of an open device context menu.
func findConnectMenuItem(elems []uia.Element) int {
	for i, e := range elems {
		if strings.Contains(e.ClassName, "fui-MenuItem") && strings.EqualFold(strings.TrimSpace(e.Name), "Connect") {
			return i
		}
	}
	return -1
}

func findDevice(devices []Device, nameOrID string) (Device, error) {
	n := strings.TrimSpace(nameOrID)
	if n == "" {
		return Device{}, errDeviceNameRequired
	}
	lower := strings.ToLower(n)
	for _, d := range devices {
		if strings.EqualFold(d.ID, n) || strings.EqualFold(d.Name, n) {
			return d, nil
		}
	}
	for _, d := range devices {
		full := d.Name
		if d.Workspace != "" {
			full = d.Workspace + " / " + d.Name
		}
		if strings.Contains(strings.ToLower(full), lower) {
			return d, nil
		}
	}
	return Device{}, errDeviceNotFound(n)
}
