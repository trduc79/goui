// goui: Windows GUI automation for AI agents and scripts.
// Find windows and controls, read them, click and type in the background or
// through a serialized foreground queue, capture screenshots, and pin a window
// in the foreground. Exposes a CLI and an MCP stdio server.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"goui/internal/automation"
	"goui/internal/cyberarkflow"
	"goui/internal/dotenv"
	"goui/internal/edge"
	"goui/internal/excel"
	"goui/internal/mcp"
	"goui/internal/onenote"
	"goui/internal/remotedesktop"
	"goui/internal/slack"
	"goui/internal/storageexplorer"
	"goui/internal/teams"
	"goui/internal/w32"
	"goui/internal/windowsapp"
	"goui/internal/word"
)

var version = "0.1.0"
var commit = ""

func buildCommit() string {
	if commit != "" {
		return commit
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		rev, dirty := "", false
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				rev = s.Value
			case "vcs.modified":
				dirty = s.Value == "true"
			}
		}
		if len(rev) > 8 {
			rev = rev[:8]
		}
		if rev != "" {
			if dirty {
				rev += "+local"
			}
			return rev
		}
	}
	return "unknown"
}

const usage = `goui %s - Windows GUI automation for AI agents and scripts.

Usage: goui <command> [flags]

Window discovery:
  windows [-a]                 list top-level windows (-a = include hidden/untitled)
  find [window flags]          find windows matching a query (JSON list)
  info -w <target>             details for one window
  controls -w <target> [cflags] list child controls (text, class, type, id, rect)
  tree -w <target>             window + controls with nesting depth
  wait [window flags] [--timeout 30s]  wait until a matching window appears

Window targeting (all tools):
  -w, --window <target>        hwnd (0x1234), title=..., exact-title=..., class=...,
                               exe=... (e.g. notepad.exe), pid=..., or plain title text
  or structured: --title, --exact-title, --class, --exe, --pid, --hwnd, --hidden

Control targeting flags (click, type, key, settext, controls):
  --control <hwnd>             control handle
  --control-text <text>        text substring or wildcard (*, ?)
  --control-exact-text         exact text match
  --control-class <class>      Win32 class (Button, Edit, ...)
  --control-type <type>        button, edit, combobox, listbox, list, tree, text, ...
  --control-id <n>             dialog control id
  --control-hidden             include hidden controls

Screen & interaction:
  screenshot [-w <target>] [-o file.png] [--rect x,y,w,h]
                               capture a window (PrintWindow) or the screen
  click [-w <target>] [control flags] [--x X --y Y] [--button left|right|middle]
        [--double] [--foreground]
                               background by default; --foreground uses the queue
  type [-w <target>] [control flags] --text <text> [--append] [--submit]
       [--foreground]          background WM_SETTEXT (control selector, or the
                               window's single edit control); --foreground types
                               with SendInput through the queue
  key [-w <target>] [control flags] --chord <chord> [--foreground]
                               background WM_KEYDOWN/WM_KEYUP (e.g. "Enter",
                               "Control+A", "Alt+F4"); -w is required unless --foreground
  settext -w <target> [control flags] --text <text>
  scroll [-w <target>] [--delta <notches>] [--x X --y Y] [--foreground]
                               background WM_MOUSEWHEEL (-w required) or
                               foreground wheel via the queue
  activate -w <target>         bring a window to the foreground (via queue)
  state -w <target> --action <show|hide|maximize|minimize|restore|activate|close>
  move -w <target> [--x X] [--y Y] [--width W] [--height H]

Foreground queue & pinning:
  pin -w <target> [--seconds N] pin a window on top and re-activate it whenever
                               focus is stolen (runs until Ctrl+C by default)
  unpin                        remove the pin in this process (MCP server uses
                               goui_unpin; CLI pin unpins on exit)
  pins                         show the current pin (this process)
  queue                        show foreground queue and pin status
  clean [--apply] [--older-than 168h] [--what all|goui|edgeai] [--json]
                               remove stale goui/edgeai logs, caches, old
                               snapshots and session files (dry run without
                               --apply; profiles, configs and audit logs stay)

AI / MCP:
  mcp                          run the MCP stdio server (tools are prefixed goui_)
  plugins [-name n] [-json] [-check]  tools the helper can drive in the remote session
                               (edge = edgeai), their allowed commands and opt-in
                               capabilities (helper: -plugin-allow edge:clone); more
                               can be added as JSON files in a plugins folder
  modes [-app name] [-json|-markdown] which commands of which apps need the app in the
                               foreground, which only a brief activation, and which
                               stay in the background (teams, slack, onenote, ...)
  applink [-app name] [-capability c] [-mode m] [-prefer backend] [-fallback]
                               native and web variants of the same app: what each
                               supports, and which to try for a capability (e.g.
                               background-only Slack read = web)
  slack <subcommand>           Slack Desktop UIA actions: status, channels,
                               open, read, threads, open-thread, scroll-thread,
                               read-thread, open-thread-window,
                               open-message-window, search, open-result, clear-search,
                               windows
  edge <subcommand>            native Edge (UI Automation) actions: windows,
                               status, tabs, navigate, activate-tab, dialog,
                               answer-dialog, downloads, keep-download
  teams <subcommand>           Microsoft Teams UIA actions: status, chats,
                               open, read, scroll, windows, snapshot (read-only UI
                               tree to a JSON file; run inside a remote session)
  windowsapp <subcommand>      Windows App (Windows 365/AVD) actions: status,
                               devices, open, connect
  helper serve                 run INSIDE a remote session: shows the link billboard
                               and serves allowlisted read-only operations
  radar serve [-addr 127.0.0.1:8788] [-dir <folder>] [-token <token>]
                    the Radar hub: one writer of the Radar folder, its JSON API and dashboard
  dashboard [-addr localhost:8787]  web page of host/helper performance and logs,
                               read from the run records both sides write; start it
                               any time, on either machine
  radar serve|find|eta|map|config|incident  Radar hub and token-guarded local CLI
  remote hub [-stop|-status]   the one background process that holds the helper session;
                               "goui remote ..." starts it by itself, runs commands through
                               it one at a time and reuses the open session (-direct skips it)
  remote <subcommand>          talk to that helper over the session: keygen, keyimport,
                               ping, apps, snapshot -app <name> (teams, slack,
                               onenote, excel, word, storageexplorer), edge [-ep <profile>] [-force] [--] <edgeai cmd>
                               (Microsoft Edge through the edgeai hub in the session;
                               -ep picks the profile when there are several),
                               plugin <name> [--] <args> for any other plugin;
                               needs GOUI_LINK_KEY
  remote update [-check] [file] bring the helper in the session to this goui build (or
                               file's) over the disk path, then wait until it answers
                               on that build; -check only compares the two builds
                               (the helper needs -disk and -disk-update; docs/disk.md)
  remote keepalive [on|off|status] [-every 5m] [-for 8h]
                               keep the remote VM from idling out: the hub pings the
                               helper (background input) after -every without goui
                               activity, until -for has passed (also: remote hub
                               -keep-alive (automatic after connection, default 5m), env GOUI_KEEP_ALIVE)
  remote probe-input [-rows 10,11,12,7b] [-techniques focus,attach,sendtimeout]
                               dev: the decoy probes of plan 13.7 against the
                               helper's idle echo; takes the foreground for a few
                               seconds (a goui window, then the session). 7b, by
                               name only: a posted click on a code the helper
                               makes red (needs the link key)
  remote paste [-hotkey Ctrl+Alt+Shift+V] [-limit 1000] [-delay 5ms]
                               local listener: the hotkey types the clipboard
                               text into the foreground remote session (for
                               when clipboard sharing fails); no helper needed
  remotedesktop <subcommand>   Remote Desktop Connection (mstsc.exe) actions:
                               status, recent, open, connect
  storageexplorer <subcommand> Azure Storage Explorer actions: status, nodes,
                               select, properties, blobs, open-container,
                               navigate, tree, filter, sort, break-lease
  onenote <subcommand>         OneNote UIA actions: status, open, read, write
  excel <subcommand>           Excel UIA actions: status, sheets, open, read,
                               select, snapshot
  word <subcommand>            Word UIA actions: status, read, snapshot

Other:
  version | --version          print version and commit
  help                         show this help

Background control is the default and never takes focus or moves the mouse:
actions post Win32 messages (BM_CLICK, WM_SETTEXT, WM_KEYDOWN/UP,
WM_MOUSEWHEEL) and work on windows behind other apps. Foreground input is
opt-in (--foreground / activate / pin), uses SendInput, and is serialized
through a single FIFO queue. Background commands that need a target window
return an error rather than silently taking the foreground. Use pin (or the
goui_pin MCP tool) only when a window must stay in front.
`

