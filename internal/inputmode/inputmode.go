// Package inputmode records, for every app goui supports, which commands keep
// the user's foreground window alone and which need the app in front. It feeds
// `goui modes`, the goui_input_modes MCP tool and docs/input-modes.md, so a
// caller can decide before running a command.
package inputmode

import (
	"fmt"
	"sort"
	"strings"
)

// Mode says what a command does to the window focus.
type Mode string

const (
	// Background: the app never comes to the front and takes no keyboard focus.
	Background Mode = "background"
	// Brief: the app is read or driven through UI Automation, and Chromium-based
	// apps briefly activate their window when a pattern is invoked; goui puts the
	// previous window back (a flash of a few hundred milliseconds).
	Brief Mode = "brief"
	// Foreground: the app is brought to the front and real keyboard or mouse input
	// is sent, so nothing else may use the keyboard or mouse meanwhile.
	Foreground Mode = "foreground"
)

// Evidence says how the mode is known.
type Evidence string

const (
	// Measured: the foreground window was sampled every 10 ms while the command
	// ran on a real app, with another window in front.
	Measured Evidence = "measured"
	// Code: read from the implementation; not measured on a live app.
	Code Evidence = "code"
)

// Entry is one command (or group of commands) of one app.
type Entry struct {
	App      string   `json:"app"`
	Commands string   `json:"commands"`
	Mode     Mode     `json:"mode"`
	How      string   `json:"how"`
	Evidence Evidence `json:"evidence"`
}

// Table is the complete list. Keep it in step with the code: a command that
// starts to need the foreground, or stops needing it, changes here too.
var Table = []Entry{
	{"teams", "status, chats, read, scroll, snapshot, windows", Background, "UI Automation reads and scroll-into-view; no input is sent", Measured},
	{"teams", "open", Brief, "UI Automation selection of a chat row activates Teams for about 0.4 s; the previous window is put back at once and the previous chat afterwards", Measured},
	{"teams", "teams, channels, read-team, find-team", Background, "strict default uses posted WebView input and UI Automation reads; pass -team-input-mode auto for foreground fallback or foreground to force real clicks", Code},
	{"teams", "search, clear-search", Background, "default -search-mode auto: a posted click focuses the search box (verified through UI Automation before anything is typed), the query is posted as characters and Enter as a key; the results tab and Clear query/Back are posted clicks. Falls back to the foreground way only in auto mode when this fails; -search-mode background never falls back, -search-mode foreground forces real keystrokes (Ctrl+E, text, Enter), which need Teams in front", Measured},
	{"teams", "write-team, email-team, create-team", Background, "strict stealth is the default; a confirmation is required to mutate, and -team-input-mode auto or foreground explicitly permits foreground fallback", Code},

	{"slack", "status, threads, clear-search, windows", Background, "UI Automation reads", Measured},
	{"slack", "channels", Brief, "expands sidebar sections through UI Automation; Slack activates for about a tenth of a second and the previous window is put back", Measured},
	{"slack", "open, read, open-thread, read-thread, scroll-thread, search, open-result, open-*-window", Brief, "UI Automation Invoke/Select/SetValue on an Electron window", Code},

	{"onenote", "status, read", Background, "UI Automation reads", Measured},
	{"onenote", "open, write", Background, "UI Automation selection and SetValue; write needs confirmation by the caller", Code},

	{"excel (native)", "status, sheets, read, snapshot", Background, "UI Automation reads; Excel may be minimized and is restored without activation", Code},
	{"excel (native)", "open sheet, select cell", Brief, "UI Automation SelectionItem on a tab or cell activates Excel for a few tens of milliseconds; the previous window is put back", Measured},
	{"excel (web, edge plugin)", "read, act", Background, "Chrome DevTools Protocol over loopback: no desktop focus or input is used", Code},
	{"excel (web, edge plugin)", "open", Brief, "brings the Excel tab to the front inside Edge", Code},

	{"word (native)", "status, read, snapshot", Background, "UI Automation TextPattern reads; Word may be minimized and is restored without activation", Code},
	{"word (web, edge plugin)", "read, act", Background, "Chrome DevTools Protocol over loopback: no desktop focus or input is used", Code},
	{"word (web, edge plugin)", "open", Brief, "brings the Word tab to the front inside Edge", Code},

	{"storageexplorer", "status, nodes, properties, blobs, select, open-container", Background, "UI Automation", Code},
	{"storageexplorer", "navigate, tree, filter, sort, break-lease", Background, "posted mouse clicks, characters and keys to the window", Code},

	{"windowsapp", "status, devices", Background, "UI Automation reads", Code},
	{"windowsapp", "open, connect", Brief, "UI Automation Invoke on buttons and menu items", Code},

	{"edge", "windows", Background, "enumerates top-level windows; never restores or activates", Code},
	{"edge", "status, tabs, dialog, downloads", Background, "UI Automation reads", Code},
	{"edge", "navigate, activate-tab, answer-dialog, keep-download", Brief, "UI Automation patterns and posted input to the Edge window", Code},

	{"remotedesktop", "status, recent, open, connect", Background, "Win32 messages (CB_*, WM_SETTEXT, BM_CLICK); the window is restored without activation", Code},

	{"act (any app, goui remote act)", "invoke, select, toggle, expand, setvalue", Brief, "UI Automation patterns; Chromium apps may activate briefly", Code},
	{"act (any app, goui remote act)", "click, type, text, key without a modifier", Background, "posted to the app's web view (Chromium widget) when it has one: Teams, Slack, Storage Explorer and other Electron/WebView2 apps. The result reports mode=background", Measured},
	{"act (any app, goui remote act)", "click, type, text, key without a modifier, in an app with no web view", Foreground, "the window is brought to the front and real input is sent", Code},
	{"act (any app, goui remote act)", "key with a modifier (Ctrl+2, Alt+F4)", Foreground, "modifier state is read from the real keyboard, so it cannot be posted", Code},
	{"act (any app, goui remote act)", "any of the above with -foreground", Foreground, "forces the old behaviour: bring to front, real input", Code},

	{"goui CLI / MCP (windows and controls)", "click, type, key, scroll, settext", Background, "posted messages (WM_*) to the window or control; this is the default", Code},
	{"goui CLI / MCP (windows and controls)", "the same with --foreground / foreground=true, activate, pin", Foreground, "serialized foreground queue and real SendInput", Code},

	{"edge plugin (edgeai through the helper)", "tabs, text, query, snapshot, teams/slack/mail/powerbi reads, click, type, press, scroll, goto", Background, "Chrome DevTools Protocol over loopback: no desktop focus or input is used", Code},
	{"edge plugin (edgeai through the helper)", "select, open", Brief, "bring a tab to the front inside Edge, which may raise the Edge window", Code},

	{"remote host (goui remote ...)", "every command, -input foreground (GOUI_REMOTE_INPUT=foreground)", Foreground, "the host brings the Remote Desktop window forward and types with real keystrokes, so the keyboard must be unused while a command runs (typing stops if the billboard code turns red; Insert x5 stops it)", Code},
	{"remote host (goui remote ...)", "every command, -input background (the default)", Background, "key messages are posted to the session's input window with the focus technique while it stays behind, and the billboard is read with PrintWindow. In mstsc the session was in front in 0 of 238 samples over 26 s. A line waits while a modifier is held, or while the session is in front and the keyboard or mouse was used in the last 2 s", Measured},
	{"remote host (goui remote ...)", "every command, -input auto", Foreground, "background when the helper's idle code echoes a probe line and a technique delivers it; otherwise the connect brings the session forward and types the foreground way, before anything else is typed. Counted as foreground because it can be", Code},
	{"remote host (goui remote ...)", "keepalive (the hub's pings while goui is quiet)", Background, "always background input, whatever -input says; it types only while the billboard is seen focused, and waits while this PC is locked or while the session is in front and in use", Code},
	{"remote host (goui remote ...)", "paste", Foreground, "types the clipboard into the foreground remote session", Code},
}

