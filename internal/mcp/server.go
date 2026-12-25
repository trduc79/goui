// Package mcp is a dependency-free Model Context Protocol server (JSON-RPC
// 2.0 over newline-delimited stdio) that exposes the Windows automation engine
// as tools for AI agents.
package mcp

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"goui/internal/automation"
	"goui/internal/jobs"
	"goui/internal/jobstore"
	"goui/internal/portal"
)

const protocolVersion = "2025-06-18"

// Version is set by cmd/goui.
var Version = "dev"

type rpcMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type args map[string]any

func (a args) has(k string) bool {
	v, ok := a[k]
	return ok && v != nil
}

func (a args) str(k string) string {
	switch v := a[k].(type) {
	case string:
		return v
	case float64:
		return fmt.Sprintf("%d", int64(v))
	}
	return ""
}

func (a args) boolean(k string) bool {
	v, _ := a[k].(bool)
	return v
}

func (a args) num(k string, def float64) float64 {
	if v, ok := a[k].(float64); ok {
		return v
	}
	return def
}

func parseInt(v any, name string) (int64, error) {
	switch t := v.(type) {
	case float64:
		if t != math.Trunc(t) || t < math.MinInt32 || t > math.MaxUint32 {
			return 0, fmt.Errorf("%s must be an integer", name)
		}
		return int64(t), nil
	case string:
		s := strings.TrimSpace(t)
		base := 10
		neg := false
		if strings.HasPrefix(s, "-") {
			neg = true
			s = s[1:]
		}
		if strings.HasPrefix(strings.ToLower(s), "0x") {
			base = 16
			s = s[2:]
		}
		n, err := strconv.ParseUint(s, base, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid %s %q", name, t)
		}
		if neg {
			return -int64(n), nil
		}
		return int64(n), nil
	default:
		return 0, fmt.Errorf("%s must be a number or string", name)
	}
}

func hwndArg(a args, k string) (uintptr, bool, error) {
	if !a.has(k) {
		return 0, false, nil
	}
	n, err := parseInt(a[k], k)
	if err != nil {
		return 0, false, err
	}
	if n < 0 {
		return 0, false, fmt.Errorf("%s must not be negative", k)
	}
	return uintptr(uint64(n)), true, nil
}

func uint32Arg(a args, k string) (uint32, bool, error) {
	if !a.has(k) {
		return 0, false, nil
	}
	n, err := parseInt(a[k], k)
	if err != nil {
		return 0, false, err
	}
	if n < 0 || n > math.MaxUint32 {
		return 0, false, fmt.Errorf("%s is out of range", k)
	}
	return uint32(n), true, nil
}

func int32PtrArg(a args, k string) (*int32, bool, error) {
	if !a.has(k) {
		return nil, false, nil
	}
	n, err := parseInt(a[k], k)
	if err != nil {
		return nil, false, err
	}
	if n < math.MinInt32 || n > math.MaxInt32 {
		return nil, false, fmt.Errorf("%s is out of range", k)
	}
	v := int32(n)
	return &v, true, nil
}

type tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	run         func(a args) (any, error)
	// runInput, when set, also receives the job's input channel. Such a tool
	// is submitted as input-safe, so goui_queue_input (and the portal) can feed
	// it while it runs; run is still used for direct calls.
	runInput func(a args, in <-chan jobs.Input) (any, error)
}

// call runs the tool once outside a job. An input-taking tool gets a closed
// input channel, so it sees end of input instead of a nil function panic.
func (t tool) call(a args) (any, error) {
	if t.run != nil {
		return t.run(a)
	}
	in := make(chan jobs.Input)
	close(in)
	return t.runInput(a, in)
}

// ImageResult is returned by screenshot-like tools: a text metadata block plus
// a PNG image content block.
type ImageResult struct {
	Text string
	PNG  []byte
}

