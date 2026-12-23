package main

import (
	"os"
	"strings"
	"testing"
)

// Every command that has code behind it must be reachable from the command
// line: run() answers "unknown command" or "unknown remote subcommand" only
// for names nobody registered. The calls below stop at their usage check, so
// nothing starts a server or touches the remote session.
func TestCommandsAreDispatched(t *testing.T) {
	for _, args := range [][]string{
		{"radar"},
		{"remote", "dbx"},
		{"remote", "blob"},
		{"remote", "radar"},
		{"remote", "fix"},
		{"remote", "adf"},
		{"remote", "recipe"},
	} {
		old := os.Args
		os.Args = append([]string{"goui"}, args...)
		err := run()
		os.Args = old
		if err != nil && strings.Contains(err.Error(), "unknown") {
			t.Errorf("goui %s: %v", strings.Join(args, " "), err)
		}
	}
}
