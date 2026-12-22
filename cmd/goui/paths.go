package main

import (
	"os"
	"regexp"
	"strings"
)

// shortPath keeps a user's name out of the output (AGENTS.md): the environment
// variable form for the app folders, ~ for the rest of the profile.
func shortPath(p string) string {
	low := strings.ToLower(p)
	for _, ev := range []struct{ env, show string }{
		{"LOCALAPPDATA", "%LOCALAPPDATA%"}, {"APPDATA", "%APPDATA%"}, {"TEMP", "%TEMP%"},
	} {
		if v := os.Getenv(ev.env); v != "" && strings.HasPrefix(low, strings.ToLower(v)) {
			return ev.show + p[len(v):]
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(low, strings.ToLower(home)) {
		return "~" + p[len(home):]
	}
	return p
}

// profilePrefix is a Windows profile folder at the start of a path: X:\Users\<name>.
var profilePrefix = regexp.MustCompile(`(?i)^[a-z]:\\users\\[^\\]+`)

// remotePath is shortPath for a path from the other machine (the helper's),
// whose profile this one does not know: its X:\Users\<name> becomes ~.
func remotePath(p string) string {
	if s := shortPath(p); s != p {
		return s
	}
	return profilePrefix.ReplaceAllLiteralString(p, "~")
}