func main() {
	// Physical-pixel coordinates everywhere (windows, captures, mouse): unless
	// the process is per-monitor DPI aware, GetWindowRect/SetCursorPos are
	// virtualized while screen captures stay physical, so clicks land in the
	// wrong place on a scaled display.
	w32.InitDPI()
	// GOUI_LINK_KEY and friends may live in a .env next to goui.exe; variables
	// already set in the environment win, and no value is ever printed.
	dotenv.LoadNextToExecutable()
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "goui:", err)
		os.Exit(1)
	}
}

func run() error {
	args := os.Args[1:]
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Printf(usage, version)
		return nil
	}
	cmd := args[0]
	rest := args[1:]
	switch cmd {
	case "version", "--version", "-version", "-v":
		fmt.Printf("goui %s (%s) %s/%s %s\n", version, buildCommit(), runtime.GOOS, runtime.GOARCH, runtime.Version())
		return nil
	case "mcp":
		mcp.Version = version
		if commit == "" {
			mcp.Version = version + " (" + buildCommit() + ")"
		}
		e := automation.NewEngine()
		return mcp.Serve(e, os.Stdin, os.Stdout)
	case "radar":
		return cmdRadar(rest)
	}

	e := automation.NewEngine()
	switch cmd {
	case "cyberark":
		return cmdCyberArk(e, rest)
	case "windows":
		return cmdWindows(e, rest)
	case "find":
		return cmdFind(e, rest)
	case "info":
		return cmdInfo(e, rest)
	case "controls":
		return cmdControls(e, rest)
	case "tree":
		return cmdTree(e, rest)
	case "wait":
		return cmdWait(e, rest)
	case "screenshot":
		return cmdScreenshot(e, rest)
	case "click":
		return cmdClick(e, rest)
	case "type":
		return cmdType(e, rest)
	case "key":
		return cmdKey(e, rest)
	case "settext":
		return cmdSetText(e, rest)
	case "scroll":
		return cmdScroll(e, rest)
	case "activate":
		return cmdActivate(e, rest)
	case "state":
		return cmdState(e, rest)
	case "move":
		return cmdMove(e, rest)
	case "pin":
		return cmdPin(e, rest)
	case "unpin":
		return cmdUnpin(e, rest)
	case "pins":
		return cmdPins(e, rest)
	case "queue":
		return cmdQueue(e, rest)
	case "clean":
		return cmdClean(rest)
	case "plugins":
		return cmdPlugins(rest)
	case "modes":
		return cmdModes(rest)
	case "applink":
		return cmdAppLink(rest)
	case "slack":
		return cmdSlack(rest)
	case "edge":
		return cmdEdge(rest)
	case "teams":
		return cmdTeams(rest)
	case "windowsapp":
		return cmdWindowsApp(rest)
	case "remotedesktop":
		return cmdRemoteDesktop(e, rest)
	case "helper":
		return cmdHelper(rest)
	case "remote":
		return cmdRemote(rest)
	case "disk":
		return cmdDisk(rest)
	case "radar":
		return cmdRadar(rest)
	case "dashboard":
		return cmdDashboard(rest)
	case "storageexplorer":
		return cmdStorageExplorer(rest)
	case "onenote":
		return cmdOneNote(rest)
	case "excel":
		return cmdExcel(rest)
	case "word":
		return cmdWord(rest)
	default:
		return fmt.Errorf("unknown command %q (run 'goui help')", cmd)
	}
}

func printJSON(v any) error { return printJSONTo(os.Stdout, v) }

func printJSONTo(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("goui "+name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	return fs
}

func parseFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q (all options are flags; see 'goui help')", fs.Arg(0))
	}
	return nil
}

const unsetInt = math.MinInt32

func optInt32(v int) *int32 {
	if v == unsetInt {
		return nil
	}
	x := int32(v)
	return &x
}

// ---- window/control flag helpers ----

type windowFlags struct {
	target     string
	title      string
	exactTitle bool
	class      string
	exe        string
	pid        int
	hwnd       string
	hidden     bool
}

func (w *windowFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&w.target, "w", "", "window target")
	fs.StringVar(&w.target, "window", "", "window target")
	fs.StringVar(&w.title, "title", "", "window title substring/wildcard")
	fs.BoolVar(&w.exactTitle, "exact-title", false, "exact window title match")
	fs.StringVar(&w.class, "class", "", "window class")
	fs.StringVar(&w.exe, "exe", "", "process executable name")
	fs.IntVar(&w.pid, "pid", 0, "process id")
	fs.StringVar(&w.hwnd, "hwnd", "", "window handle (decimal or 0x...)")
	fs.BoolVar(&w.hidden, "hidden", false, "include hidden/untitled windows")
}

