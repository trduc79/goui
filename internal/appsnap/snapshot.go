//go:build windows

// Package appsnap takes read-only snapshots of any application window through
// UI Automation. Each app adapter supplies only a way to find its window; the
// snapshot itself is the same for Teams, Slack, OneNote, Storage Explorer and
// any app added later.
package appsnap

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"goui/internal/uia"
	"goui/internal/w32"
)

// DefaultMax caps how many UI elements a full snapshot writes.
const DefaultMax = 3000

// maxNameRunes cuts long names in compact snapshots so they fit the optical link.
const maxNameRunes = 160

// Finder returns the main window of an app. hwnd may be zero to search, or an
// existing handle to validate.
type Finder func(hwnd uintptr) (uintptr, error)

// Element is one UI Automation element.
type Element struct {
	Type         string `json:"type"`
	Name         string `json:"name,omitempty"`
	AutomationID string `json:"automation_id,omitempty"`
	Class        string `json:"class,omitempty"`
	X            int32  `json:"x"`
	Y            int32  `json:"y"`
	W            int32  `json:"w"`
	H            int32  `json:"h"`
	Offscreen    bool   `json:"offscreen,omitempty"`
	Disabled     bool   `json:"disabled,omitempty"`
}

// Snapshot is a point-in-time copy of an app window's UI Automation tree.
type Snapshot struct {
	CapturedAt   string    `json:"captured_at"`
	HWND         uint64    `json:"hwnd"`
	Title        string    `json:"title"`
	Exe          string    `json:"exe"`
	ElementCount int       `json:"element_count"`
	Truncated    bool      `json:"truncated"`
	Elements     []Element `json:"elements"`
}

// Take reads the UI Automation tree of the window that find returns. It sends
// no input. The only window-state change is whatever find does to restore a
// hidden window, which does not activate it.
func Take(find Finder, hwnd uintptr, max int) (Snapshot, error) {
	if max <= 0 {
		max = DefaultMax
	}
	h, err := find(hwnd)
	if err != nil {
		return Snapshot{}, err
	}
	if h == 0 {
		return Snapshot{}, errors.New("window not found")
	}
	c := uia.NewClient()
	defer c.Close()
	raw, err := c.Snapshot(h)
	if err != nil {
		return Snapshot{}, fmt.Errorf("read UI Automation tree: %w", err)
	}
	out := Snapshot{
		CapturedAt:   time.Now().Format(time.RFC3339),
		HWND:         uint64(h),
		Title:        w32.WindowCaption(h),
		Exe:          w32.ProcessName(w32.WindowPID(h)),
		ElementCount: len(raw.Elements),
		Elements:     []Element{},
	}
	for _, e := range raw.Elements {
		if len(out.Elements) >= max {
			out.Truncated = true
			break
		}
		out.Elements = append(out.Elements, Element{
			Type:         e.Type,
			Name:         e.Name,
			AutomationID: e.AutomationID,
			Class:        e.ClassName,
			X:            e.Rect.X,
			Y:            e.Rect.Y,
			W:            e.Rect.Width,
			H:            e.Rect.Height,
			Offscreen:    e.Offscreen,
			Disabled:     e.Disabled,
		})
	}
	return out, nil
}

// Compact returns a small JSON form of snap: only named, on-screen elements,
// with long names cut and at most max elements. It is what travels over the
// optical link, where each frame carries about 96 bytes.
func Compact(snap Snapshot, max int) ([]byte, error) {
	if max <= 0 {
		max = DefaultMax
	}
	type element struct {
		Type string `json:"type"`
		Name string `json:"name"`
		X    int32  `json:"x"`
		Y    int32  `json:"y"`
		W    int32  `json:"w"`
		H    int32  `json:"h"`
	}
	out := struct {
		CapturedAt   string    `json:"captured_at"`
		Title        string    `json:"title"`
		ElementCount int       `json:"element_count"`
		Truncated    bool      `json:"truncated"`
		Elements     []element `json:"elements"`
	}{
		CapturedAt:   snap.CapturedAt,
		Title:        snap.Title,
		ElementCount: snap.ElementCount,
		Elements:     []element{},
	}
	for _, e := range snap.Elements {
		if e.Name == "" || e.Offscreen {
			continue
		}
		if len(out.Elements) >= max {
			out.Truncated = true
			break
		}
		name := e.Name
		if utf8.RuneCountInString(name) > maxNameRunes {
			name = string([]rune(name)[:maxNameRunes])
		}
		out.Elements = append(out.Elements, element{Type: e.Type, Name: name, X: e.X, Y: e.Y, W: e.W, H: e.H})
	}
	return json.Marshal(out)
}
