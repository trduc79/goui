package automation

import (
	"strings"
)

func hasWildcard(s string) bool {
	return strings.ContainsAny(s, "*?")
}

// globMatch matches s against a case-insensitive pattern supporting * and ?.
func globMatch(pattern, s string) bool {
	p := []rune(strings.ToLower(pattern))
	t := []rune(strings.ToLower(s))
	pi, ti := 0, 0
	star, match := -1, 0
	for ti < len(t) {
		if pi < len(p) && (p[pi] == '?' || p[pi] == t[ti]) {
			pi++
			ti++
		} else if pi < len(p) && p[pi] == '*' {
			star = pi
			match = ti
			pi++
		} else if star != -1 {
			pi = star + 1
			match++
			ti = match
		} else {
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}

func textMatch(pattern, value string, exact bool) bool {
	if pattern == "" {
		return true
	}
	if hasWildcard(pattern) {
		return globMatch(pattern, value)
	}
	lp, lv := strings.ToLower(pattern), strings.ToLower(value)
	if exact {
		return lp == lv
	}
	return strings.Contains(lv, lp)
}

func classMatch(pattern, class string) bool {
	if pattern == "" {
		return true
	}
	if hasWildcard(pattern) {
		return globMatch(pattern, class)
	}
	return strings.EqualFold(pattern, class)
}

func exeMatch(pattern, exe string) bool {
	if pattern == "" {
		return true
	}
	p := strings.ToLower(strings.TrimSpace(pattern))
	if i := strings.LastIndexAny(p, `\/`); i >= 0 {
		p = p[i+1:]
	}
	if hasWildcard(p) {
		return globMatch(p, exe) || globMatch(p+".exe", exe)
	}
	if !strings.HasSuffix(p, ".exe") {
		return exe == p+".exe"
	}
	return exe == p
}

func matchWindow(w Window, q WindowQuery) bool {
	if q.HWND != 0 && w.HWND != q.HWND {
		return false
	}
	if q.PID != 0 && w.PID != q.PID {
		return false
	}
	if q.Title != "" && !textMatch(q.Title, w.Title, q.ExactTitle) {
		return false
	}
	if q.Class != "" && !classMatch(q.Class, w.Class) {
		return false
	}
	if q.Exe != "" && !exeMatch(q.Exe, w.Exe) {
		return false
	}
	return true
}

func matchControl(c Control, q ControlQuery) bool {
	if q.HWND != 0 {
		if c.HWND != q.HWND {
			return false
		}
	}
	if q.HasID && c.ID != q.ID {
		return false
	}
	if q.Text != "" {
		text := c.Text
		// Button/static captions often contain accelerator markers (&File).
		plain := strings.ReplaceAll(text, "&", "")
		if hasWildcard(q.Text) {
			if !globMatch(q.Text, text) && !globMatch(q.Text, plain) {
				return false
			}
		} else {
			lq := strings.ToLower(q.Text)
			if q.ExactText {
				if strings.ToLower(text) != lq && strings.ToLower(plain) != lq {
					return false
				}
			} else if !strings.Contains(strings.ToLower(text), lq) && !strings.Contains(strings.ToLower(plain), lq) {
				return false
			}
		}
	}
	if q.Class != "" && !classMatch(q.Class, c.Class) {
		return false
	}
	if q.Type != "" && !strings.EqualFold(q.Type, c.Type) {
		return false
	}
	return true
}