// ForApp returns the entries whose app contains filter (case-insensitive); an
// empty filter returns everything.
func ForApp(filter string) []Entry {
	filter = strings.ToLower(strings.TrimSpace(filter))
	var out []Entry
	for _, e := range Table {
		if filter == "" || strings.Contains(strings.ToLower(e.App), filter) {
			out = append(out, e)
		}
	}
	return out
}

// Apps lists the distinct app names, sorted.
func Apps() []string {
	seen := map[string]bool{}
	var apps []string
	for _, e := range Table {
		if !seen[e.App] {
			seen[e.App] = true
			apps = append(apps, e.App)
		}
	}
	sort.Strings(apps)
	return apps
}

// Text renders entries as a plain table for the terminal.
func Text(entries []Entry) string {
	var b strings.Builder
	last := ""
	for _, e := range entries {
		if e.App != last {
			if last != "" {
				b.WriteString("\n")
			}
			fmt.Fprintf(&b, "%s\n", e.App)
			last = e.App
		}
		fmt.Fprintf(&b, "  %-10s %s [%s]\n      %s\n", e.Mode, e.Commands, e.Evidence, e.How)
	}
	return b.String()
}

// Markdown renders entries as the table used in docs/input-modes.md.
func Markdown(entries []Entry) string {
	var b strings.Builder
	b.WriteString("| App | Commands | Mode | How | Known by |\n|---|---|---|---|---|\n")
	for _, e := range entries {
		fmt.Fprintf(&b, "| %s | %s | **%s** | %s | %s |\n", e.App, e.Commands, e.Mode, strings.ReplaceAll(e.How, "|", "/"), e.Evidence)
	}
	return b.String()
}
