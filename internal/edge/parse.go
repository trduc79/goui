//go:build windows

package edge

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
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

// parseTabs lists the tab strip items in order. Selected comes from the class
// name only as a hint; Edge marks the active tab through SelectionItem, so the
// client refines it with IsSelected.
func parseTabs(elems []uia.Element) []Tab {
	out := []Tab{}
	for i, e := range elems {
		if e.Type != "tabitem" || e.Offscreen {
			continue
		}
		name := strings.TrimSpace(e.Name)
		if name == "" {
			continue
		}
		out = append(out, Tab{
			Name:     name,
			Position: len(out) + 1,
			Selected: strings.Contains(strings.ToLower(e.ClassName), "selected"),
			index:    i,
		})
	}
	return out
}

// pageTitle is the name of the largest visible web-content document.
func pageTitle(elems []uia.Element) string {
	best := ""
	bestWidth := int32(200)
	for _, e := range elems {
		if e.Type != "document" || e.Offscreen || strings.TrimSpace(e.Name) == "" {
			continue
		}
		if e.Rect.Width > bestWidth {
			best, bestWidth = strings.TrimSpace(e.Name), e.Rect.Width
		}
	}
	return best
}

func downloadsOpen(elems []uia.Element) bool {
	for _, e := range elems {
		if e.Offscreen || e.Type != "button" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(e.Name), "Open downloads folder") {
			return true
		}
	}
	return false
}

func downloadsToolbarButton(elems []uia.Element) int {
	for i, e := range elems {
		if e.Offscreen || e.Disabled || e.Type != "button" {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(e.Name))
		class := strings.ToLower(strings.TrimSpace(e.ClassName))
		if class == "toolbardownloadsbutton" ||
			(name == "downloads" && strings.Contains(class, "download")) {
			return i
		}
	}
	return -1
}

// parseDownloads reads only list items in Edge's native Downloads flyout. The
// main browser snapshot may contain the flyout as descendants, so the presence
// of its "Open downloads folder" button distinguishes it from a Downloads tab.
func parseDownloads(snap uia.Snapshot) DownloadsStatus {
	st := DownloadsStatus{HWND: uint64(snap.HWND), Open: downloadsOpen(snap.Elements)}
	if !st.Open {
		return st
	}
	for i, e := range snap.Elements {
		if e.Offscreen || e.Type != "listitem" {
			continue
		}
		d := Download{Name: strings.TrimSpace(e.Name)}
		for j := i + 1; j < len(snap.Elements); j++ {
			child := snap.Elements[j]
			if child.Type == "listitem" {
				break
			}
			if child.Offscreen || !rectWithin(child.Rect, e.Rect) {
				continue
			}
			switch child.Type {
			case "text":
				text := strings.TrimSpace(child.Name)
				if d.Name == "" && text != "" {
					d.Name = text
				}
				switch strings.ToLower(text) {
				case "canceled", "cancelled", "complete", "completed", "failed":
					d.Status = text
				}
			case "button", "hyperlink":
				action := strings.TrimSpace(child.Name)
				if action == "" {
					continue
				}
				d.Actions = append(d.Actions, action)
				if child.Type == "button" && strings.EqualFold(action, "Keep") {
					d.keepIdx = j
				}
			}
		}
		d.Warning = strings.Contains(strings.ToLower(d.Name), "harm your device") || d.keepIdx > 0
		if d.Name != "" || len(d.Actions) > 0 {
			st.Items = append(st.Items, d)
		}
	}
	return st
}

func findKeepDownload(items []Download, name string) (Download, error) {
	return findKeepDownloadMatching(items, DownloadMatch{File: name})
}

func findKeepDownloadMatching(items []Download, match DownloadMatch) (Download, error) {
	candidates, err := matchingKeepDownloads(items, match)
	if err != nil {
		return Download{}, err
	}
	switch len(candidates) {
	case 1:
		return candidates[0], nil
	case 0:
		if match.File == "" && len(match.Extensions) == 0 && len(match.Patterns) == 0 {
			return Download{}, errors.New("no blocked download offers Keep; pass a file name after starting the download")
		}
		return Download{}, fmt.Errorf("no blocked download matching the selector offers Keep")
	default:
		return Download{}, fmt.Errorf("%d blocked downloads match the selector; add a more specific file, extension or regex", len(candidates))
	}
}

func matchingKeepDownloads(items []Download, match DownloadMatch) ([]Download, error) {
	query := strings.ToLower(strings.TrimSpace(match.File))
	extensions := make([]string, 0, len(match.Extensions))
	for _, extension := range match.Extensions {
		ext := strings.ToLower(strings.TrimSpace(extension))
		if ext != "" && !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		if ext == "" {
			return nil, errors.New("download extension cannot be blank")
		}
		extensions = append(extensions, ext)
	}
	patterns := make([]*regexp.Regexp, 0, len(match.Patterns))
	for _, pattern := range match.Patterns {
		if strings.TrimSpace(pattern) == "" {
			return nil, errors.New("download regex pattern cannot be blank")
		}
		re, err := regexp.Compile("(?i:" + pattern + ")")
		if err != nil {
			return nil, fmt.Errorf("invalid download regex %q: %w", pattern, err)
		}
		patterns = append(patterns, re)
	}

	var matches []Download
	for _, item := range items {
		if item.keepIdx <= 0 {
			continue
		}
		name := cleanDownloadName(item.Name)
		if query != "" && !strings.Contains(strings.ToLower(name), query) {
			continue
		}
		if len(extensions) > 0 && !containsDownloadExtension(extensions, name) {
			continue
		}
		if len(patterns) > 0 && !matchesDownloadPattern(patterns, name) {
			continue
		}
		matches = append(matches, item)
	}
	return matches, nil
}