func (w *windowFlags) query() (automation.WindowQuery, error) {
	var q automation.WindowQuery
	if w.target != "" {
		q = automation.ParseWindowTarget(w.target)
	}
	if w.hwnd != "" {
		h, err := automation.ParseHWND(w.hwnd)
		if err != nil {
			return q, err
		}
		q.HWND = h
		q.IncludeHidden = true
	}
	if w.title != "" {
		q.Title = w.title
	}
	if w.exactTitle {
		q.ExactTitle = true
	}
	if w.class != "" {
		q.Class = w.class
	}
	if w.exe != "" {
		q.Exe = w.exe
	}
	if w.pid != 0 {
		q.PID = uint32(w.pid)
	}
	if w.hidden {
		q.IncludeHidden = true
	}
	return q, nil
}

func resolveWindow(e *automation.Engine, w *windowFlags) (automation.Window, error) {
	q, err := w.query()
	if err != nil {
		return automation.Window{}, err
	}
	if q.Empty() {
		return automation.Window{}, errors.New("a target window is required (-w/--window or --title/--class/--exe/--pid/--hwnd)")
	}
	return e.ResolveWindow(q)
}

type controlFlags struct {
	hwnd      string
	text      string
	exactText bool
	class     string
	typ       string
	id        int
	hidden    bool
}

func (c *controlFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&c.hwnd, "control", "", "control handle")
	fs.StringVar(&c.text, "control-text", "", "control text substring/wildcard")
	fs.BoolVar(&c.exactText, "control-exact-text", false, "exact control text match")
	fs.StringVar(&c.class, "control-class", "", "control window class")
	fs.StringVar(&c.typ, "control-type", "", "control type")
	fs.IntVar(&c.id, "control-id", unsetInt, "control dialog id")
	fs.BoolVar(&c.hidden, "control-hidden", false, "include hidden controls")
}

func (c *controlFlags) query() (*automation.ControlQuery, error) {
	q := automation.ControlQuery{}
	any := false
	if c.hwnd != "" {
		h, err := automation.ParseHWND(c.hwnd)
		if err != nil {
			return nil, err
		}
		q.HWND = h
		any = true
	}
	if c.text != "" {
		q.Text = c.text
		any = true
	}
	if c.exactText {
		q.ExactText = true
	}
	if c.class != "" {
		q.Class = c.class
		any = true
	}
	if c.typ != "" {
		q.Type = c.typ
		any = true
	}
	if c.id != unsetInt {
		q.ID = int32(c.id)
		q.HasID = true
		any = true
	}
	if c.hidden {
		q.IncludeHidden = true
	}
	if !any {
		return nil, nil
	}
	return &q, nil
}

// ---- commands ----

func cmdOneNote(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: goui onenote <status|open|read|write> [options]")
	}
	var hwnd uint64
	sub := args[0]
	rest := args[1:]
	fs := newFlagSet("onenote " + sub)
	fs.Uint64Var(&hwnd, "hwnd", 0, "OneNote top-level window handle")
	var name, text, navigationID string
	var appendText bool
	fs.StringVar(&name, "name", "", "notebook, section, page, or tab name")
	fs.StringVar(&navigationID, "id", "", "navigation candidate ID for duplicate names")
	fs.StringVar(&text, "text", "", "text to write")
	fs.BoolVar(&appendText, "append", false, "append instead of replacing page text")
	if err := parseFlags(fs, rest); err != nil {
		return err
	}
	client, err := onenote.New(uintptr(hwnd))
	if err != nil {
		return err
	}
	defer client.Close()

	switch sub {
	case "status":
		v, err := client.Status()
		if err != nil {
			return err
		}
		return printJSON(v)
	case "open":
		if name == "" && navigationID == "" {
			return errors.New("--name or --id is required")
		}
		v, err := client.Open(name, navigationID)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "read":
		v, err := client.Read()
		if err != nil {
			return err
		}
		return printJSON(v)
	case "write":
		if text == "" {
			return errors.New("--text is required")
		}
		v, err := client.Write(name, text, appendText, navigationID)
		if err != nil {
			return err
		}
		return printJSON(v)
	default:
		return fmt.Errorf("unknown onenote subcommand %q", sub)
	}
}

func cmdWord(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: goui word <status|read|snapshot> [options]")
	}
	var hwnd uint64
	sub := args[0]
	rest := args[1:]
	fs := newFlagSet("word " + sub)
	fs.Uint64Var(&hwnd, "hwnd", 0, "Word top-level window handle")
	var max int
	fs.IntVar(&max, "max", 0, "maximum characters (read) or nodes (snapshot); 0 = default")
	if err := parseFlags(fs, rest); err != nil {
		return err
	}
	client, err := word.New(uintptr(hwnd))
	if err != nil {
		return err
	}
	defer client.Close()

	switch sub {
	case "status":
		v, err := client.Status()
		if err != nil {
			return err
		}
		return printJSON(v)
	case "read":
		v, err := client.Read(max)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "snapshot":
		v, err := client.Snapshot(max)
		if err != nil {
			return err
		}
		return printJSON(v)
	default:
		return fmt.Errorf("unknown word subcommand %q", sub)
	}
}

func cmdExcel(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: goui excel <status|sheets|open|read|select|snapshot> [options]")
	}
	var hwnd uint64
	sub := args[0]
	rest := args[1:]
	fs := newFlagSet("excel " + sub)
	fs.Uint64Var(&hwnd, "hwnd", 0, "Excel top-level window handle")
	var sheet, cellRange, address string
	var limit, max int
	fs.StringVar(&sheet, "sheet", "", "worksheet name (read opens it first)")
	fs.StringVar(&cellRange, "range", "", "cell range to read, e.g. A1:C10")
	fs.StringVar(&address, "cell", "", "cell address to select, e.g. B7")
	fs.IntVar(&limit, "limit", 200, "maximum cells to read (0 = 200, cap 5000)")
	fs.IntVar(&max, "max", 0, "maximum snapshot nodes (0 = all)")
	if err := parseFlags(fs, rest); err != nil {
		return err
	}
	client, err := excel.New(uintptr(hwnd))
	if err != nil {
		return err
	}
	defer client.Close()

	switch sub {
	case "status":
		v, err := client.Status()
		if err != nil {
			return err
		}
		return printJSON(v)
	case "sheets":
		v, err := client.Sheets()
		if err != nil {
			return err
		}
		return printJSON(v)
	case "open":
		if sheet == "" {
			return errors.New("--sheet is required")
		}
		v, err := client.Open(sheet)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "read":
		v, err := client.Read(sheet, cellRange, limit)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "select":
		if address == "" {
			return errors.New("--cell is required")
		}
		v, err := client.Select(address)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "snapshot":
		v, err := client.Snapshot(max)
		if err != nil {
			return err
		}
		return printJSON(v)
	default:
		return fmt.Errorf("unknown excel subcommand %q", sub)
	}
}

