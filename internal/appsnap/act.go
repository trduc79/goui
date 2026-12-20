//go:build windows

package appsnap

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"goui/internal/uia"
	"goui/internal/w32"
)

// Act performs one action in an app window. Element actions (invoke, select,
// toggle, expand, setvalue, click) find an element by name and optional control
// type in a fresh snapshot and act on the nth match. Keyboard and text actions
// (key, type) first bring the window to the front, because they send real input.
//
// Actions that send or post content are the caller's responsibility to gate;
// Act performs whatever it is asked.
type ActRequest struct {
	Action string `json:"action"` // invoke, select, toggle, expand, setvalue, click, key, type, text
	Name   string `json:"name"` // element name (case-insensitive); required for element actions
	Type   string `json:"type"` // optional control type, e.g. Button, TabItem, Edit
	Nth    int    `json:"nth"` // which match to use, 0-based
	Value  string `json:"value"` // setvalue: the value; type: the text; key: the chord, e.g. Ctrl+2
	// Foreground forces the old behaviour for click, type, key and text: bring the
	// window to the front and send real input. Without it those actions are posted
	// to the app's web view when it has one, and Windows keeps the foreground.
	Foreground bool `json:"foreground,omitempty"`
}

// ActResult reports what Act did.
type ActResult struct {
	Action  string  `json:"action"`
	Matched int     `json:"matched"`
	Element Element `json:"element"`
	Window  string  `json:"window"`
	// Mode is "background" or "foreground" for the actions that send input.
	Mode string `json:"mode,omitempty"`
}

const actFocusTimeout = 3 * time.Second

// Act runs req against the window that find returns.
func Act(find Finder, req ActRequest) (ActResult, error) {
	h, err := find(0)
	if err != nil {
		return ActResult{}, err
	}
	if h == 0 {
		return ActResult{}, errors.New("window not found")
	}
	res := ActResult{Action: req.Action, Window: w32.WindowCaption(h)}

	if req.Action == "key" || req.Action == "text" {
		// Neither needs an element: key presses a chord and text types into
		// whatever has keyboard focus in the app window.
		var chord w32.Chord
		if req.Action == "key" {
			var err error
			if chord, err = w32.ParseChord(req.Value); err != nil {
				return res, err
			}
		}
		if rw := webView(h); rw != 0 && !req.Foreground {
			// Posted to the web view. A chord with a modifier cannot be posted (the
			// modifier state is read from the real keyboard), so that one falls through.
			if req.Action == "text" {
				res.Mode = "background"
				return res, w32.PostText(rw, req.Value, false)
			}
			if len(chord.Modifiers) == 0 {
				res.Mode = "background"
				return res, w32.SendKeyBackground(rw, chord.Key, chord.Extended)
			}
		}
		res.Mode = "foreground"
		if err := w32.EnsureForeground(h, actFocusTimeout); err != nil {
			return res, fmt.Errorf("bring window to front: %w", err)
		}
		if req.Action == "text" {
			return res, w32.SendText(req.Value)
		}
		return res, w32.SendChord(chord)
	}

	c := uia.NewClient()
	defer c.Close()
	snap, err := c.Snapshot(h)
	if err != nil {
		return res, fmt.Errorf("read UI Automation tree: %w", err)
	}

	var matches []int
	for i, e := range snap.Elements {
		if e.Offscreen {
			continue
		}
		if req.Name != "" && !strings.EqualFold(e.Name, req.Name) {
			continue
		}
		if req.Type != "" && !strings.EqualFold(e.Type, req.Type) {
			continue
		}
		if req.Name == "" && req.Type == "" {
			return res, errors.New("element action needs a name or type")
		}
		matches = append(matches, i)
	}
	res.Matched = len(matches)
	if len(matches) == 0 {
		return res, fmt.Errorf("no on-screen element matches name %q type %q", req.Name, req.Type)
	}
	if req.Nth < 0 || req.Nth >= len(matches) {
		return res, fmt.Errorf("nth %d out of range: %d matches", req.Nth, len(matches))
	}
	idx := matches[req.Nth]
	el := snap.Elements[idx]
	res.Element = Element{
		Type: el.Type, Name: el.Name, AutomationID: el.AutomationID, Class: el.ClassName,
		X: el.Rect.X, Y: el.Rect.Y, W: el.Rect.Width, H: el.Rect.Height,
		Offscreen: el.Offscreen, Disabled: el.Disabled,
	}
	if el.Disabled {
		return res, fmt.Errorf("element %q is disabled", el.Name)
	}

	switch req.Action {
	case "invoke":
		return res, c.Invoke(snap.Token, idx)
	case "select":
		return res, c.Select(snap.Token, idx)
	case "toggle":
		return res, c.Toggle(snap.Token, idx)
	case "expand":
		return res, c.Expand(snap.Token, idx, true)
	case "setvalue":
		return res, c.SetValue(snap.Token, idx, req.Value)
	case "click", "type":
		if rw := webView(h); rw != 0 && !req.Foreground {
			res.Mode = "background"
			pt, err := w32.ScreenToClient(rw, w32.POINT{X: el.Rect.X + el.Rect.Width/2, Y: el.Rect.Y + el.Rect.Height/2})
			if err != nil {
				return res, err
			}
			if err := w32.PostMouseClick(rw, pt.X, pt.Y, "left", false); err != nil {
				return res, err
			}
			if req.Action == "type" {
				time.Sleep(150 * time.Millisecond)
				return res, w32.PostText(rw, req.Value, false)
			}
			return res, nil
		}
		res.Mode = "foreground"
		if err := w32.EnsureForeground(h, actFocusTimeout); err != nil {
			return res, fmt.Errorf("bring window to front: %w", err)
		}
		cx := el.Rect.X + el.Rect.Width/2
		cy := el.Rect.Y + el.Rect.Height/2
		if err := w32.MouseClick(cx, cy, "left", false); err != nil {
			return res, err
		}
		if req.Action == "type" {
			time.Sleep(100 * time.Millisecond)
			return res, w32.SendText(req.Value)
		}
		return res, nil
	default:
		return res, fmt.Errorf("unknown action %q", req.Action)
	}
}

// webView returns the Chromium widget inside an app window (Teams, Slack, Edge and
// other Electron or WebView2 apps), or 0 when the app has none. Messages posted to
// it work without the window being active.
func webView(h uintptr) uintptr {
	var rw uintptr
	w32.EnumChildren(h, func(c uintptr) bool {
		if rw == 0 && w32.ClassName(c) == "Chrome_RenderWidgetHostHWND" {
			rw = c
		}
		return true
	})
	return rw
}
