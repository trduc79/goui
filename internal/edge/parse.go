//go:build windows

package edge

import (
	"errors"
	"fmt"
	"strings"

	"goui/internal/uia"
)

// omniboxHints identify the address bar in Chromium's accessibility tree.
var omniboxHints = []string{"address and search", "search or enter", "omnibox", "address bar"}

// findOmnibox returns the snapshot index of the address/search bar, or -1.
func findOmnibox(elems []uia.Element) int {
	for i, e := range elems {
		if e.Type != "combobox" && e.Type != "edit" {
			continue
		}
		low := strings.ToLower(e.Name + " " + e.ClassName)
		for _, hint := range omniboxHints {
			if strings.Contains(low, hint) {
				return i
			}
		}
	}
	return -1
}

// parseTabs lists the tab strip items in order.
func parseTabs(elems []uia.Element) []Tab {
	out := []Tab{}
	for i, e := range elems {
		if e.Type != "tabitem" {
			continue
		}
		name := strings.TrimSpace(e.Name)
		if name == "" {
			continue
		}
		out = append(out, Tab{
			Name:     name,
			Selected: strings.Contains(strings.ToLower(e.ClassName), "selected"),
			index:    i,
		})
	}
	return out
}

// pageTitle is the name of the main web-content document.
func pageTitle(elems []uia.Element) string {
	for _, e := range elems {
		if e.Type == "document" && strings.TrimSpace(e.Name) != "" && e.Rect.Width > 200 {
			return strings.TrimSpace(e.Name)
		}
	}
	return ""
}

// securityHints mark prompts that must never be answered automatically.
var securityHints = []string{"password", "passkey", "certificate", "credential", "sign in", "user name", "trust"}

// dialogHints identify a modal container in the tree.
var dialogHints = []string{"dialog", "sign in", "authentication", "permission"}

// parseDialog finds an open modal prompt and reads its text, fields and
// buttons. It never reads field values.
func parseDialog(elems []uia.Element) *Dialog {
	start := -1
	for i, e := range elems {
		if e.Type != "group" && e.Type != "window" {
			continue
		}
		low := strings.ToLower(e.Name + " " + e.ClassName)
		for _, hint := range dialogHints {
			if strings.Contains(low, hint) {
				start = i
				break
			}
		}
		if start >= 0 {
			break
		}
	}
	if start < 0 {
		return nil
	}
	d := &Dialog{Title: strings.TrimSpace(elems[start].Name)}
	for i := start + 1; i < len(elems) && i < start+40; i++ {
		e := elems[i]
		if e.Type == "window" && i > start+1 {
			break
		}
		switch e.Type {
		case "text":
			if t := strings.TrimSpace(e.Name); t != "" && len(d.Text) < 400 {
				d.Text = strings.TrimSpace(d.Text + " " + t)
			}
		case "edit", "combobox", "checkbox":
			if f := strings.TrimSpace(e.Name); f != "" {
				d.Fields = append(d.Fields, Field{Name: f, Type: e.Type, index: i})
			}
		case "button":
			if b := strings.TrimSpace(e.Name); b != "" && len(b) <= 40 {
				d.Buttons = append(d.Buttons, b)
				d.buttonIdx = append(d.buttonIdx, i)
			}
		}
	}
	if len(d.Buttons) == 0 && len(d.Fields) == 0 {
		return nil
	}
	low := strings.ToLower(d.Title + " " + d.Text)
	for _, hint := range securityHints {
		if strings.Contains(low, hint) {
			d.Security = true
			break
		}
	}
	return d
}

// parseStatus reads the window title, tab strip, page title and dialog.
func parseStatus(snap uia.Snapshot) Status {
	st := Status{}
	if len(snap.Elements) > 0 {
		st.WindowTitle = snap.Elements[0].Name
	}
	tabs := parseTabs(snap.Elements)
	for _, tab := range tabs {
		if tab.Selected {
			st.ActiveTab = tab.Name
			break
		}
	}
	if st.ActiveTab == "" && len(tabs) > 0 {
		st.ActiveTab = tabs[0].Name
	}
	st.PageTitle = pageTitle(snap.Elements)
	st.Dialog = parseDialog(snap.Elements)
	return st
}

func errTabNameRequired() error { return errors.New("tab name or index is required") }

func errTabNotFound(name string, index int) error {
	if name == "" {
		return fmt.Errorf("tab %d not found", index)
	}
	return fmt.Errorf("tab %q not found", name)
}

func findTab(tabs []Tab, name string, index int) (Tab, error) {
	if index > 0 {
		if index > len(tabs) {
			return Tab{}, errTabNotFound(name, index)
		}
		return tabs[index-1], nil
	}
	n := strings.TrimSpace(name)
	if n == "" {
		return Tab{}, errTabNameRequired()
	}
	for _, tab := range tabs {
		if strings.EqualFold(tab.Name, n) {
			return tab, nil
		}
	}
	lower := strings.ToLower(n)
	for _, tab := range tabs {
		if strings.Contains(strings.ToLower(tab.Name), lower) {
			return tab, nil
		}
	}
	return Tab{}, errTabNotFound(name, index)
}