func cmdSlack(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: goui slack <status|channels|open|read|threads|open-thread|scroll-thread|search|open-result|clear-search|windows> [options]")
	}
	var hwnd uint64
	sub := args[0]
	rest := args[1:]
	fs := newFlagSet("slack " + sub)
	fs.Uint64Var(&hwnd, "hwnd", 0, "Slack top-level window handle")
	var channel, query, direction string
	var steps, index int
	fs.StringVar(&channel, "channel", "", "channel name or ID")
	fs.StringVar(&query, "query", "", "search query")
	fs.StringVar(&direction, "direction", "up", "thread scroll direction: up or down")
	fs.IntVar(&steps, "steps", 1, "number of scroll iterations")
	fs.IntVar(&index, "index", 1, "1-based search result index")
	var name string
	fs.StringVar(&name, "name", "", "channel name or ID")
	var root string
	fs.StringVar(&root, "root-ts", "", "thread root timestamp")
	var messageTS string
	fs.StringVar(&messageTS, "message-ts", "", "individual message timestamp")
	if err := parseFlags(fs, rest); err != nil {
		return err
	}
	if sub == "windows" {
		if hwnd != 0 {
			return errors.New("--hwnd is not used by windows; it lists every Slack window")
		}
		return printJSON(slack.Windows())
	}
	client, err := slack.New(uintptr(hwnd))
	if err != nil {
		return err
	}
	defer client.Close()

	switch sub {
	case "status":
		v, err := client.Status()
		if err != nil {
			return err
		}
		return printJSON(v)
	case "channels":
		v, err := client.Channels()
		if err != nil {
			return err
		}
		return printJSON(v)
	case "open":
		if name == "" {
			name = channel
		}
		v, err := client.OpenChannel(name)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "read":
		if name == "" {
			name = channel
		}
		v, err := client.ReadChannel(name)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "threads":
		v, err := client.Threads()
		if err != nil {
			return err
		}
		return printJSON(v)
	case "open-thread":
		v, err := client.OpenThread(root)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "read-thread":
		v, err := client.ReadThread()
		if err != nil {
			return err
		}
		return printJSON(v)
	case "open-thread-window":
		v, err := client.OpenThreadInNewWindow(channel, root)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "open-message-window":
		v, err := client.OpenMessageInNewWindow(channel, messageTS)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "scroll-thread":
		v, err := client.ScrollThread(direction, steps)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "search":
		v, err := client.Search(query, channel)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "open-result":
		v, err := client.OpenSearchResult(index)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "clear-search":
		v, err := client.ClearSearch()
		if err != nil {
			return err
		}
		return printJSON(v)
	default:
		return fmt.Errorf("unknown slack subcommand %q", sub)
	}
}

func cmdEdge(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: goui edge <windows|status|tabs|navigate|activate-tab|dialog|answer-dialog|downloads|keep-download> [options]")
	}
	var hwnd uint64
	var url, name, button, file string
	var extensions, patterns []string
	var confirm bool
	var index int
	var fields []string
	sub := args[0]
	rest := args[1:]
	fs := newFlagSet("edge " + sub)
	fs.Uint64Var(&hwnd, "hwnd", 0, "Edge window handle")
	fs.StringVar(&url, "url", "", "navigate: URL or search text")
	fs.StringVar(&name, "name", "", "activate-tab: tab name")
	fs.IntVar(&index, "index", 0, "activate-tab: 1-based tab index")
	fs.Func("field", "answer-dialog: name=value; repeatable", func(v string) error {
		fields = append(fields, v)
		return nil
	})
	fs.StringVar(&button, "button", "", "answer-dialog: button name")
	fs.StringVar(&file, "file", "", "keep-download: file name or unique substring")
	fs.Func("extension", "keep-download: allowed file extension; repeatable; overrides GOUI_EDGE_DOWNLOAD_EXTENSIONS", func(v string) error {
		extensions = append(extensions, v)
		return nil
	})
	fs.Func("pattern", "keep-download: allowed case-insensitive filename regex; repeatable; overrides GOUI_EDGE_DOWNLOAD_PATTERNS", func(v string) error {
		patterns = append(patterns, v)
		return nil
	})
	fs.BoolVar(&confirm, "confirm", false, "keep-download: approve Edge's download warning override")
	if err := parseFlags(fs, rest); err != nil {
		return err
	}
	switch sub {
	case "windows":
		if hwnd != 0 {
			return errors.New("--hwnd is not used by windows; it lists every Edge window")
		}
		return printJSON(edge.Windows())
	}

	client, err := edge.New(uintptr(hwnd))
	if err != nil {
		return err
	}
	defer client.Close()
	switch sub {
	case "status":
		v, err := client.Status()
		if err != nil {
			return err
		}
		return printJSON(v)
	case "tabs":
		v, err := client.Tabs()
		if err != nil {
			return err
		}
		return printJSON(v)
	case "navigate":
		if url == "" {
			return errors.New("--url is required")
		}
		v, err := client.Navigate(url)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "activate-tab":
		v, err := client.ActivateTab(name, index)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "dialog":
		v, err := client.Dialog()
		if err != nil {
			return err
		}
		return printJSON(v)
	case "answer-dialog":
		values := map[string]string{}
		for _, f := range fields {
			k, v, ok := strings.Cut(f, "=")
			if !ok || k == "" {
				return fmt.Errorf("--field wants name=value, got %q", f)
			}
			values[k] = v
		}
		v, err := client.AnswerDialog(values, button)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "downloads":
		v, err := client.Downloads()
		if err != nil {
			return err
		}
		return printJSON(v)
	case "keep-download":
		if !confirm {
			return errors.New("--confirm is required to override Edge's download warning")
		}
		v, err := client.KeepDownloadMatching(edge.DownloadMatch{
			File: file, Extensions: extensions, Patterns: patterns,
		})
		if err != nil {
			return err
		}
		return printJSON(v)
	default:
		return fmt.Errorf("unknown edge subcommand %q", sub)
	}
}

func cmdTeams(args []string) error { return runTeams(args, os.Stdout) }