func schema(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func withProps(base map[string]any, extra map[string]any) map[string]any {
	m := map[string]any{}
	for k, v := range base {
		m[k] = v
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

var (
	pStr   = map[string]any{"type": "string"}
	pBool  = map[string]any{"type": "boolean"}
	pNum   = map[string]any{"type": "number"}
	pInt   = map[string]any{"type": "integer"}
	pAnyID = map[string]any{"anyOf": []any{map[string]any{"type": "number"}, map[string]any{"type": "string"}}}
)

func desc(base map[string]any, d string) map[string]any {
	m := map[string]any{}
	for k, v := range base {
		m[k] = v
	}
	m["description"] = d
	return m
}

func windowProps() map[string]any {
	return map[string]any{
		"window":         desc(pAnyID, `Target shorthand: hwnd ("0x1234"), "title=Notepad", "class=Notepad", "exe=notepad.exe", "pid=1234", or plain title substring.`),
		"hwnd":           desc(pAnyID, "Window handle (number or string, decimal or 0x hex). Preferred for deterministic actions."),
		"title":          desc(pStr, "Window title substring (or wildcard with * and ?)."),
		"exact_title":    desc(pBool, "Require title to match exactly."),
		"class":          desc(pStr, "Window class name (e.g. Notepad, CabinetWClass)."),
		"exe":            desc(pStr, "Process executable name (e.g. notepad.exe or notepad)."),
		"pid":            desc(pNum, "Process id."),
		"include_hidden": desc(pBool, "Include hidden / untitled windows when matching."),
	}
}

func mergeProps(parts ...map[string]any) map[string]any {
	out := map[string]any{}
	for _, p := range parts {
		for k, v := range p {
			out[k] = v
		}
	}
	return out
}

func controlProps() map[string]any {
	return map[string]any{
		"control_hwnd":           desc(pAnyID, "Control handle from goui_controls (decimal or 0x hex)."),
		"control_text":           desc(pStr, "Control text substring or wildcard (*, ?); '&' accelerators are ignored."),
		"control_exact_text":     desc(pBool, "Require control text to match exactly."),
		"control_class":          desc(pStr, "Control Win32 class (Button, Edit, ComboBox, ...)."),
		"control_type":           desc(pStr, "Control type: button, edit, combobox, listbox, list, tree, text, tab, toolbar, scrollbar, control."),
		"control_id":             desc(pNum, "Dialog control id (e.g. 1 for IDOK)."),
		"control_include_hidden": desc(pBool, "Include hidden controls when matching."),
	}
}

type windowQueryResult struct {
	q   automation.WindowQuery
	err error
}

func windowQuery(a args) (automation.WindowQuery, error) {
	var q automation.WindowQuery
	if s := a.str("window"); s != "" {
		q = automation.ParseWindowTarget(s)
	}
	if h, ok, err := hwndArg(a, "hwnd"); err != nil {
		return q, err
	} else if ok {
		q.HWND = h
		q.IncludeHidden = true
	}
	if s := a.str("title"); s != "" {
		q.Title = s
	}
	if a.boolean("exact_title") {
		q.ExactTitle = true
	}
	if s := a.str("class"); s != "" {
		q.Class = s
	}
	if s := a.str("exe"); s != "" {
		q.Exe = s
	}
	if pid, ok, err := uint32Arg(a, "pid"); err != nil {
		return q, err
	} else if ok {
		q.PID = pid
	}
	if a.boolean("include_hidden") {
		q.IncludeHidden = true
	}
	return q, nil
}

func maybeWindow(e *automation.Engine, a args) (automation.Window, bool, error) {
	q, err := windowQuery(a)
	if err != nil {
		return automation.Window{}, false, err
	}
	if q.Empty() {
		return automation.Window{}, false, nil
	}
	w, err := e.ResolveWindow(q)
	if err != nil {
		return automation.Window{}, false, err
	}
	return w, true, nil
}

func resolveWindow(e *automation.Engine, a args) (automation.Window, error) {
	w, ok, err := maybeWindow(e, a)
	if err != nil {
		return automation.Window{}, err
	}
	if ok {
		return w, nil
	}
	// If a control handle was given, infer the window from its top-level root.
	if cq, cerr := controlQuery(a); cerr == nil && cq != nil && cq.HWND != 0 {
		return e.WindowForControl(cq.HWND)
	}
	return automation.Window{}, errors.New("a target window is required: provide hwnd, window, title, class, exe or pid (call goui_windows / goui_find_window first)")
}

func controlQuery(a args) (*automation.ControlQuery, error) {
	q := automation.ControlQuery{}
	any := false
	if h, ok, err := hwndArg(a, "control_hwnd"); err != nil {
		return nil, err
	} else if ok {
		q.HWND = h
		any = true
	}
	if s := a.str("control_text"); s != "" {
		q.Text = s
		any = true
	}
	if a.boolean("control_exact_text") {
		q.ExactText = true
	}
	if s := a.str("control_class"); s != "" {
		q.Class = s
		any = true
	}
	if s := a.str("control_type"); s != "" {
		q.Type = s
		any = true
	}
	if n, ok, err := int32PtrArg(a, "control_id"); err != nil {
		return nil, err
	} else if ok {
		q.ID = *n
		q.HasID = true
		any = true
	}
	if a.boolean("control_include_hidden") {
		q.IncludeHidden = true
	}
	if !any {
		return nil, nil
	}
	return &q, nil
}

func resolveActionWindow(e *automation.Engine, a args) (automation.Window, *automation.ControlQuery, error) {
	cq, err := controlQuery(a)
	if err != nil {
		return automation.Window{}, nil, err
	}
	w, ok, err := maybeWindow(e, a)
	if err != nil {
		return automation.Window{}, nil, err
	}
	if ok {
		return w, cq, nil
	}
	if cq != nil && cq.HWND != 0 {
		w, err := e.WindowForControl(cq.HWND)
		if err != nil {
			return automation.Window{}, nil, err
		}
		return w, cq, nil
	}
	return automation.Window{}, nil, errors.New("a target window is required: provide hwnd, window, title, class, exe or pid (or a control_hwnd)")
}

func jsonText(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return err.Error()
	}
	return strings.TrimRight(buf.String(), "\n")
}

// ServeOptions configures ServeWith.
type ServeOptions struct {
	// PortalAddr, when set, serves the web portal on this address while the
	// MCP server runs (for example "localhost:8788").
	PortalAddr string
	// Token, when set, is required as a bearer token for portal actions.
	Token string
	// PortalSources are extra portal data the caller provides (hub state,
	// plugins, logs). The job endpoints always come from the live queue.
	PortalSources portal.Sources
}

// Serve runs the MCP server until stdin closes.
func Serve(e *automation.Engine, in io.Reader, out io.Writer) error {
	return ServeWith(e, in, out, ServeOptions{})
}

// ServeWith runs the MCP server until stdin closes, optionally serving the web
// portal beside it.
func ServeWith(e *automation.Engine, in io.Reader, out io.Writer, opts ServeOptions) error {
	ts := tools(e)
	byName := map[string]tool{}
	for _, t := range ts {
		byName[t.Name] = t
	}
	q := newQueueStateWithStore(byName, backgroundLimit, jobstore.New(jobstore.DefaultDir()))
	qt := queueTools(q)
	ts = append(ts, qt...)
	for _, t := range qt {
		byName[t.Name] = t
	}
	// Start the portal only after the registry is complete: its submit handler
	// reads byName from HTTP goroutines.
	stopPortal := func() {}
	if opts.PortalAddr != "" {
		stop, err := q.servePortal(opts)
		if err != nil {
			return err
		}
		stopPortal = stop
		defer stopPortal()
	}
	var wmu sync.Mutex
	send := func(id json.RawMessage, result any, rpcErr map[string]any) {
		m := map[string]any{"jsonrpc": "2.0"}
		if len(id) > 0 {
			m["id"] = id
		} else {
			m["id"] = nil
		}
		if rpcErr != nil {
			m["error"] = rpcErr
		} else {
			m["result"] = result
		}
		bs, _ := json.Marshal(m)
		wmu.Lock()
		out.Write(append(bs, '\n'))
		wmu.Unlock()
	}

	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	var wg sync.WaitGroup
	for sc.Scan() {
		line := sc.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var m rpcMsg
		if err := json.Unmarshal(line, &m); err != nil {
			send(json.RawMessage("null"), nil, map[string]any{"code": -32700, "message": "parse error"})
			continue
		}
		if len(m.ID) == 0 { // notification
			continue
		}
		switch m.Method {
		case "initialize":
			var p struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(m.Params, &p)
			v := p.ProtocolVersion
			if v == "" {
				v = protocolVersion
			}
			instructions := "goui automates Windows applications on the user's desktop. " +
				"Typical loop: goui_windows or goui_find_window (get hwnd) -> goui_screenshot for what is visible and goui_controls to list controls -> " +
				"goui_click / goui_type / goui_set_text / goui_key / goui_scroll -> verify with goui_screenshot or goui_controls again. " +
				"For Slack Desktop, prefer goui_slack_status or goui_slack_channels, then goui_slack_open_channel, goui_slack_read_channel, goui_slack_threads, goui_slack_open_thread, goui_slack_scroll_thread and goui_slack_search. " +
				"Slack tools use UI Automation patterns in the background and must not send messages or composer text. " +
				"Mutating Slack tools wait for the Slack window to be inactive or idle for 10 seconds, capture the current view, and restore it afterward; new-window tools open Slack permalinks in the default browser instead of changing Slack Desktop. " +
				"For Microsoft Teams, prefer goui_teams_status, goui_teams_chats or goui_teams_list_teams, then goui_teams_open_chat, goui_teams_read_chat and goui_teams_scroll_messages. " +
				"Use goui_teams_search for Teams-wide message, people and file searches and goui_teams_clear_search to restore the prior view. " +
				"Teams tools are read-focused UI Automation navigation and must not type into the compose box or send messages; open/scroll waits for Teams to be idle and restores the previously open conversation. " +
				"For the Windows App (Windows 365 / AVD / remote desktop), use goui_windowsapp_open to start or restore the app, goui_windowsapp_devices to list devices, and goui_windowsapp_connect with a device name to start a connection. " +
				"Windows App tools never answer verification prompts: when a credential/certificate prompt appears it is returned unanswered so you can ask the user to verify it. " +
				"For the classic Remote Desktop Connection (mstsc.exe), use goui_remotedesktop_open to start or restore it, goui_remotedesktop_recent for the computer history, goui_remotedesktop_connect with a computer name or IP to start a session, and goui_remotedesktop_status for state and open sessions. " +
				"Remote Desktop tools likewise never answer credential or certificate dialogs; they are returned unanswered in prompt. " +
				"The goui_remote_* tools talk to a goui helper inside the remote session; it must run the same goui build as this machine. " +
				"After goui changes here, or when a remote reply says the helper runs an older goui build or refuses a feature, call goui_remote_update (check), " +
				"then, with the user's OK, goui_remote_update action=install: it updates the helper over the redirected drive, so do not ask the user to copy goui.exe into the session. " +
				"For Azure Storage Explorer, use goui_storageexplorer_status, goui_storageexplorer_nodes, goui_storageexplorer_select_node, goui_storageexplorer_properties and goui_storageexplorer_blobs; these are read-focused UIA operations and never delete, upload or edit storage resources. " +
				"goui_storageexplorer_open_container opens/reuses a container tab, goui_storageexplorer_filter_blobs and goui_storageexplorer_sort_blobs drive the prefix filter and Last Modified sort, and goui_storageexplorer_break_lease only checks availability unless confirm=true - ask the user before confirming. " +
				"Call goui_input_modes (optionally with app) to see, for every app and command, whether it stays in the background, activates the app only briefly, or needs it in the foreground, before choosing. " +
				"Prefer passing hwnd (and control_hwnd) from previous results for deterministic targets. " +
				"Background control is the default and never takes focus or disturbs other tasks: clicks post mouse messages (BM_CLICK for standard buttons), " +
				"set_text and type use WM_SETTEXT (type with only a window targets its single edit control), keys post WM_KEYDOWN/WM_KEYUP, scroll posts WM_MOUSEWHEEL, " +
				"screenshots use PrintWindow. These work while the target sits behind other windows. " +
				"Set foreground=true only when background messages do not work for the app: those actions activate the window and use SendInput through a single FIFO queue, " +
				"and background operations without a target window return an error rather than silently taking the foreground. " +
				"For multi-step foreground work or to stop the user/other apps stealing focus, call goui_pin on the target window; it expires after five minutes by default, and until then foreground actions on windows from other processes are refused. " +
				"goui_screenshot returns a PNG image of the window or screen; use it to read the UI when controls are not exposed. " +
				"Ask before destructive or irreversible actions (closing unsaved work, purchases, sending messages)."
			send(m.ID, map[string]any{
				"protocolVersion": v,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "goui", "version": Version},
				"instructions":    instructions,
			}, nil)
		case "ping":
			send(m.ID, map[string]any{}, nil)
		case "tools/list":
			send(m.ID, map[string]any{"tools": ts}, nil)
		case "tools/call":
			var p struct {
				Name      string `json:"name"`
				Arguments args   `json:"arguments"`
			}
			if err := json.Unmarshal(m.Params, &p); err != nil {
				send(m.ID, nil, map[string]any{"code": -32602, "message": "invalid params: " + err.Error()})
				continue
			}
			t, ok := byName[p.Name]
			if !ok {
				send(m.ID, nil, map[string]any{"code": -32602, "message": "unknown tool " + p.Name})
				continue
			}
			if p.Arguments == nil {
				p.Arguments = args{}
			}
			wg.Add(1)
			go func(id json.RawMessage, t tool, a args) {
				defer wg.Done()
				defer func() {
					if r := recover(); r != nil {
						send(id, toResult(nil, fmt.Errorf("internal error in %s: %v", t.Name, r)), nil)
					}
				}()
				res, err := t.call(a)
				send(id, toResult(res, err), nil)
			}(m.ID, t, p.Arguments)
		default:
			send(m.ID, nil, map[string]any{"code": -32601, "message": "method not found: " + m.Method})
		}
	}
	wg.Wait()
	stopPortal() // stop taking requests before the queue drains
	q.shutdown()
	q.store.RemoveActive() // the snapshot is for live agents only
	return sc.Err()
}

func toResult(res any, err error) map[string]any {
	if err != nil {
		return map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": err.Error()}}}
	}
	switch v := res.(type) {
	case ImageResult:
		content := []any{}
		if v.Text != "" {
			content = append(content, map[string]any{"type": "text", "text": v.Text})
		}
		if len(v.PNG) > 0 {
			content = append(content, map[string]any{
				"type": "image", "mimeType": "image/png",
				"data": base64.StdEncoding.EncodeToString(v.PNG),
			})
		}
		return map[string]any{"content": content}
	case string:
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": v}}}
	default:
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": jsonText(res)}}}
	}
}

// Log writes to stderr (stdout is the protocol channel).
func Log(format string, a ...any) { fmt.Fprintf(os.Stderr, format+"\n", a...) }

// Ensure time import is used in future extensions.
var _ = time.Second
