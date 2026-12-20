package remotedesktop

import (
	"errors"
	"strings"
)

// mainTitle is the caption of the Remote Desktop Connection dialog. Session
// windows use "<host> - Remote Desktop Connection" instead.
const mainTitle = "Remote Desktop Connection"

const sessionSuffix = " - " + mainTitle

var errComputerRequired = errors.New("computer name is required")

// validateComputer rejects names that cannot be typed into the Computer box.
func validateComputer(name string) (string, error) {
	n := strings.TrimSpace(name)
	if n == "" {
		return "", errComputerRequired
	}
	if strings.ContainsAny(n, "\r\n\x00") {
		return "", errors.New("computer name must be a single line")
	}
	if len(n) > 253 {
		return "", errors.New("computer name is too long")
	}
	return n, nil
}

// sessionHost returns the host of a session window title such as
// "desk.example.com - Remote Desktop Connection". ok is false for the placeholder
// title with no host, and for any title that is not a session title.
func sessionHost(title string) (host string, ok bool) {
	t := strings.TrimSpace(title)
	if !strings.HasSuffix(t, sessionSuffix) {
		return "", false
	}
	host = strings.TrimSpace(strings.TrimSuffix(t, sessionSuffix))
	if host == "" {
		return "", false
	}
	return host, true
}

// cleanText removes Win32 accelerator markers ("&Connect" -> "Connect") and
// trims whitespace. A doubled "&&" is a literal ampersand.
func cleanText(s string) string {
	const amp = "\x00"
	s = strings.ReplaceAll(s, "&&", amp)
	s = strings.ReplaceAll(s, "&", "")
	s = strings.ReplaceAll(s, amp, "&")
	return strings.TrimSpace(s)
}

// sameComputer reports whether the text in the Computer box is the computer
// that was requested, ignoring case and surrounding whitespace.
func sameComputer(shown, want string) bool {
	return strings.EqualFold(strings.TrimSpace(shown), strings.TrimSpace(want))
}

// promptText joins the static texts of a dialog, dropping empty and
// over-long entries and duplicates, capped at maxParts entries.
func promptText(parts []string, maxParts int) string {
	var out []string
	seen := map[string]bool{}
	for _, p := range parts {
		t := cleanText(p)
		if t == "" || len(t) > 300 || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
		if len(out) >= maxParts {
			break
		}
	}
	return strings.Join(out, " ")
}

// addUnique appends s to list unless it is already present or empty.
func addUnique(list []string, s string) []string {
	if s == "" {
		return list
	}
	for _, v := range list {
		if v == s {
			return list
		}
	}
	return append(list, s)
}