func runTeams(args []string, w io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: goui teams <status|chats|teams|channels|open|read|read-team|find-team|write-team|email-team|create-team|scroll|search|clear-search|snapshot|windows> [options]")
	}
	var hwnd uint64
	sub := args[0]
	rest := args[1:]
	fs := newFlagSet("teams " + sub)
	fs.Uint64Var(&hwnd, "hwnd", 0, "Microsoft Teams top-level window handle")
	var chat, direction string
	var limit, steps int
	fs.StringVar(&chat, "chat", "", "chat, team or channel name or row ID")
	fs.IntVar(&limit, "limit", 50, "maximum messages to return (0 = all)")
	fs.StringVar(&direction, "direction", "up", "message scroll direction: up or down")
	fs.IntVar(&steps, "steps", 1, "number of scroll iterations")
	var query, searchTab, searchMode string
	fs.StringVar(&query, "query", "", "search: text to search for")
	var teamFilter string
	fs.StringVar(&teamFilter, "filter", "all", "teams: directory filter: all or owned")
	var teamInputMode string
	fs.StringVar(&teamInputMode, "team-input-mode", "background", "teams operations: background (strict), auto (background then foreground fallback), or foreground")
	var team, channel, firstChannel, teamText, subject, body, teamPrivacy string
	var confirm bool
	fs.StringVar(&team, "team", "", "team: name from the Teams and channels directory")
	fs.StringVar(&channel, "channel", "", "team channel: name")
	fs.StringVar(&firstChannel, "first-channel", "", "create-team: required initial channel name")
	fs.StringVar(&teamText, "text", "", "find/write: text to find or post")
	fs.StringVar(&subject, "subject", "", "email-team: message subject")
	fs.StringVar(&body, "body", "", "email-team: message body")
	fs.StringVar(&teamPrivacy, "privacy", "private", "create-team: team privacy (current support: private)")
	fs.BoolVar(&confirm, "confirm", false, "write-team/email-team/create-team: explicitly confirm the mutation or draft action")
	fs.StringVar(&searchMode, "search-mode", "auto", "search, clear-search: auto (background, foreground only if needed), background (never bring Teams forward) or foreground")
	fs.StringVar(&searchTab, "tab", "Messages", "search: results tab to read (People, Messages, Files, Communities)")
	var snapOut string
	var snapMax int
	fs.StringVar(&snapOut, "o", "", "snapshot output file (default in %LOCALAPPDATA%\\goui)")
	fs.IntVar(&snapMax, "max", teams.DefaultSnapshotMax, "snapshot: maximum number of elements to write")
	if err := parseFlags(fs, rest); err != nil {
		return err
	}
	if sub == "snapshot" {
		// Read-only: writes the UI tree to a file and prints only a summary, so
		// chat text is not echoed to the terminal.
		snap, err := teams.TakeSnapshot(uintptr(hwnd), snapMax)
		if err != nil {
			return err
		}
		path := snapOut
		if path == "" {
			path = teams.DefaultSnapshotPath()
		}
		if err := teams.SaveSnapshot(path, snap); err != nil {
			return err
		}
		return printJSONTo(w, map[string]any{
			"path":          path,
			"element_count": snap.ElementCount,
			"written":       len(snap.Elements),
			"truncated":     snap.Truncated,
			"window":        snap.Title,
		})
	}
	if sub == "windows" {
		if hwnd != 0 {
			return errors.New("--hwnd is not used by windows; it lists every Teams window")
		}
		return printJSONTo(w, teams.Windows())
	}
	client, err := teams.New(uintptr(hwnd))
	if err != nil {
		return err
	}
	defer client.Close()
	client.SearchMode = searchMode
	client.TeamMode = teamInputMode

	switch sub {
	case "status":
		v, err := client.Status()
		if err != nil {
			return err
		}
		return printJSONTo(w, v)
	case "chats":
		v, err := client.Chats()
		if err != nil {
			return err
		}
		return printJSONTo(w, v)
	case "teams":
		v, err := client.Teams(teamFilter)
		if err != nil {
			return err
		}
		return printJSONTo(w, v)
	case "channels":
		teamRef, channels, err := client.TeamChannels(team)
		if err != nil {
			return err
		}
		return printJSONTo(w, map[string]any{"team": teamRef, "channels": channels})
	case "open":
		if chat == "" {
			return errors.New("--chat is required")
		}
		v, err := client.OpenChat(chat, limit)
		if err != nil {
			return err
		}
		return printJSONTo(w, v)
	case "read":
		v, err := client.ReadChat(chat, limit)
		if err != nil {
			return err
		}
		return printJSONTo(w, v)
	case "read-team":
		v, err := client.ReadTeam(team, channel, limit)
		if err != nil {
			return err
		}
		return printJSONTo(w, v)
	case "find-team":
		v, err := client.FindTeam(team, channel, teamText, limit)
		if err != nil {
			return err
		}
		return printJSONTo(w, v)
	case "write-team":
		v, err := client.WriteTeam(team, channel, teamText, confirm)
		if err != nil {
			return err
		}
		return printJSONTo(w, v)
	case "email-team":
		v, err := client.EmailTeam(team, subject, body, confirm)
		if err != nil {
			return err
		}
		return printJSONTo(w, v)
	case "create-team":
		v, err := client.CreateTeam(team, body, firstChannel, teamPrivacy, confirm)
		if err != nil {
			return err
		}
		return printJSONTo(w, v)
	case "scroll":
		v, err := client.ScrollMessages(direction, steps, limit)
		if err != nil {
			return err
		}
		return printJSONTo(w, v)
	case "search":
		v, err := client.Search(query, searchTab, limit)
		if err != nil {
			return err
		}
		return printJSONTo(w, v)
	case "clear-search":
		v, err := client.ClearSearch()
		if err != nil {
			return err
		}
		return printJSONTo(w, v)
	default:
		return fmt.Errorf("unknown teams subcommand %q", sub)
	}
}

func cmdWindowsApp(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: goui windowsapp <status|devices|open|connect> [options]")
	}
	var hwnd uint64
	var device string
	sub := args[0]
	rest := args[1:]
	fs := newFlagSet("windowsapp " + sub)
	fs.Uint64Var(&hwnd, "hwnd", 0, "Windows App window handle")
	fs.StringVar(&device, "device", "", "device name or card ID")
	if err := parseFlags(fs, rest); err != nil {
		return err
	}

	switch sub {
	case "status":
		c, err := windowsapp.New(uintptr(hwnd))
		if err != nil {
			return err
		}
		defer c.Close()
		v, err := c.Status()
		if err != nil {
			return err
		}
		return printJSON(v)
	case "devices":
		c, err := windowsapp.New(uintptr(hwnd))
		if err != nil {
			return err
		}
		defer c.Close()
		v, err := c.Devices()
		if err != nil {
			return err
		}
		if v == nil {
			v = []windowsapp.Device{}
		}
		return printJSON(v)
	case "open":
		c, err := windowsapp.Open(uintptr(hwnd))
		if err != nil {
			return err
		}
		defer c.Close()
		v, err := c.Status()
		if err != nil {
			return err
		}
		return printJSON(v)
	case "connect":
		if device == "" {
			return errors.New("--device is required")
		}
		c, err := windowsapp.Open(uintptr(hwnd))
		if err != nil {
			return err
		}
		defer c.Close()
		v, err := c.Connect(device)
		if err != nil {
			return err
		}
		return printJSON(v)
	default:
		return fmt.Errorf("unknown windowsapp subcommand %q", sub)
	}
}

