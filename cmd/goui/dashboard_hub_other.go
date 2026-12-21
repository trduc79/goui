//go:build !windows

package main

import "errors"

// The hub only runs on Windows; the portal is still useful elsewhere for jobs,
// plugins and performance records, so these are stubs.

func hubState() string { return "hub is only available on Windows" }

func hubLogLines(int) ([]string, error) {
	return nil, errors.New("the hub log is only available on Windows")
}

func portalControl(string) (any, error) {
	return nil, errors.New("hub control is only available on Windows")
}