func downloadMatchDefaults(match DownloadMatch) (DownloadMatch, error) {
	if len(match.Extensions) == 0 {
		extensions, err := downloadEnvList("GOUI_EDGE_DOWNLOAD_EXTENSIONS", "GOUI_EDGE_DOWNLOAD_ALLOW_EXTENSIONS")
		if err != nil {
			return DownloadMatch{}, err
		}
		match.Extensions = extensions
	}
	if len(match.Patterns) == 0 {
		patterns, err := downloadEnvList("GOUI_EDGE_DOWNLOAD_PATTERNS", "GOUI_EDGE_DOWNLOAD_ALLOW_PATTERNS")
		if err != nil {
			return DownloadMatch{}, err
		}
		match.Patterns = patterns
	}
	return match, nil
}

func downloadEnvList(names ...string) ([]string, error) {
	for _, name := range names {
		value := strings.TrimSpace(os.Getenv(name))
		if value == "" {
			continue
		}
		var list []string
		if strings.HasPrefix(value, "[") {
			if err := json.Unmarshal([]byte(value), &list); err != nil {
				return nil, fmt.Errorf("%s is not a valid JSON string array: %w", name, err)
			}
			return list, nil
		}
		return strings.FieldsFunc(value, func(r rune) bool {
			return r == ',' || r == ';' || r == '\n'
		}), nil
	}
	return nil, nil
}

func cleanDownloadName(name string) string {
	name = strings.TrimSpace(name)
	if i := strings.Index(strings.ToLower(name), " could harm your device"); i >= 0 {
		name = name[:i]
	}
	return strings.TrimSpace(name)
}

func containsDownloadExtension(extensions []string, name string) bool {
	lower := strings.ToLower(name)
	for _, extension := range extensions {
		if strings.HasSuffix(lower, extension) {
			return true
		}
	}
	return false
}

func matchesDownloadPattern(patterns []*regexp.Regexp, name string) bool {
	for _, pattern := range patterns {
		if pattern.MatchString(name) {
			return true
		}
	}
	return false
}

// securityHints mark prompts that must never be answered automatically.
var securityHints = []string{"password", "passkey", "certificate", "credential", "sign in", "user name", "trust"}

// dialogHints identify a modal container in the tree.
var dialogHints = []string{"dialog", "sign in", "authentication", "permission"}

// rectWithin reports whether inner is inside outer. Unknown (zero-sized)
// geometry never proves an element is outside.
func rectWithin(inner, outer uia.Rect) bool {
	if outer.Width <= 0 || outer.Height <= 0 || inner.Width <= 0 || inner.Height <= 0 {
		return true
	}
	return inner.X >= outer.X && inner.Y >= outer.Y &&
		inner.X+inner.Width <= outer.X+outer.Width &&
		inner.Y+inner.Height <= outer.Y+outer.Height
}

// parseDialog finds an open modal prompt and reads its text, fields and
// buttons. It never reads field values. The snapshot root (the browser window)
// is never a dialog, and the scan stops when the flat pre-order list leaves the
// dialog's rectangle.
func parseDialog(elems []uia.Element) *Dialog {
	start := -1
	for i := 1; i < len(elems); i++ {
		e := elems[i]
		if e.Offscreen {
			continue
		}
		if e.Type != "group" && e.Type != "window" {
			continue
		}
		if e.Type == "window" && !strings.Contains(strings.ToLower(e.ClassName), "dialog") {
			continue // only real dialog windows, never the browser frame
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
	box := elems[start]
	d := &Dialog{Title: strings.TrimSpace(box.Name)}
	for i := start + 1; i < len(elems) && i < start+40; i++ {
		e := elems[i]
		if e.Offscreen {
			continue
		}
		if !rectWithin(e.Rect, box.Rect) {
			break // left the dialog subtree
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
	// Classify from everything readable: a prompt that only says "example.com"
	// but has "User name"/"Password" fields is still a credential prompt.
	classify := strings.ToLower(d.Title + " " + d.Text + " " + fieldNames(d) + " " + strings.Join(d.Buttons, " "))
	for _, hint := range securityHints {
		if strings.Contains(classify, hint) {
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
	for _, tab := range parseTabs(snap.Elements) {
		if tab.Selected {
			st.ActiveTab = tab.Name
			break
		}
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
	var matches []Tab
	for _, tab := range tabs {
		if strings.Contains(strings.ToLower(tab.Name), lower) {
			matches = append(matches, tab)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return Tab{}, fmt.Errorf("tab %q is ambiguous (%d matches); use --index", name, len(matches))
	}
	return Tab{}, errTabNotFound(name, index)
}