func cmdCyberArk(e *automation.Engine, args []string) error {
	if len(args) == 0 || args[0] != "connect" {
		return errors.New("usage: goui cyberark connect --account <alias> --vm <name> [--endpoint URL] [--tab ID] [--yes]")
	}
	var account, vm, endpoint, tab, exe string
	var confirm bool
	fs := newFlagSet("cyberark connect")
	fs.StringVar(&account, "account", "", "configured CyberArk account alias")
	fs.StringVar(&vm, "vm", "", "exact VM name")
	fs.StringVar(&endpoint, "endpoint", "", "EdgeAI browser endpoint")
	fs.StringVar(&tab, "tab", "", "CyberArk tab ID")
	fs.StringVar(&exe, "edgeai", "", "EdgeAI executable")
	fs.BoolVar(&confirm, "yes", false, "perform the full close/download/open/connect flow")
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	result, err := cyberarkflow.Run(context.Background(), e, cyberarkflow.Options{
		Account: account, VM: vm, Endpoint: endpoint, Tab: tab, Exe: exe, Confirm: confirm,
	})
	if err != nil {
		return err
	}
	return printJSON(result)
}

func cmdRemoteDesktop(e *automation.Engine, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: goui remotedesktop <status|recent|open|open-rdp|close-vm|connect> [options]")
	}
	var hwnd uint64
	var computer, file, vm string
	var confirm bool
	var probeLock bool
	sub := args[0]
	rest := args[1:]
	fs := newFlagSet("remotedesktop " + sub)
	fs.Uint64Var(&hwnd, "hwnd", 0, "Remote Desktop Connection window handle")
	fs.StringVar(&computer, "computer", "", "computer name or IP address")
	fs.StringVar(&file, "file", "", "path to a downloaded .rdp file")
	fs.StringVar(&vm, "vm", "", "VM name used to match and close existing Remote Desktop session titles")
	fs.BoolVar(&confirm, "yes", false, "open the RDP file, check confirmation boxes, and click Connect")
	fs.BoolVar(&probeLock, "probe-lock", false, "status: locally classify an ambiguous session with one posted right-click, compare only in memory, then post Escape")
	if err := parseFlags(fs, rest); err != nil {
		return err
	}

	switch sub {
	case "status":
		v, err := remoteDesktopStatus(uintptr(hwnd), probeLock)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "recent":
		c, err := remotedesktop.New(uintptr(hwnd))
		if err != nil {
			return err
		}
		defer c.Close()
		v, err := c.RecentComputers()
		if err != nil {
			return err
		}
		if v == nil {
			v = []string{}
		}
		return printJSON(v)
	case "open":
		c, err := remotedesktop.Open(uintptr(hwnd))
		if err != nil {
			return err
		}
		defer c.Close()
		v, err := c.Status()
		if err != nil {
			return err
		}
		return printJSON(v)
	case "open-rdp":
		if file == "" {
			return errors.New("--file is required")
		}
		v, err := remotedesktop.OpenRDPFile(file, confirm, func(hwnd uintptr) error {
			_, err := e.Key(context.Background(), hwnd, nil, "Enter", true)
			return err
		})
		if err != nil {
			return err
		}
		return printJSON(v)
	case "close-vm":
		if vm == "" {
			return errors.New("--vm is required")
		}
		v, err := remotedesktop.CloseVM(vm, confirm)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "connect":
		if computer == "" {
			return errors.New("--computer is required")
		}
		c, err := remotedesktop.Open(uintptr(hwnd))
		if err != nil {
			return err
		}
		defer c.Close()
		v, err := c.Connect(computer)
		if err != nil {
			return err
		}
		return printJSON(v)
	default:
		return fmt.Errorf("unknown remotedesktop subcommand %q", sub)
	}
}

func remoteDesktopStatus(hwnd uintptr, probeLock bool) (remotedesktop.Status, error) {
	st, err := remotedesktop.ReadStatus(hwnd)
	if err != nil || len(st.Sessions) == 0 {
		return st, err
	}
	states, _ := queuedRemoteStates(4 * time.Second)
	for i := range st.Sessions {
		if st.Sessions[i].State == "expired" {
			continue
		}
		title := strings.ToLower(st.Sessions[i].Title)
		for _, remote := range states {
			host := strings.ToLower(strings.TrimSpace(remote.Host))
			if host != "" && strings.HasPrefix(title, host) {
				st.Sessions[i].State = remote.State
			}
		}
		if st.Sessions[i].State == "" && len(states) == 1 && len(st.Sessions) == 1 {
			st.Sessions[i].State = states[0].State
		}
		if st.Sessions[i].State == "" {
			if state, ok := remotedesktop.ScreenState(uintptr(st.Sessions[i].HWND)); ok {
				st.Sessions[i].State = state
			}
		}
		if probeLock && st.Sessions[i].State != "expired" {
			if state, ok := remotedesktop.ProbeScreenState(uintptr(st.Sessions[i].HWND)); ok {
				st.Sessions[i].State = state
			}
		}
	}
	return st, nil
}

func cmdStorageExplorer(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: goui storageexplorer <status|nodes|select|properties|blobs|open-container|filter|sort|break-lease> [options]")
	}
	var hwnd uint64
	var node, filter, prefix, order, blob, path string
	var limit, depth int
	var confirm bool
	sub := args[0]
	rest := args[1:]
	fs := newFlagSet("storageexplorer " + sub)
	fs.Uint64Var(&hwnd, "hwnd", 0, "Azure Storage Explorer window handle")
	fs.StringVar(&node, "node", "", "tree node name or id")
	fs.StringVar(&filter, "filter", "", "blob name filter (case-insensitive substring)")
	fs.StringVar(&prefix, "prefix", "", "Blob Explorer prefix filter (case-sensitive; empty clears)")
	fs.StringVar(&order, "order", "desc", "sort order for Last Modified: desc or asc")
	fs.StringVar(&blob, "blob", "", "blob name")
	fs.StringVar(&path, "path", "", "Blob Explorer path suffix")
	fs.IntVar(&limit, "limit", 500, "maximum results (0 = all)")
	fs.IntVar(&depth, "depth", -1, "maximum directory depth for tree (-1 = all)")
	fs.BoolVar(&confirm, "confirm", false, "confirm a destructive action (break lease)")
	if err := parseFlags(fs, rest); err != nil {
		return err
	}
	client, err := storageexplorer.New(uintptr(hwnd))
	if err != nil {
		return err
	}
	defer client.Close()

	switch sub {
	case "status":
		v, err := client.Status()
		if err != nil {
			return err
		}
		return printJSON(v)
	case "nodes":
		v, err := client.Nodes()
		if err != nil {
			return err
		}
		if limit > 0 && len(v) > limit {
			v = v[:limit]
		}
		return printJSON(v)
	case "select":
		if node == "" {
			return errors.New("--node is required")
		}
		v, err := client.SelectNode(node)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "properties":
		v, err := client.Properties()
		if err != nil {
			return err
		}
		return printJSON(v)
	case "blobs":
		v, err := client.Blobs(filter, limit)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "navigate":
		if path == "" {
			return errors.New("--path is required")
		}
		v, err := client.Navigate(path)
		if err != nil {
			return err
		}
		return printJSON(map[string]any{"path": v})
	case "tree":
		v, err := client.Tree(path, depth, limit)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "open-container":
		if node == "" {
			return errors.New("--node is required")
		}
		v, err := client.OpenContainer(node)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "filter":
		v, err := client.SetFilter(prefix)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "sort":
		descending := strings.ToLower(order) != "asc"
		v, err := client.SortBlobs(descending, limit)
		if err != nil {
			return err
		}
		return printJSON(v)
	case "break-lease":
		if blob == "" {
			return errors.New("--blob is required")
		}
		v, err := client.BreakLease(blob, confirm)
		if err != nil {
			return err
		}
		return printJSON(v)
	default:
		return fmt.Errorf("unknown storageexplorer subcommand %q", sub)
	}
}

