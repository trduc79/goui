package mcp

import (
	"reflect"
	"strings"
	"testing"

	"goui/internal/jobs"
)

func TestPlaceTool(t *testing.T) {
	fg, bg := jobs.Foreground, jobs.Background
	for _, c := range []struct {
		name   string
		args   args
		input  string // GOUI_REMOTE_INPUT
		mode   jobs.Mode
		res    []jobs.Resource
		shared []jobs.Resource
	}{
		// Background messages to a window lock that window.
		{"goui_click", args{"hwnd": "0x10"}, "", bg, []jobs.Resource{"window:0x10"}, nil},
		{"goui_click", args{"hwnd": "0x10", "foreground": true}, "", fg, []jobs.Resource{"window:0x10"}, nil},
		{"goui_type", args{}, "", bg, []jobs.Resource{"app:goui"}, nil}, // no window: the safe default
		{"goui_window_state", args{"hwnd": 7.0, "action": "minimize"}, "", bg, []jobs.Resource{"window:7"}, nil},
		{"goui_window_state", args{"hwnd": 7.0, "action": "activate"}, "", fg, []jobs.Resource{"window:7"}, nil},
		{"goui_activate", args{"hwnd": 7.0}, "", fg, []jobs.Resource{"window:7"}, nil},
		{"goui_pin", args{"hwnd": 7.0}, "", fg, []jobs.Resource{"window:7", "goui:pin"}, nil},
		{"goui_unpin", args{}, "", bg, []jobs.Resource{"goui:pin"}, nil},
		// App tools lock their app, or the window they are given.
		{"goui_teams_read_chat", args{}, "", bg, []jobs.Resource{"app:teams"}, nil},
		{"goui_teams_read_chat", args{"hwnd": 9.0}, "", bg, []jobs.Resource{"window:9"}, nil},
		{"goui_teams_search", args{}, "", fg, []jobs.Resource{"app:teams"}, nil},
		{"goui_teams_clear_search", args{}, "", fg, []jobs.Resource{"app:teams"}, nil},
		{"goui_teams_read_team", args{}, "", bg, []jobs.Resource{"app:teams"}, nil},
		{"goui_teams_read_team", args{"input_mode": "auto"}, "", fg, []jobs.Resource{"app:teams"}, nil},
		{"goui_teams_write_team", args{}, "", bg, []jobs.Resource{"app:teams"}, nil},
		{"goui_slack_status", args{}, "", bg, []jobs.Resource{"app:slack"}, nil},
		{"goui_storageexplorer_blobs", args{}, "", bg, []jobs.Resource{"app:storageexplorer"}, nil},
		{"radar_today", args{}, "", bg, []jobs.Resource{"app:radar"}, nil},
		// Brief: the app comes forward for a moment.
		{"goui_slack_read_channel", args{}, "", fg, []jobs.Resource{"app:slack"}, nil},
		{"goui_edge_navigate", args{"hwnd": 3.0}, "", fg, []jobs.Resource{"window:3"}, nil},
		{"goui_edge_keep_download", args{"hwnd": 3.0}, "", fg, []jobs.Resource{"window:3"}, nil},
		{"goui_windowsapp_connect", args{}, "", fg, []jobs.Resource{"app:windowsapp"}, nil},
		// Reads that touch nothing lock nothing.
		{"goui_windows", args{}, "", bg, nil, nil},
		{"goui_screenshot", args{}, "", bg, nil, nil},
		{"goui_screenshot", args{"hwnd": 5.0}, "", bg, []jobs.Resource{"window:5"}, nil},
		// Remote commands: the lane follows the input mode (empty is the
		// default, background); the session is shared.
		{"goui_remote_sql", args{}, "", bg, []jobs.Resource{"remote:sql"}, []jobs.Resource{"session:remote"}},
		{"goui_remote_sql", args{}, "foreground", fg, []jobs.Resource{"remote:sql"}, []jobs.Resource{"session:remote"}},
		{"goui_remote_sql", args{}, "auto", fg, []jobs.Resource{"remote:sql"}, []jobs.Resource{"session:remote"}},
		{"goui_remote_sql", args{}, "sideways", fg, []jobs.Resource{"remote:sql"}, []jobs.Resource{"session:remote"}},
		{"goui_remote_update", args{}, "", bg, []jobs.Resource{"session:remote"}, nil},
		{"goui_remote_sql", args{}, "background", bg, []jobs.Resource{"remote:sql"}, []jobs.Resource{"session:remote"}},
		{"goui_remote_edge", args{"profile": "work"}, "background", bg, []jobs.Resource{"remote:edge/work"}, []jobs.Resource{"session:remote"}},
		{"radar_why", args{}, "background", bg, []jobs.Resource{"remote:adf"}, []jobs.Resource{"session:remote"}},
		{"adf_copy", args{}, "background", bg, []jobs.Resource{"remote:adf"}, []jobs.Resource{"session:remote"}},
		{"ssis_errors", args{}, "background", bg, []jobs.Resource{"remote:sql"}, []jobs.Resource{"session:remote"}},
		{"fix_break_lease", args{}, "background", bg, []jobs.Resource{"remote:blob"}, []jobs.Resource{"session:remote"}},
		{"goui_remote_update", args{}, "background", bg, []jobs.Resource{"session:remote"}, nil},
		// The keep-alive tool only talks to the hub: background whatever the
		// input mode, and it does not wait for the session.
		{"goui_remote_keepalive", args{"action": "on"}, "", bg, []jobs.Resource{"remote:keepalive"}, nil},
		{"goui_remote_keepalive", args{"action": "on"}, "foreground", bg, []jobs.Resource{"remote:keepalive"}, nil},
		// The session window itself.
		{"goui_remotedesktop_connect", args{}, "", bg, []jobs.Resource{"app:remotedesktop", "session:remote"}, nil},
		{"goui_remotedesktop_open_rdp", args{"confirm": true}, "", bg, []jobs.Resource{"app:remotedesktop", "session:remote"}, nil},
		{"goui_remotedesktop_close_vm", args{"confirm": true}, "", bg, []jobs.Resource{"app:remotedesktop", "session:remote"}, nil},
		{"goui_cyberark_connect", args{"confirm": true}, "", bg, []jobs.Resource{"app:remotedesktop", "app:edge", "session:remote"}, nil},
		{"goui_cyberark_connect", args{}, "", bg, []jobs.Resource{"app:remotedesktop", "app:edge"}, nil},
		{"goui_remotedesktop_status", args{}, "", bg, []jobs.Resource{"app:remotedesktop"}, nil},
	} {
		p := placeTool(c.name, c.args, c.input)
		if p.mode != c.mode || !reflect.DeepEqual(p.resources, c.res) || !reflect.DeepEqual(p.shared, c.shared) {
			t.Errorf("placeTool(%s, %v, input %q) = %v %v shared %v, want %v %v shared %v",
				c.name, c.args, c.input, p.mode, p.resources, p.shared, c.mode, c.res, c.shared)
		}
	}
}

