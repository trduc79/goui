//go:build windows

package main

import (
	"fmt"

	"goui/internal/inputmode"
)

// cmdModes prints which commands of which apps need the app in the foreground
// and which stay in the background.
func cmdModes(args []string) error {
	fs := newFlagSet("modes")
	asJSON := fs.Bool("json", false, "print JSON")
	app := fs.String("app", "", "only this app (teams, slack, onenote, storageexplorer, ...)")
	md := fs.Bool("markdown", false, "print a Markdown table (the one in docs/input-modes.md)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	filter := *app
	entries := inputmode.ForApp(filter)
	if len(entries) == 0 {
		return fmt.Errorf("no app matches %q (apps: %v)", filter, inputmode.Apps())
	}
	switch {
	case *asJSON:
		return printJSON(entries)
	case *md:
		fmt.Print(inputmode.Markdown(entries))
	default:
		fmt.Print(inputmode.Text(entries))
	}
	return nil
}