func cmdWindows(e *automation.Engine, args []string) error {
	fs := newFlagSet("windows")
	var all bool
	fs.BoolVar(&all, "a", false, "include hidden/untitled windows")
	fs.BoolVar(&all, "all", false, "include hidden/untitled windows")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	return printJSON(e.AllWindows(all))
}

func cmdFind(e *automation.Engine, args []string) error {
	fs := newFlagSet("find")
	wf := &windowFlags{}
	wf.register(fs)
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	q, err := wf.query()
	if err != nil {
		return err
	}
	return printJSON(e.FindWindows(q))
}

func cmdInfo(e *automation.Engine, args []string) error {
	fs := newFlagSet("info")
	wf := &windowFlags{}
	wf.register(fs)
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	win, err := resolveWindow(e, wf)
	if err != nil {
		return err
	}
	return printJSON(win)
}

func cmdControls(e *automation.Engine, args []string) error {
	fs := newFlagSet("controls")
	wf := &windowFlags{}
	wf.register(fs)
	cf := &controlFlags{}
	cf.register(fs)
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	win, err := resolveWindow(e, wf)
	if err != nil {
		return err
	}
	cq, err := cf.query()
	if err != nil {
		return err
	}
	q := automation.ControlQuery{}
	if cq != nil {
		q = *cq
	}
	cs, err := e.Controls(win.HWND, q, q.IncludeHidden)
	if err != nil {
		return err
	}
	if cs == nil {
		cs = []automation.Control{}
	}
	return printJSON(cs)
}

func cmdTree(e *automation.Engine, args []string) error {
	fs := newFlagSet("tree")
	wf := &windowFlags{}
	wf.register(fs)
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	win, err := resolveWindow(e, wf)
	if err != nil {
		return err
	}
	cs, err := e.Controls(win.HWND, automation.ControlQuery{}, false)
	if err != nil {
		return err
	}
	if cs == nil {
		cs = []automation.Control{}
	}
	return printJSON(map[string]any{"window": win, "controls": cs})
}

func cmdWait(e *automation.Engine, args []string) error {
	fs := newFlagSet("wait")
	wf := &windowFlags{}
	wf.register(fs)
	timeout := fs.Duration("timeout", 30*time.Second, "how long to wait")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	q, err := wf.query()
	if err != nil {
		return err
	}
	if q.Empty() {
		return errors.New("a window query is required (e.g. --title Notepad, --exe notepad.exe, -w title=...)")
	}
	win, err := e.WaitWindow(context.Background(), q, *timeout)
	if err != nil {
		return err
	}
	return printJSON(win)
}

func parseRect(s string) (*automation.Rect, error) {
	parts := strings.Split(s, ",")
	if len(parts) != 4 {
		return nil, fmt.Errorf("invalid rect %q (expected x,y,width,height)", s)
	}
	var v [4]int
	for i, p := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil {
			return nil, fmt.Errorf("invalid rect %q: %w", s, err)
		}
		v[i] = n
	}
	if v[2] <= 0 || v[3] <= 0 {
		return nil, fmt.Errorf("rect width and height must be positive")
	}
	r := &automation.Rect{Left: int32(v[0]), Top: int32(v[1]), Right: int32(v[0] + v[2]), Bottom: int32(v[1] + v[3])}
	return r, nil
}

func cmdScreenshot(e *automation.Engine, args []string) error {
	fs := newFlagSet("screenshot")
	wf := &windowFlags{}
	wf.register(fs)
	out := fs.String("o", "screenshot.png", "output PNG file")
	fs.StringVar(out, "out", "screenshot.png", "output PNG file")
	rectStr := fs.String("rect", "", "screen rect x,y,width,height")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	q, err := wf.query()
	if err != nil {
		return err
	}
	var hwnd uintptr
	if !q.Empty() {
		win, err := e.ResolveWindow(q)
		if err != nil {
			return err
		}
		hwnd = win.HWND
	} else {
		for _, f := range []string{"title", "exact-title", "class", "exe", "pid", "hwnd"} {
			if f == "exact-title" || f == "title" {
				if wasFlagSet(fs, f) {
					return errors.New("use -w/--window or --title/--exe/--class/--pid/--hwnd with a value")
				}
			}
		}
	}
	var rect *automation.Rect
	if *rectStr != "" {
		rect, err = parseRect(*rectStr)
		if err != nil {
			return err
		}
	}
	res, err := e.Screenshot(hwnd, rect, *out)
	if err != nil {
		return err
	}
	return printJSON(res)
}

func wasFlagSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}

func cmdClick(e *automation.Engine, args []string) error {
	fs := newFlagSet("click")
	wf := &windowFlags{}
	wf.register(fs)
	cf := &controlFlags{}
	cf.register(fs)
	x := fs.Int("x", unsetInt, "screen x coordinate")
	y := fs.Int("y", unsetInt, "screen y coordinate")
	button := fs.String("button", "left", "mouse button: left, right, middle")
	double := fs.Bool("double", false, "double click")
	fg := fs.Bool("foreground", false, "click in the foreground via the queue")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if (*x == unsetInt) != (*y == unsetInt) {
		return errors.New("--x and --y must be provided together")
	}
	q, err := wf.query()
	if err != nil {
		return err
	}
	var hwnd uintptr
	if !q.Empty() {
		win, err := e.ResolveWindow(q)
		if err != nil {
			return err
		}
		hwnd = win.HWND
	}
	cq, err := cf.query()
	if err != nil {
		return err
	}
	opts := automation.ClickOptions{
		Button:     *button,
		Double:     *double,
		Foreground: *fg,
		X:          optInt32(*x),
		Y:          optInt32(*y),
	}
	res, err := e.Click(context.Background(), hwnd, cq, opts)
	if err != nil {
		return err
	}
	return printJSON(res)
}

