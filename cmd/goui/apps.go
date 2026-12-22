package main

import (
	"sort"

	"goui/internal/appsnap"
	"goui/internal/excel"
	"goui/internal/onenote"
	"goui/internal/slack"
	"goui/internal/storageexplorer"
	"goui/internal/teams"
	"goui/internal/word"
)

// remoteApps is the set of apps the in-session helper will snapshot. Each entry
// only has to find the app's window; appsnap does the rest. To support a new
// app, add one line here with that app package's FindWindow.
var remoteApps = map[string]appsnap.Finder{
	"teams":           teams.FindWindow,
	"slack":           slack.FindWindow,
	"onenote":         onenote.FindWindow,
	"excel":           excel.FindWindow,
	"word":            word.FindWindow,
	"storageexplorer": storageexplorer.FindWindow,
}

// remoteAppNames lists the supported apps in a stable order.
func remoteAppNames() []string {
	names := make([]string, 0, len(remoteApps))
	for n := range remoteApps {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
