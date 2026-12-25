package mcp

import (
	"fmt"
	"os"
	"strings"

	"goui/internal/jobs"
)

// Where a queued tool call runs when the caller names no mode or resources
// (plan 13.9, decided 2026-12-22). Two lanes:
//
//   - foreground: anything that needs the foreground runs alone. That is real
//     input (foreground=true), activation (activate, pin, a window_state
//     activate), the commands docs/input-modes.md marks "brief" (UI
//     Automation on a Chromium window, which activates it for a moment), and a
//     remote command whose input mode may bring the session forward
//     (foreground or auto).
//   - background: everything else, up to backgroundLimit at once, and never
//     two on the same app, tab or window: a job locks app:<name>,
//     window:<hwnd> or a remote target, not the catch-all app:goui.
//
// Remote commands share session:remote with each other and hold their
// remote target alone (remote:sql, remote:edge/<profile>, ...). A
// remotedesktop tool that can move or close the session window, and
// goui_remote_update, which restarts the helper, hold session:remote alone.

// backgroundLimit is how many background jobs run at once (decision 2).
const backgroundLimit = 2

// placement is a queued tool call's lane and locks.
type placement struct {
	mode      jobs.Mode
	resources []jobs.Resource // held with the job's access
	shared    []jobs.Resource // always held shared
	// known is false for a tool no rule names: it falls back to app:goui, so
	// it serializes with every other such call.
	known bool
}

// sessionLock is the remote session every remote command shares. The MCP
// tools do not pick a session (the hub does), so there is one name.
const sessionLock jobs.Resource = "session:remote"

// briefTools need their app in front for a moment (docs/input-modes.md,
// "brief"): they run in the foreground lane, so two of them never race to
// put "the previous window" back.
var briefTools = map[string]bool{
	"goui_slack_channels":            true,
	"goui_slack_open_channel":        true,
	"goui_slack_read_channel":        true,
	"goui_slack_open_thread":         true,
	"goui_slack_read_thread":         true,
	"goui_slack_scroll_thread":       true,
	"goui_slack_search":              true,
	"goui_slack_open_search_result":  true,
	"goui_slack_open_message_window": true,
	"goui_slack_open_thread_window":  true,
	"goui_excel_open":                true,
	"goui_excel_select":              true,
	"goui_edge_navigate":             true,
	"goui_edge_activate_tab":         true,
	"goui_edge_answer_dialog":        true,
	"goui_edge_keep_download":        true,
	"goui_teams_search":              true,
	"goui_teams_clear_search":        true,
	"goui_windowsapp_open":           true,
	"goui_windowsapp_connect":        true,
}

// appPrefixes map a tool family to the app it locks.
var appPrefixes = []struct{ prefix, app string }{
	{"goui_slack_", "slack"},
	{"goui_teams_", "teams"},
	{"goui_onenote_", "onenote"},
	{"goui_excel_", "excel"},
	{"goui_word_", "word"},
	{"goui_storageexplorer_", "storageexplorer"},
	{"goui_windowsapp_", "windowsapp"},
	{"goui_remotedesktop_", "remotedesktop"},
	{"goui_edge_", "edge"},
	{"radar_", "radar"},
}

// lockFree tools read nothing that another job could change under them, and
// change nothing: without a window they lock nothing.
var lockFree = map[string]bool{
	"goui_windows":       true,
	"goui_find_window":   true,
	"goui_wait_window":   true,
	"goui_window_info":   true,
	"goui_controls":      true,
	"goui_screenshot":    true,
	"goui_status":        true,
	"goui_input_modes":   true,
	"goui_disk_received": true,
}

// windowTools act on the window they are given (background messages by
// default; foreground=true where the tool has it).
var windowTools = map[string]bool{
	"goui_click":        true,
	"goui_type":         true,
	"goui_key":          true,
	"goui_scroll":       true,
	"goui_set_text":     true,
	"goui_move_window":  true,
	"goui_window_state": true,
	"goui_activate":     true,
}

// remoteInputMode is the input mode the MCP remote tools run with: they pass
// no -input, so the goui remote child takes GOUI_REMOTE_INPUT (empty means
// background, rdpbridge.DefaultInputMode).
func remoteInputMode() string {
	return strings.ToLower(strings.TrimSpace(os.Getenv("GOUI_REMOTE_INPUT")))
}