func cmdType(e *automation.Engine, args []string) error {
	fs := newFlagSet("type")
	wf := &windowFlags{}
	wf.register(fs)
	cf := &controlFlags{}
	cf.register(fs)
	text := fs.String("text", "", "text to type")
	fs.StringVar(text, "t", "", "text to type")
	appendText := fs.Bool("append", false, "append instead of replacing")
	submit := fs.Bool("submit", false, "press Enter afterwards")
	fg := fs.Bool("foreground", false, "force foreground SendInput typing")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if !wasFlagSet(fs, "text") && !wasFlagSet(fs, "t") {
		return errors.New("--text is required")
	}
	q, err := wf.query()
	if err != nil {
		return err
	}
	var hwnd uintptr
	if !q.Empty() {
		win, err := e.ResolveWindow(q)
		if err != nil {
			return err
		}
		hwnd = win.HWND
	}
	cq, err := cf.query()
	if err != nil {
		return err
	}
	res, err := e.TypeText(context.Background(), hwnd, cq, *text, automation.TypeOptions{
		Append: *appendText, Submit: *submit, Foreground: *fg,
	})
	if err != nil {
		return err
	}
	return printJSON(res)
}

func cmdKey(e *automation.Engine, args []string) error {
	fs := newFlagSet("key")
	wf := &windowFlags{}
	wf.register(fs)
	cf := &controlFlags{}
	cf.register(fs)
	chord := fs.String("chord", "", "key chord, e.g. Enter, Control+A, Alt+F4")
	fs.StringVar(chord, "key", "", "key chord")
	fg := fs.Bool("foreground", false, "send keys in the foreground via the queue")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if *chord == "" {
		return errors.New("--chord is required")
	}
	q, err := wf.query()
	if err != nil {
		return err
	}
	var hwnd uintptr
	if !q.Empty() {
		win, err := e.ResolveWindow(q)
		if err != nil {
			return err
		}
		hwnd = win.HWND
	}
	cq, err := cf.query()
	if err != nil {
		return err
	}
	res, err := e.Key(context.Background(), hwnd, cq, *chord, *fg)
	if err != nil {
		return err
	}
	return printJSON(res)
}

func cmdSetText(e *automation.Engine, args []string) error {
	fs := newFlagSet("settext")
	wf := &windowFlags{}
	wf.register(fs)
	cf := &controlFlags{}
	cf.register(fs)
	text := fs.String("text", "", "new text")
	fs.StringVar(text, "t", "", "new text")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if !wasFlagSet(fs, "text") && !wasFlagSet(fs, "t") {
		return errors.New("--text is required")
	}
	win, err := resolveWindow(e, wf)
	if err != nil {
		return err
	}
	cq, err := cf.query()
	if err != nil {
		return err
	}
	if cq == nil {
		return errors.New("a control selector is required (--control/--control-text/--control-class/...)")
	}
	res, err := e.SetText(win.HWND, *cq, *text)
	if err != nil {
		return err
	}
	return printJSON(res)
}

func cmdScroll(e *automation.Engine, args []string) error {
	fs := newFlagSet("scroll")
	wf := &windowFlags{}
	wf.register(fs)
	delta := fs.Int("delta", -3, "wheel notches (positive = up, negative = down)")
	x := fs.Int("x", unsetInt, "screen x coordinate")
	y := fs.Int("y", unsetInt, "screen y coordinate")
	fg := fs.Bool("foreground", false, "scroll in the foreground via the queue")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if (*x == unsetInt) != (*y == unsetInt) {
		return errors.New("--x and --y must be provided together")
	}
	q, err := wf.query()
	if err != nil {
		return err
	}
	var hwnd uintptr
	if !q.Empty() {
		win, err := e.ResolveWindow(q)
		if err != nil {
			return err
		}
		hwnd = win.HWND
	}
	res, err := e.Scroll(context.Background(), hwnd, automation.ScrollOptions{
		Delta: int32(*delta), Foreground: *fg, X: optInt32(*x), Y: optInt32(*y),
	})
	if err != nil {
		return err
	}
	return printJSON(res)
}

func cmdActivate(e *automation.Engine, args []string) error {
	fs := newFlagSet("activate")
	wf := &windowFlags{}
	wf.register(fs)
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	win, err := resolveWindow(e, wf)
	if err != nil {
		return err
	}
	res, err := e.WindowState(context.Background(), win.HWND, "activate")
	if err != nil {
		return err
	}
	return printJSON(res)
}

func cmdState(e *automation.Engine, args []string) error {
	fs := newFlagSet("state")
	wf := &windowFlags{}
	wf.register(fs)
	action := fs.String("action", "", "show|hide|maximize|minimize|restore|activate|close")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if *action == "" {
		return errors.New("--action is required")
	}
	win, err := resolveWindow(e, wf)
	if err != nil {
		return err
	}
	res, err := e.WindowState(context.Background(), win.HWND, *action)
	if err != nil {
		return err
	}
	return printJSON(res)
}

func cmdMove(e *automation.Engine, args []string) error {
	fs := newFlagSet("move")
	wf := &windowFlags{}
	wf.register(fs)
	x := fs.Int("x", unsetInt, "new x")
	y := fs.Int("y", unsetInt, "new y")
	width := fs.Int("width", unsetInt, "new width")
	height := fs.Int("height", unsetInt, "new height")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	win, err := resolveWindow(e, wf)
	if err != nil {
		return err
	}
	res, err := e.MoveWindow(win.HWND, optInt32(*x), optInt32(*y), optInt32(*width), optInt32(*height))
	if err != nil {
		return err
	}
	return printJSON(res)
}

func cmdPin(e *automation.Engine, args []string) error {
	fs := newFlagSet("pin")
	wf := &windowFlags{}
	wf.register(fs)
	seconds := fs.Int("seconds", int(automation.DefaultPinTimeout/time.Second), "unpin automatically after N seconds (0 = until Ctrl+C)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if *seconds < 0 {
		return fmt.Errorf("pin --seconds must be non-negative")
	}
	win, err := resolveWindow(e, wf)
	if err != nil {
		return err
	}
	timeout := time.Duration(*seconds) * time.Second
	info, err := e.Pins.PinFor(win.HWND, timeout)
	if err != nil {
		return err
	}
	if err := printJSON(info); err != nil {
		return err
	}
	if *seconds > 0 {
		time.Sleep(time.Duration(*seconds) * time.Second)
		_ = e.Pins.Unpin()
		return nil
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	signal.Stop(sig)
	return e.Pins.Unpin()
}

func cmdUnpin(e *automation.Engine, args []string) error {
	fs := newFlagSet("unpin")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	info, ok := e.Pins.Current()
	if err := e.Pins.Unpin(); err != nil {
		return err
	}
	return printJSON(map[string]any{"unpinned": ok, "pin": info})
}

func cmdPins(e *automation.Engine, args []string) error {
	fs := newFlagSet("pins")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	info, ok := e.Pins.Current()
	if !ok {
		return printJSON(nil)
	}
	return printJSON(info)
}

func cmdQueue(e *automation.Engine, args []string) error {
	fs := newFlagSet("queue")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	st := e.FG.Status()
	info, ok := e.Pins.Current()
	var pin any
	if ok {
		pin = info
	}
	fgWin, fgErr := e.ForegroundWindow()
	var fg any
	if fgErr == nil {
		fg = fgWin
	}
	return printJSON(map[string]any{"queue": st, "pinned": pin, "foreground": fg})
}
