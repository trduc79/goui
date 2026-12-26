package remotedesktop

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// mainTitle is the caption of the Remote Desktop Connection dialog. Session
// windows use "<host> - Remote Desktop Connection" instead.
const mainTitle = "Remote Desktop Connection"

const sessionSuffix = " - " + mainTitle

var errComputerRequired = errors.New("computer name is required")

func resolveRDPFile(ref string) (string, string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", "", errors.New("RDP file is required")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	switch {
	case ref == "~":
		ref = home
	case strings.HasPrefix(ref, `~\`), strings.HasPrefix(ref, "~/"):
		ref = filepath.Join(home, ref[2:])
	case strings.HasPrefix(ref, "%"):
		for _, key := range []string{"EDGEAI_DOWNLOAD_DIR", "GOUI_EDGE_DOWNLOAD_DIR"} {
			prefix := "%" + key + "%"
			if !strings.HasPrefix(strings.ToUpper(ref), prefix) {
				continue
			}
			root := strings.TrimSpace(os.Getenv(key))
			if root == "" {
				return "", "", fmt.Errorf("%s is not set", prefix)
			}
			ref = filepath.Join(root, ref[len(prefix):])
			break
		}
	}
	abs, err := filepath.Abs(ref)
	if err != nil {
		return "", "", err
	}
	if !strings.EqualFold(filepath.Ext(abs), ".rdp") {
		return "", "", errors.New("Remote Desktop file must have an .rdp extension")
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", "", errors.New("RDP file does not exist or cannot be read")
	}
	if info.IsDir() || info.Size() == 0 {
		return "", "", errors.New("RDP file must be a nonempty file")
	}
	display := ref
	if rel, err := filepath.Rel(home, abs); err == nil && rel != "." && rel != ".." &&
		!strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		display = filepath.Join("~", rel)
	}
	return abs, display, nil
}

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

func sessionMatchesVM(title, vm string) bool {
	vm = strings.TrimSpace(vm)
	host, ok := sessionHost(title)
	if !ok || vm == "" {
		return false
	}
	return strings.EqualFold(host, vm) ||
		strings.HasPrefix(strings.ToLower(host), strings.ToLower(vm)+",") ||
		strings.HasPrefix(strings.ToLower(host), strings.ToLower(vm)+" ")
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

func promptState(title, text string) string {
	s := strings.ToLower(title + " " + text)
	switch {
	case strings.Contains(s, "session has ended"), strings.Contains(s, "session was disconnected"):
		return "expired"
	case strings.Contains(s, "locked"), strings.Contains(s, "unlock"):
		return "locked"
	case strings.Contains(s, "disconnected"), strings.Contains(s, "connection has been lost"),
		strings.Contains(s, "remote desktop services session"):
		return "disconnected"
	case strings.Contains(s, "credentials"), strings.Contains(s, "password"),
		strings.Contains(s, "authenticate"), strings.Contains(s, "identity"):
		return "verification"
	default:
		return "blocked"
	}
}

func isRDPCertificateWarning(title, text string) bool {
	s := strings.ToLower(title + " " + text)
	return (strings.Contains(s, "identity of the remote computer cannot be verified") ||
		strings.Contains(s, "certificate errors")) &&
		strings.Contains(s, "do you want to connect")
}

func isRDPConnectionProgress(text string) bool {
	s := strings.ToLower(text)
	return strings.Contains(s, "connecting to:") &&
		(strings.Contains(s, "configuring remote session") ||
			strings.Contains(s, "securing remote connection"))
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
