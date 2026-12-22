package main

import (
	"os"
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
