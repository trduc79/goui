//go:build !windows

package main

import (
	"errors"

	"goui/internal/portal"
)

// The hub only runs on Windows; the portal is still useful elsewhere for jobs,
// plugins and performance records, so these are stubs.

func hubState() string { return "hub is only available on Windows" }

func hubLogLines(int) ([]string, error) {
	return nil, errors.New("the hub log is only available on Windows")
}

func portalControl(string) (any, error) {
	return nil, errors.New("hub control is only available on Windows")
}

func portalSessions() []portal.Session {
	return []portal.Session{{Kind: "hub", Title: "hub", State: "unavailable", Detail: "hub control is only available on Windows"}}
}
