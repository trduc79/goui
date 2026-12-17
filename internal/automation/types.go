package automation

import (
	"fmt"
	"strconv"
	"strings"

	"goui/internal/w32"
)

// Rect is a screen-coordinate rectangle.
type Rect struct {
	Left   int32 `json:"left"`
	Top    int32 `json:"top"`
	Right  int32 `json:"right"`
	Bottom int32 `json:"bottom"`
}

func rectFromW32(r w32.RECT) Rect {
	return Rect{Left: r.Left, Top: r.Top, Right: r.Right, Bottom: r.Bottom}
}

func (r Rect) Width() int32  { return r.Right - r.Left }
func (r Rect) Height() int32 { return r.Bottom - r.Top }
func (r Rect) Center() Point {
	return Point{X: r.Left + r.Width()/2, Y: r.Top + r.Height()/2}
}

func (r Rect) ToW32() w32.RECT {
	return w32.RECT{Left: r.Left, Top: r.Top, Right: r.Right, Bottom: r.Bottom}
}

// Point is a screen-coordinate point.
type Point struct {
	X int32 `json:"x"`
	Y int32 `json:"y"`
}

// Window describes a top-level window.
type Window struct {
	HWND       uintptr `json:"hwnd"`
	Title      string  `json:"title"`
	Class      string  `json:"class"`
	PID        uint32  `json:"pid"`
	Exe        string  `json:"exe"`
	Rect       Rect    `json:"rect"`
	Visible    bool    `json:"visible"`
	Enabled    bool    `json:"enabled"`
	Minimized  bool    `json:"minimized"`
	Maximized  bool    `json:"maximized"`
	Foreground bool    `json:"foreground"`
	TopMost    bool    `json:"topmost"`
	Owner      uintptr `json:"owner,omitempty"`
}

func windowFromW32(w w32.WindowInfo) Window {
	return Window{
		HWND:       w.HWND,
		Title:      w.Title,
		Class:      w.Class,
		PID:        w.PID,
		Exe:        w.Exe,
		Rect:       rectFromW32(w.Rect),
		Visible:    w.Visible,
		Enabled:    w.Enabled,
		Minimized:  w.Minimized,
		Maximized:  w.Maximized,
		Foreground: w.Foreground,
		TopMost:    w.TopMost,
		Owner:      w.Owner,
	}
}

// WindowQuery selects top-level windows. Empty fields are ignored.
type WindowQuery struct {
	HWND          uintptr `json:"hwnd,omitempty"`
	Title         string  `json:"title,omitempty"`
	ExactTitle    bool    `json:"exact_title,omitempty"`
	Class         string  `json:"class,omitempty"`
	Exe           string  `json:"exe,omitempty"`
	PID           uint32  `json:"pid,omitempty"`
	IncludeHidden bool    `json:"include_hidden,omitempty"`
}

func (q WindowQuery) Empty() bool {
	return q.HWND == 0 && q.Title == "" && q.Class == "" && q.Exe == "" && q.PID == 0
}

func (q WindowQuery) String() string {
	var parts []string
	if q.HWND != 0 {
		parts = append(parts, fmt.Sprintf("hwnd=%#x", q.HWND))
	}
	if q.Title != "" {
		if q.ExactTitle {
			parts = append(parts, "exact-title="+q.Title)
		} else {
			parts = append(parts, "title="+q.Title)
		}
	}
	if q.Class != "" {
		parts = append(parts, "class="+q.Class)
	}
	if q.Exe != "" {
		parts = append(parts, "exe="+q.Exe)
	}
	if q.PID != 0 {
		parts = append(parts, fmt.Sprintf("pid=%d", q.PID))
	}
	if len(parts) == 0 {
		return "(all windows)"
	}
	return strings.Join(parts, " ")
}

