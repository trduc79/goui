package automation

import (
	"fmt"
	"strings"

	"goui/internal/w32"
)

// ControlType maps a Win32 window class to a friendly control type.
func ControlType(class string) string {
	lower := strings.ToLower(class)
	switch {
	case lower == "button":
		return "button"
	case lower == "edit" || strings.HasPrefix(lower, "richedit") || strings.Contains(lower, "scintilla"):
		return "edit"
	case lower == "combobox" || lower == "comboboxex32":
		return "combobox"
	case lower == "listbox":
		return "listbox"
	case lower == "syslistview32" || lower == "directuihwnd":
		return "list"
	case lower == "systreeview32":
		return "tree"
	case lower == "sysheader32":
		return "header"
	case lower == "static":
		return "text"
	case lower == "msctls_progress32":
		return "progress"
	case lower == "msctls_trackbar32":
		return "slider"
	case lower == "msctls_updown32":
		return "spinner"
	case lower == "msctls_tab32" || lower == "systabcontrol32":
		return "tab"
	case lower == "toolbarwindow32":
		return "toolbar"
	case lower == "scrollbar":
		return "scrollbar"
	case lower == "richedit20a" || lower == "richedit20w" || strings.HasPrefix(lower, "richedit50"):
		return "edit"
	default:
		return "control"
	}
}

func controlText(hwnd uintptr, class string) string {
	// WM_GETTEXT works across processes for standard controls; top-level
	// captions are retrieved directly. The generous timeout avoids returning
	// empty text when the target app is briefly busy processing injected
	// input (RichEdit/Notepad can take a few hundred ms after a paste-like
	// burst of keystrokes).
	t := w32.TextMessage(hwnd, 1000)
	if t != "" {
		return t
	}
	return w32.WindowCaption(hwnd)
}

func controlDepth(hwnd, root uintptr) int {
	depth := 0
	cur := w32.ParentWindow(hwnd)
	for cur != 0 && cur != root && depth < 64 {
		depth++
		cur = w32.ParentWindow(cur)
	}
	if cur == root {
		depth++
	}
	return depth
}

// Controls enumerates descendant controls of a window in tree order.
func (e *Engine) Controls(win uintptr, q ControlQuery, includeHidden bool) ([]Control, error) {
	if !w32.IsWindow(win) {
		return nil, fmt.Errorf("window %#x does not exist", win)
	}
	var out []Control
	w32.EnumChildren(win, func(h uintptr) bool {
		cls := w32.ClassName(h)
		vis := w32.IsWindowVisible(h)
		info := Control{
			HWND:    h,
			Text:    controlText(h, cls),
			Class:   cls,
			Type:    ControlType(cls),
			ID:      w32.ControlID(h),
			Visible: vis,
			Enabled: w32.IsWindowEnabled(h),
			Depth:   controlDepth(h, win),
			Parent:  w32.ParentWindow(h),
		}
		if r, err := w32.GetWindowRect(h); err == nil {
			info.Rect = rectFromW32(r)
		}
		if !includeHidden && !q.IncludeHidden && !vis && q.HWND == 0 {
			return true
		}
		if matchControl(info, q) {
			out = append(out, info)
		}
		return true
	})
	if out == nil {
		out = []Control{}
	}
	return out, nil
}

// ResolveControl finds the first control matching q inside win.
func (e *Engine) ResolveControl(win uintptr, q ControlQuery) (Control, error) {
	if !w32.IsWindow(win) {
		return Control{}, fmt.Errorf("window %#x does not exist", win)
	}
	cs, err := e.Controls(win, q, q.IncludeHidden || q.HWND != 0)
	if err != nil {
		return Control{}, err
	}
	if len(cs) == 0 {
		return Control{}, fmt.Errorf("no control found in window %#x matching %s", win, q.String())
	}
	return cs[0], nil
}

// ControlInfo returns current details for a control handle.
func (e *Engine) ControlInfo(hwnd uintptr) (Control, error) {
	if !w32.IsWindow(hwnd) {
		return Control{}, fmt.Errorf("control %#x does not exist", hwnd)
	}
	cls := w32.ClassName(hwnd)
	info := Control{
		HWND:    hwnd,
		Text:    controlText(hwnd, cls),
		Class:   cls,
		Type:    ControlType(cls),
		ID:      w32.ControlID(hwnd),
		Visible: w32.IsWindowVisible(hwnd),
		Enabled: w32.IsWindowEnabled(hwnd),
		Parent:  w32.ParentWindow(hwnd),
	}
	if r, err := w32.GetWindowRect(hwnd); err == nil {
		info.Rect = rectFromW32(r)
	}
	return info, nil
}
