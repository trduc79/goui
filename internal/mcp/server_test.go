package mcp

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"goui/internal/automation"
)

func decodeResponses(t *testing.T, out []byte) []map[string]any {
	t.Helper()
	var res []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("invalid JSON response %q: %v", line, err)
		}
		res = append(res, m)
	}
	return res
}

func TestServeProtocol(t *testing.T) {
	e := automation.NewEngine()
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"no/such/method"}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"goui_no_such_tool","arguments":{}}}`,
		`not valid json`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := Serve(e, strings.NewReader(in), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	res := decodeResponses(t, out.Bytes())
	if len(res) != 6 {
		t.Fatalf("got %d responses, want 6 (notification must not get one):\n%s", len(res), out.String())
	}

	init := res[0]
	result, ok := init["result"].(map[string]any)
	if !ok {
		t.Fatalf("initialize missing result: %v", init)
	}
	if result["protocolVersion"] != "2025-06-18" {
		t.Errorf("protocolVersion = %v", result["protocolVersion"])
	}
	if si, _ := result["serverInfo"].(map[string]any); si == nil || si["name"] != "goui" {
		t.Errorf("serverInfo = %v", result["serverInfo"])
	}
	if _, ok := result["capabilities"].(map[string]any)["tools"]; !ok {
		t.Errorf("tools capability missing: %v", result["capabilities"])
	}

	if _, ok := res[1]["result"]; !ok {
		t.Errorf("ping should return a result: %v", res[1])
	}

	tools, _ := res[2]["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 132 {
		t.Errorf("got %d tools, want 132", len(tools))
	}
	names := map[string]bool{}
	for _, tv := range tools {
		tm := tv.(map[string]any)
		names[tm["name"].(string)] = true
		if _, ok := tm["inputSchema"].(map[string]any); !ok {
			t.Errorf("tool %v missing inputSchema", tm["name"])
		}
	}
	for _, want := range []string{"goui_windows", "goui_find_window", "goui_controls", "goui_screenshot", "goui_click", "goui_type", "goui_key", "goui_set_text", "goui_pin", "goui_unpin", "goui_status", "goui_wait_window", "goui_edge_downloads", "goui_edge_keep_download", "goui_remotedesktop_connect",
		"goui_cyberark_connect", "goui_remotedesktop_open_rdp", "goui_remotedesktop_close_vm", "goui_teams_list_teams", "goui_teams_read_team", "goui_teams_find_team", "goui_teams_write_team", "goui_teams_email_team", "goui_teams_create_team", "goui_teams_search", "goui_teams_clear_search", "goui_teams_snapshot", "goui_app_link", "goui_remote_edge", "goui_remote_adf", "goui_remote_az", "goui_remote_sql", "goui_remote_ps", "goui_remote_cmd", "goui_remote_job", "goui_remote_ctx", "goui_remote_disk", "goui_disk_received", "goui_remote_update", "radar_probe_test", "recover_theobald"} {
		if !names[want] {
			t.Errorf("missing tool %s", want)
		}
	}
	for _, want := range []string{"goui_slack_status", "goui_slack_channels", "goui_slack_open_channel", "goui_slack_read_channel", "goui_slack_threads", "goui_slack_open_thread", "goui_slack_read_thread", "goui_slack_scroll_thread", "goui_slack_search", "goui_slack_open_search_result", "goui_slack_clear_search"} {
		if !names[want] {
			t.Errorf("missing Slack tool %s", want)
		}
	}
	for _, want := range []string{"goui_slack_open_thread_window", "goui_slack_open_message_window"} {
		if !names[want] {
			t.Errorf("missing Slack window tool %s", want)
		}
	}
	for _, want := range []string{"goui_onenote_status", "goui_onenote_open", "goui_onenote_read", "goui_onenote_write"} {
		if !names[want] {
			t.Errorf("missing OneNote tool %s", want)
		}
	}
	for _, want := range []string{"goui_excel_status", "goui_excel_sheets", "goui_excel_open", "goui_excel_read", "goui_excel_select", "goui_excel_snapshot"} {
		if !names[want] {
			t.Errorf("missing Excel tool %s", want)
		}
	}
	for _, want := range []string{"goui_word_status", "goui_word_read", "goui_word_snapshot"} {
		if !names[want] {
			t.Errorf("missing Word tool %s", want)
		}
	}
	if !names["radar_incident"] {
		t.Error("missing tool radar_incident")
	}
	rpcErr, _ := res[3]["error"].(map[string]any)
	if rpcErr == nil || rpcErr["code"].(float64) != -32601 {
		t.Errorf("unknown method error = %v", res[3])
	}
	rpcErr, _ = res[4]["error"].(map[string]any)
	if rpcErr == nil || rpcErr["code"].(float64) != -32602 {
		t.Errorf("unknown tool error = %v", res[4])
	}
	rpcErr, _ = res[5]["error"].(map[string]any)
	if rpcErr == nil || rpcErr["code"].(float64) != -32700 || res[5]["id"] != nil {
		t.Errorf("parse error response = %v", res[5])
	}
}

func TestToResult(t *testing.T) {
	r := toResult(map[string]any{"ok": true}, nil)
	if content, _ := r["content"].([]any); len(content) != 1 {
		t.Fatalf("text result content = %v", r)
	}
	r = toResult(nil, errString("boom"))
	if r["isError"] != true {
		t.Errorf("error result should set isError: %v", r)
	}
	img := toResult(ImageResult{Text: `{"width":1}`, PNG: []byte("PNGDATA")}, nil)
	content := img["content"].([]any)
	if len(content) != 2 {
		t.Fatalf("image result content = %v", content)
	}
	block := content[1].(map[string]any)
	if block["type"] != "image" || block["mimeType"] != "image/png" || block["data"] == "" {
		t.Errorf("image block = %v", block)
	}
}

type errString string

func (e errString) Error() string { return string(e) }