// ParseHWND parses a decimal or 0x-prefixed handle string.
func ParseHWND(s string) (uintptr, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty hwnd")
	}
	base := 10
	if strings.HasPrefix(strings.ToLower(s), "0x") {
		base = 16
		s = s[2:]
	}
	v, err := strconv.ParseUint(s, base, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid hwnd %q", s)
	}
	return uintptr(v), nil
}

// ParseWindowTarget parses a CLI/MCP window target. Supported forms:
//
//	0x1234 / 1234         hwnd
//	title=Notepad         title substring
//	exact-title=Notepad   exact title
//	class=Notepad         window class
//	exe=notepad.exe       process executable
//	pid=1234              process id
//	anything else         title substring
func ParseWindowTarget(s string) WindowQuery {
	s = strings.TrimSpace(s)
	if s == "" {
		return WindowQuery{}
	}
	lower := strings.ToLower(s)
	for _, p := range []struct{ prefix, kind string }{
		{"exact-title=", "exact-title"}, {"title=", "title"}, {"class=", "class"},
		{"exe=", "exe"}, {"pid=", "pid"}, {"hwnd=", "hwnd"},
	} {
		if strings.HasPrefix(lower, p.prefix) {
			val := s[len(p.prefix):]
			switch p.kind {
			case "exact-title":
				return WindowQuery{Title: val, ExactTitle: true, IncludeHidden: true}
			case "title":
				return WindowQuery{Title: val}
			case "class":
				return WindowQuery{Class: val}
			case "exe":
				return WindowQuery{Exe: val}
			case "pid":
				if v, err := strconv.ParseUint(strings.TrimSpace(val), 10, 32); err == nil {
					return WindowQuery{PID: uint32(v)}
				}
			case "hwnd":
				if h, err := ParseHWND(val); err == nil {
					return WindowQuery{HWND: h, IncludeHidden: true}
				}
			}
		}
	}
	// Bare hex handle or decimal handle.
	if strings.HasPrefix(lower, "0x") || isAllDigits(s) {
		if h, err := ParseHWND(s); err == nil && h != 0 {
			return WindowQuery{HWND: h, IncludeHidden: true}
		}
	}
	return WindowQuery{Title: s}
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// Control describes a child window/control.
type Control struct {
	HWND    uintptr `json:"hwnd"`
	Text    string  `json:"text"`
	Class   string  `json:"class"`
	Type    string  `json:"type"`
	ID      int32   `json:"id"`
	Rect    Rect    `json:"rect"`
	Visible bool    `json:"visible"`
	Enabled bool    `json:"enabled"`
	Depth   int     `json:"depth"`
	Parent  uintptr `json:"parent,omitempty"`
}

// ControlQuery selects controls inside a window. Empty fields are ignored.
type ControlQuery struct {
	HWND          uintptr `json:"hwnd,omitempty"`
	Text          string  `json:"text,omitempty"`
	ExactText     bool    `json:"exact_text,omitempty"`
	Class         string  `json:"class,omitempty"`
	Type          string  `json:"type,omitempty"`
	ID            int32   `json:"id,omitempty"`
	HasID         bool    `json:"-"`
	IncludeHidden bool    `json:"include_hidden,omitempty"`
}

func (q ControlQuery) Empty() bool {
	return q.HWND == 0 && q.Text == "" && q.Class == "" && q.Type == "" && !q.HasID
}

func (q ControlQuery) String() string {
	var parts []string
	if q.HWND != 0 {
		parts = append(parts, fmt.Sprintf("hwnd=%#x", q.HWND))
	}
	if q.Text != "" {
		parts = append(parts, "text="+q.Text)
	}
	if q.Class != "" {
		parts = append(parts, "class="+q.Class)
	}
	if q.Type != "" {
		parts = append(parts, "type="+q.Type)
	}
	if q.HasID {
		parts = append(parts, fmt.Sprintf("id=%d", q.ID))
	}
	if len(parts) == 0 {
		return "(any control)"
	}
	return strings.Join(parts, " ")
}