// placeTool is where the tool name runs with arguments a, when the caller
// names neither mode nor resources. remoteInput is the remote tools' input
// mode (remoteInputMode).
func placeTool(name string, a args, remoteInput string) placement {
	window := func() []jobs.Resource {
		if h, ok := a["hwnd"]; ok && h != nil {
			return []jobs.Resource{jobs.Resource(fmt.Sprintf("window:%v", h))}
		}
		return nil
	}
	// Empty is the default, background. Foreground and auto may bring the
	// session forward (13.2); an unknown mode is refused by the child, and
	// waits in the foreground lane meanwhile.
	remoteMode := jobs.Foreground
	if remoteInput == "" || remoteInput == "background" {
		remoteMode = jobs.Background
	}

	// Remote commands, through the hub. goui_remote_keepalive only sets or
	// reads the hub's keep-alive (the hub sends the pings itself, in the
	// background), so it never waits for the session.
	if name == "goui_remote_keepalive" {
		return placement{mode: jobs.Background, resources: []jobs.Resource{"remote:keepalive"}, known: true}
	}
	if name == "goui_remote_update" {
		return placement{mode: remoteMode, resources: []jobs.Resource{sessionLock}, known: true}
	}
	if target, ok := strings.CutPrefix(name, "goui_remote_"); ok {
		if target == "edge" {
			if p := a.str("profile"); p != "" {
				target = "edge/" + p
			}
		}
		return placement{mode: remoteMode, resources: []jobs.Resource{jobs.Resource("remote:" + target)}, shared: []jobs.Resource{sessionLock}, known: true}
	}
	var triageTarget string
	switch name {
	case "adf_copy":
		triageTarget = "adf"
	case "dbx_run", "dbx_runs":
		triageTarget = "dbx"
	case "ssis_errors", "sql_dups":
		triageTarget = "sql"
	case "blob_show", "blob_leased", "fix_break_lease":
		triageTarget = "blob"
	}
	if name == "recover_theobald" {
		return placement{
			mode: remoteMode, resources: []jobs.Resource{"remote:adf", "remote:blob"},
			shared: []jobs.Resource{sessionLock}, known: true,
		}
	}
	if triageTarget != "" {
		return placement{mode: remoteMode, resources: []jobs.Resource{jobs.Resource("remote:" + triageTarget)}, shared: []jobs.Resource{sessionLock}, known: true}
	}
	if name == "radar_why" { // a live walk of a pipeline run through the helper (remote adf)
		return placement{mode: remoteMode, resources: []jobs.Resource{"remote:adf"}, shared: []jobs.Resource{sessionLock}, known: true}
	}

	// The lane.
	mode := jobs.Background
	switch {
	case briefTools[name], name == "goui_activate", name == "goui_pin":
		mode = jobs.Foreground
	case name == "goui_window_state" && strings.EqualFold(a.str("action"), "activate"):
		mode = jobs.Foreground
	case windowTools[name] && a.boolean("foreground"):
		mode = jobs.Foreground
	case strings.HasPrefix(name, "goui_teams_") &&
		a.str("input_mode") != "" && !strings.EqualFold(a.str("input_mode"), "background"):
		mode = jobs.Foreground
	}

	// The locks.
	res := window()
	switch {
	case name == "goui_pin" || name == "goui_unpin":
		res = append(res, "goui:pin")
	case name == "goui_cyberark_connect":
		res = append(res, "app:remotedesktop", "app:edge")
		if a.boolean("confirm") {
			res = append(res, sessionLock)
		}
	case name == "goui_remotedesktop_open" || name == "goui_remotedesktop_connect" ||
		((name == "goui_remotedesktop_open_rdp" || name == "goui_remotedesktop_close_vm") && a.boolean("confirm")):
		// They can restore, move or replace the session window.
		res = append(res, "app:remotedesktop", sessionLock)
	case len(res) > 0:
	default:
		for _, p := range appPrefixes {
			if strings.HasPrefix(name, p.prefix) {
				res = []jobs.Resource{jobs.Resource("app:" + p.app)}
				break
			}
		}
	}
	if len(res) == 0 && name == "goui_app_link" {
		res = []jobs.Resource{"app:applink"}
	}
	known := len(res) > 0 || lockFree[name] || windowTools[name]
	if len(res) == 0 && !lockFree[name] {
		// A window tool without a window, or a tool no rule names: the old safe
		// default, so such calls serialize instead of racing.
		res = []jobs.Resource{"app:goui"}
	}
	return placement{mode: mode, resources: res, known: known}
}