// TestEveryToolIsPlaced: a new tool must be given a lane and locks on purpose,
// not fall back to app:goui unnoticed.
func TestEveryToolIsPlaced(t *testing.T) {
	ts := tools(nil)
	if len(ts) < 90 {
		t.Fatalf("only %d tools listed", len(ts))
	}
	for _, tl := range ts {
		if strings.HasPrefix(tl.Name, "goui_queue_") {
			continue
		}
		if p := placeTool(tl.Name, args{}, ""); !p.known {
			t.Errorf("%s has no placement rule (lanes.go): give it a lane and locks", tl.Name)
		}
	}
}

func TestSubmitTakesThePlacement(t *testing.T) {
	t.Setenv("GOUI_REMOTE_INPUT", "background")
	q := newQueueState(map[string]tool{
		"goui_remote_ps":          {Name: "goui_remote_ps", run: func(args) (any, error) { return nil, nil }},
		"goui_slack_read_channel": {Name: "goui_slack_read_channel", run: func(args) (any, error) { return nil, nil }},
	}, backgroundLimit)
	defer q.shutdown()

	spec, err := q.submitArgs(args{"tool": "goui_remote_ps"})
	if err != nil {
		t.Fatal(err)
	}
	if spec.Mode != jobs.Background || !reflect.DeepEqual(spec.Resources, []jobs.Resource{"remote:ps"}) || !reflect.DeepEqual(spec.Shared, []jobs.Resource{"session:remote"}) {
		t.Errorf("remote ps: %v %v shared %v", spec.Mode, spec.Resources, spec.Shared)
	}
	// The caller's mode and resources win; its resources replace the shared ones too.
	spec, err = q.submitArgs(args{"tool": "goui_slack_read_channel", "mode": "background", "resources": []any{"window:0x1"}})
	if err != nil {
		t.Fatal(err)
	}
	if spec.Mode != jobs.Background || !reflect.DeepEqual(spec.Resources, []jobs.Resource{"window:0x1"}) || spec.Shared != nil {
		t.Errorf("caller's choice: %v %v shared %v", spec.Mode, spec.Resources, spec.Shared)
	}
	spec, _ = q.submitArgs(args{"tool": "goui_slack_read_channel"})
	if spec.Mode != jobs.Foreground {
		t.Errorf("a brief Slack read should run in the foreground lane, got %v", spec.Mode)
	}
}
