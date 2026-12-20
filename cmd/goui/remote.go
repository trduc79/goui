package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	goexec "os/exec"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"goui/internal/appsnap"
	"goui/internal/edgehub"
	"goui/internal/rdpbridge"
	"goui/internal/remotedesktop"
	"goui/internal/w32"
)

// linkKeyEnv names the environment variable holding the 32-byte link key, so the
// key never appears on a command line or in shell history.
const linkKeyEnv = "GOUI_LINK_KEY"

// defaultRemoteMax is the named-element cap per snapshot sent over the screen.
const defaultRemoteMax = 200

func linkKey() ([]byte, error) {
	v := os.Getenv(linkKeyEnv)
	if v == "" {
		return nil, fmt.Errorf("set %s (or put it in a .env next to goui.exe) to the shared link key (create one with: goui remote keygen)", linkKeyEnv)
	}
	return rdpbridge.ParseLinkKey(v)
}

// helperExecutor is the helper's complete allowlist: ping, the app list and the
// app snapshot. Anything else is refused by the executor.
// edgeaiPath and edgeAutoStart are set from the helper's flags: where edgeai.exe
// is (empty = search) and whether the helper may start the edgeai hub.
var (
	edgeaiPath    string
	edgeAutoStart = true
	edgeAllowEval bool
)

func helperExecutor() *rdpbridge.Executor {
	exec := rdpbridge.NewExecutor()
	// register logs each operation on the helper console: its name, the size of
	// its result or its error. Arguments are not logged; act arguments can carry
	// typed text.
	register := func(name string, op uint8, fn rdpbridge.ExecFunc) {
		exec.Register(op, func(ctx context.Context, arg string) ([]byte, error) {
			rdpbridge.Logf("op %s: started", name)
			res, err := fn(ctx, arg)
			if err != nil {
				rdpbridge.Logf("op %s: failed: %v", name, err)
			} else {
				rdpbridge.Logf("op %s: ok, %d bytes", name, len(res))
			}
			return res, err
		})
	}
	register("ping", rdpbridge.ExecLinkPing, func(ctx context.Context, arg string) ([]byte, error) {
		return []byte("pong"), nil
	})
	register("apps", rdpbridge.ExecAppList, func(ctx context.Context, arg string) ([]byte, error) {
		return json.Marshal(remoteAppNames())
	})
	register("snapshot", rdpbridge.ExecAppSnapshot, func(ctx context.Context, arg string) ([]byte, error) {
		fields := strings.Fields(arg)
		if len(fields) == 0 || len(fields) > 2 {
			return nil, errors.New("snapshot argument must be \"<app>\" or \"<app> <max>\"")
		}
		find, ok := remoteApps[fields[0]]
		if !ok {
			return nil, fmt.Errorf("unknown app %q (supported: %s)", fields[0], strings.Join(remoteAppNames(), ", "))
		}
		max := defaultRemoteMax
		if len(fields) == 2 {
			n, err := strconv.Atoi(fields[1])
			if err != nil || n <= 0 || n > 1000 {
				return nil, errors.New("max must be 1..1000")
			}
			max = n
		}
		snap, err := appsnap.Take(find, 0, 20000)
		if err != nil {
			return nil, err
		}
		return appsnap.Compact(snap, max)
	})
	register("restart", rdpbridge.ExecRestart, func(ctx context.Context, arg string) ([]byte, error) {
		// Exit once the reply has had time to reach the host.
		if err := restartHelper(2 * time.Second); err != nil {
			return nil, err
		}
		return []byte("restarting"), nil
	})
	register("teams", rdpbridge.ExecTeams, func(ctx context.Context, arg string) ([]byte, error) {
		var req struct {
			Args []string `json:"args"`
		}
		if err := json.Unmarshal([]byte(arg), &req); err != nil {
			return nil, fmt.Errorf("teams argument: %w", err)
		}
		return runLocalTeams(ctx, req.Args)
	})
	register("edge", rdpbridge.ExecEdge, func(ctx context.Context, arg string) ([]byte, error) {
		var req struct {
			Args []string `json:"args"`
		}
		if err := json.Unmarshal([]byte(arg), &req); err != nil {
			return nil, fmt.Errorf("edge argument: %w", err)
		}
		if err := edgehub.CheckEval(req.Args, edgeAllowEval); err != nil {
			return nil, err
		}
		exe, err := edgehub.FindExe(edgeaiPath)
		if err != nil {
			return nil, err
		}
		return edgehub.Run(ctx, exe, req.Args, edgeAutoStart, edgeAllowEval)
	})
	register("act", rdpbridge.ExecAppAct, func(ctx context.Context, arg string) ([]byte, error) {
		var req struct {
			App string `json:"app"`
			appsnap.ActRequest
		}
		if err := json.Unmarshal([]byte(arg), &req); err != nil {
			return nil, fmt.Errorf("act argument: %w", err)
		}
		find, ok := remoteApps[req.App]
		if !ok {
			return nil, fmt.Errorf("unknown app %q (supported: %s)", req.App, strings.Join(remoteAppNames(), ", "))
		}
		res, err := appsnap.Act(find, req.ActRequest)
		if err != nil {
			return nil, err
		}
		return json.Marshal(compactAct(res))
	})
	return exec
}

// cmdHelper runs inside the remote desktop session: it shows the billboard and
// serves only the registered operations to the host.
func cmdHelper(args []string) error {
	if len(args) == 0 || args[0] != "serve" {
		return errors.New("usage: goui helper serve [-x N] [-y N] [-w N] [-h N]  (run inside the remote session)")
	}
	var x, y, w, h, margin, module, quiet int
	var corner string
	fs := newFlagSet("helper serve")
	fs.IntVar(&module, "module", defaultCodeModule, "code module size in px; must match the host (smaller fits less screen)")
	fs.IntVar(&quiet, "quiet", defaultCodeQuiet, "code quiet zone in modules; must match the host")
	fs.IntVar(&x, "x", 0, "billboard x position on the remote desktop (overrides -corner)")
	fs.IntVar(&y, "y", 0, "billboard y position on the remote desktop (overrides -corner)")
	fs.StringVar(&corner, "corner", "br", "billboard corner: br (lower right), bl, tr, tl")
	fs.IntVar(&margin, "margin", 16, "gap in pixels between the billboard and the screen edge")
	var keepFocus, debug bool
	var focusEvery, sessionTimeout, taskTimeout time.Duration
	var stopKey string
	fs.StringVar(&stopKey, "stop-key", "insert", "press this key five times quickly to stop the helper at once (a single key name, e.g. insert, esc, pause)")
	fs.DurationVar(&taskTimeout, "task-timeout", 2*time.Minute, "longest one task may run; the billboard code is yellow while a task runs, and goes back to normal after this even if the task has not returned (0 = no limit)")
	fs.DurationVar(&sessionTimeout, "session-timeout", 20*time.Second, "end a host session after this long with no traffic and no running command; a new host knock starts a new one (0 = never)")
	fs.BoolVar(&keepFocus, "keep-focus", true, "keep the billboard the focused window so the host's typed frames arrive (set false to share focus)")
	fs.DurationVar(&focusEvery, "focus-interval", 5*time.Second, "with -keep-focus, how often the billboard checks it still has focus and takes it back")
	var dwell time.Duration
	fs.DurationVar(&dwell, "dwell", rdpbridge.HelperDwell, "least time each code of a burst stays on the billboard; the host must read it in this time (raise it if frames are missed, lower it to go faster)")
	fs.StringVar(&edgeaiPath, "edgeai", "", "path of edgeai.exe for Edge control (default: GOUI_EDGEAI, PATH, then the usual folders)")
	fs.BoolVar(&edgeAutoStart, "edge-start", true, "start the edgeai hub when it is not running (false: use it only if it already runs)")
	fs.BoolVar(&edgeAllowEval, "edge-eval", false, "allow the host to run JavaScript in Edge pages (edgeai eval); off by default because it can do anything the signed-in page can")
	fs.BoolVar(&debug, "debug", false, "show the last few log lines in small text under the code on the billboard")
	fs.IntVar(&w, "w", 600, "billboard width (must hold the whole code)")
	fs.IntVar(&h, "h", 600, "billboard height (must hold the whole code)")
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	stopVK, err := parseStopKey(stopKey)
	if err != nil {
		return err
	}
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	if !explicit["x"] && !explicit["y"] {
		sw := int(w32.SystemMetric(w32.SM_CXSCREEN))
		sh := int(w32.SystemMetric(w32.SM_CYSCREEN))
		var perr error
		if x, y, perr = cornerPosition(corner, sw, sh, w, h+rdpbridge.ButtonBarHeight, margin); perr != nil {
			return perr
		}
	}
	rdpbridge.HelperDwell = dwell
	logEdgeHub()
	key, err := linkKey()
	if err != nil {
		return err
	}
	bb, err := rdpbridge.NewBillboard("goui helper", x, y, w, h+rdpbridge.ButtonBarHeight)
	if err != nil {
		return err
	}
	defer bb.Close()
	if rec, rerr := rdpbridge.StartRecorder("helper"); rerr == nil {
		defer rec.Stop()
	} else {
		fmt.Fprintf(os.Stderr, "goui helper: dashboard record not written: %v\n", rerr)
	}
	if debug {
		showLogOnBoard(bb)
	}
	host, _ := os.Hostname()
	fmt.Fprintln(os.Stderr, "goui helper: billboard shown, waiting for the host (Ctrl+C to stop)")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	// Stop and Restart buttons on the billboard, for when the helper must be
	// controlled from inside the session.
	bb.SetButtons(func() {
		rdpbridge.Logf("helper: Stop clicked on the billboard, exiting")
		bb.Close()
		time.Sleep(300 * time.Millisecond)
		os.Exit(0)
	}, func() {
		rdpbridge.Logf("helper: Restart clicked on the billboard, starting a new helper")
		bb.Close()
		if err := restartHelper(500 * time.Millisecond); err != nil {
			rdpbridge.Logf("helper: restart failed: %v", err)
		}
	})
	// Esc five times in quick succession closes the helper at once.
	// The helper runs inside the remote session, where the person's keys may
	// arrive marked as injected, so it counts those too.
	go emergencyStop(ctx, stopVK, true)
	if keepFocus {
		// The host types into the remote desktop, which only delivers keys to its
		// focused window. Take focus now and retake it whenever it is lost.
		if err := w32.EnsureForeground(bb.HWND(), 2*time.Second); err != nil {
			fmt.Fprintln(os.Stderr, "goui helper: could not take focus:", err)
		}
		go keepBillboardFocused(ctx, bb, focusEvery)
	}
	// The code turns yellow while a task runs, so the host does not type into a
	// busy helper; it turns itself back after the task limit.
	exec := helperExecutor()
	exec.SetTaskTimeout(taskTimeout)
	bb.SetBusyLimit(taskTimeout)
	exec.SetWorkHook(bb.SetBusy)
	params, err := rdpbridge.CodeParams(module, quiet)
	if err != nil {
		return err
	}
	return rdpbridge.ServeHelper(ctx, bb, key,
		rdpbridge.Hello{Host: host, User: os.Getenv("USERNAME"), Caps: 1, Ver: 1}, exec, params, sessionTimeout)
}

// keepBillboardFocused retakes foreground for the billboard whenever another
// window has taken it. It runs until ctx is done.
func keepBillboardFocused(ctx context.Context, bb *rdpbridge.Billboard, every time.Duration) {
	hwnd := bb.HWND()
	if every <= 0 {
		every = 5 * time.Second
	}
	// The code colour must follow focus within a fraction of a second: the host
	// reads it to decide whether typing would reach the billboard. Retaking focus
	// is only attempted every `every`.
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	// active mirrors the colour the billboard shows. It must start from the real
	// state: starting as "focused" while the code is drawn red would leave the
	// code red after focus arrives, because no change would ever be seen.
	active := w32.IsForegroundWindow(hwnd)
	bb.SetFocused(active)
	var lastRetake time.Time
	// Log only changes of state, so the console shows when focus moved away and
	// whether it came back, without a line every second.
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if w32.IsForegroundWindow(hwnd) {
				if !active {
					rdpbridge.Logf("helper: billboard is active again (black code)")
					active = true
					bb.SetFocused(true)
				}
				continue
			}
			if active {
				rdpbridge.Logf("helper: billboard lost focus to %q, code is red until it is retaken", w32.WindowCaption(w32.RootWindow(w32.GetForegroundWindow())))
				active = false
				bb.SetFocused(false)
			}
			if bb.IsBusy() {
				// A task is driving another window (typing, clicking). Taking focus
				// back now would cut its keystrokes off; the code stays red or yellow
				// and focus is retaken once the task is done.
				continue
			}
			if time.Since(lastRetake) < every {
				continue // the code is red already; retaking is tried every `every`
			}
			lastRetake = time.Now()
			if err := w32.EnsureForeground(hwnd, time.Second); err != nil {
				rdpbridge.Logf("helper: could not retake focus: %v", err)
			}
		}
	}
}

// cornerPosition returns the top-left corner of a w x h window placed in one
// screen corner with margin pixels from the edges.
func cornerPosition(corner string, sw, sh, w, h, margin int) (int, int, error) {
	if w > sw-2*margin || h > sh-2*margin {
		return 0, 0, fmt.Errorf("billboard %dx%d does not fit a %dx%d screen", w, h, sw, sh)
	}
	left, top := margin, margin
	right, bottom := sw-w-margin, sh-h-margin
	switch corner {
	case "br":
		return right, bottom, nil
	case "bl":
		return left, bottom, nil
	case "tr":
		return right, top, nil
	case "tl":
		return left, top, nil
	}
	return 0, 0, fmt.Errorf("unknown corner %q (use br, bl, tr or tl)", corner)
}

// cmdRemote runs on the local PC and talks to a helper through the session.
func cmdRemote(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: goui remote <keygen|ping|apps|snapshot|teams-snapshot|act|restart|edge|paste> [options]")
	}
	sub := args[0]
	if sub == "paste" {
		return cmdRemotePaste(args[1:])
	}
	if sub == "hub" {
		return cmdRemoteHub(args[1:])
	}
	if sub == "keygen" {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		fmt.Println(hex.EncodeToString(b))
		return nil
	}
	switch sub {
	case "ping", "apps", "snapshot", "teams-snapshot", "act", "restart", "teams", "edge":
	default:
		return fmt.Errorf("unknown remote subcommand %q", sub)
	}
	flagArgs := args[1:]
	var teamsSub string
	if sub == "teams" {
		if len(args) < 2 {
			return errors.New("usage: goui remote teams <status|chats|open|read|scroll|search|clear-search|snapshot> [options]")
		}
		teamsSub = args[1]
		flagArgs = args[2:]
	}
	// goui remote edge [goui flags] [--] <edgeai command and arguments>
	var edgeArgs []string
	if sub == "edge" {
		if len(args) < 2 {
			return errors.New("usage: goui remote edge [options] [--] <edgeai command> [args]   e.g. goui remote edge tabs")
		}
		flagArgs, edgeArgs = args[1:], nil
		for i, a := range args[1:] {
			if a == "--" {
				flagArgs, edgeArgs = args[1:1+i], args[2+i:]
				break
			}
		}
		if edgeArgs == nil {
			flagArgs, edgeArgs = nil, args[1:]
		}
		if len(edgeArgs) == 0 {
			return errors.New("usage: goui remote edge [options] [--] <edgeai command> [args]")
		}
	}
	var teamsChat, teamsDirection string
	var teamsLimit, teamsSteps int

	var actAction, actName, actType, actValue string
	var actForeground bool
	var actNth int
	var module, quiet int
	var hwnd uint64
	var app, out string
	var max int
	var timeout, typeDelay time.Duration
	var stopKey string
	fs := newFlagSet("remote " + sub)
	var showStats, direct bool
	fs.BoolVar(&direct, "direct", false, "connect to the helper from this process instead of through the hub (no session reuse)")
	fs.BoolVar(&showStats, "stats", true, "print a performance summary (where the time went) when the command ends")
	fs.StringVar(&stopKey, "stop-key", "insert", "press this key five times quickly to stop goui at once (a single key name, e.g. insert, esc, pause)")
	fs.DurationVar(&typeDelay, "type-delay", 8*time.Millisecond, "pause after each character typed into the session; lower is faster but the remote desktop client may drop keys")
	fs.Uint64Var(&hwnd, "hwnd", 0, "remote desktop session window (default: first visible session)")
	fs.StringVar(&app, "app", "teams", "snapshot: app name ("+strings.Join(remoteAppNames(), ", ")+")")
	fs.StringVar(&out, "o", "", "snapshot: output file (default %LOCALAPPDATA%\\goui\\remote-<app>.json)")
	fs.IntVar(&max, "max", defaultRemoteMax, "snapshot: maximum named elements")
	fs.DurationVar(&timeout, "timeout", 3*time.Minute, "how long to wait for the helper")
	fs.BoolVar(&actForeground, "foreground", false, "act: bring the app to the front and send real input (default: posted to the app's web view, no focus change, when it has one)")
	fs.StringVar(&actAction, "action", "", "act: invoke, select, toggle, expand, setvalue, click, key, type, text (types into the focused control)")
	fs.StringVar(&actName, "name", "", "act: element name (case-insensitive)")
	fs.StringVar(&actType, "type", "", "act: control type, e.g. Button, TabItem, Edit (optional)")
	fs.IntVar(&actNth, "nth", 0, "act: which match to use, 0-based")
	fs.StringVar(&actValue, "value", "", "act: value for setvalue, text for type, chord for key (e.g. Ctrl+2)")
	fs.IntVar(&module, "module", defaultCodeModule, "code module size in px; must match the helper")
	fs.IntVar(&quiet, "quiet", defaultCodeQuiet, "code quiet zone in modules; must match the helper")
	fs.StringVar(&teamsChat, "chat", "", "teams: chat, team or channel name or row ID")
	fs.IntVar(&teamsLimit, "limit", 50, "teams: maximum messages to return (0 = all)")
	fs.StringVar(&teamsDirection, "direction", "up", "teams scroll: up or down")
	fs.IntVar(&teamsSteps, "steps", 1, "teams scroll: number of scroll iterations")
	var teamsQuery, teamsTab string
	fs.StringVar(&teamsQuery, "query", "", "teams search: text to search for")
	fs.StringVar(&teamsTab, "tab", "Messages", "teams search: results tab (People, Messages, Files, Communities)")
	if err := parseFlags(fs, flagArgs); err != nil {
		return err
	}
	stopVK, err := parseStopKey(stopKey)
	if err != nil {
		return err
	}
	rdpbridge.SetTypeDelay(typeDelay)

	call, err := planRemoteCall(sub, fs, remoteOpts{actForeground: actForeground, edgeArgs: edgeArgs, teamsSub: teamsSub, actAction: actAction, actName: actName, actType: actType, actValue: actValue, actNth: actNth, app: app, out: out, max: max})
	if err != nil {
		return err
	}
	if !direct {
		return runViaHub(call, hubRequest{
			TimeoutMs: int(timeout / time.Millisecond), Hwnd: hwnd, Module: module, Quiet: quiet,
			TypeDelayMs: float64(typeDelay) / float64(time.Millisecond),
		}, showStats)
	}

	key, err := linkKey()
	if err != nil {
		return err
	}
	session, err := findSession(uintptr(hwnd))
	if err != nil {
		return err
	}
	input := rdpbridge.FindInputWindow(session)
	if input == 0 {
		return errors.New("remote session input window not found; is the session open and not minimized?")
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	go pauseHotkey(ctx)
	go emergencyStop(ctx, stopVK, false)
	params, err := rdpbridge.CodeParams(module, quiet)
	if err != nil {
		return err
	}
	if rec, rerr := rdpbridge.StartRecorder("host"); rerr == nil {
		defer rec.Stop()
	}
	if showStats {
		defer func() { fmt.Fprint(os.Stderr, rdpbridge.Stats.Report()) }()
	}
	sess, err := rdpbridge.ConnectHost(ctx, session, input, key, params)
	if err != nil {
		return err
	}
	defer sess.Close()
	res, err := callOK(ctx, sess, call.op, call.arg)
	if err != nil {
		return err
	}
	return call.render(res, session)
}

// findSession returns hwnd when given, otherwise the first visible remote
// desktop session.
func findSession(hwnd uintptr) (uintptr, error) {
	if hwnd != 0 {
		return hwnd, nil
	}
	rd, err := remotedesktop.New(0)
	if err != nil {
		return 0, err
	}
	defer rd.Close()
	st, err := rd.Status()
	if err != nil {
		return 0, err
	}
	for _, s := range st.Sessions {
		if s.Visible {
			return uintptr(s.HWND), nil
		}
	}
	return 0, errors.New("no visible remote session found; open it and keep it on screen")
}

// callOK runs one helper operation and returns its data, or the helper's error.
func callOK(ctx context.Context, sess *rdpbridge.HostSession, op uint8, arg string) ([]byte, error) {
	res, err := sess.Call(ctx, op, arg)
	if err != nil {
		return nil, err
	}
	if !res.OK {
		return nil, fmt.Errorf("helper: %s", res.Data)
	}
	return res.Data, nil
}

// Default code geometry for the optical link. Helper and host must agree; the
// defaults are the original 480 px code.
const (
	defaultCodeModule = 12
	defaultCodeQuiet  = 4
)

// emergencyStop ends this goui process at once when the stop key (Insert by
// default) is pressed five times in quick succession on the keyboard. It works
// even while paused or while a command is stuck, and the key is only watched,
// never swallowed, so it does not interfere with other programs.
func emergencyStop(ctx context.Context, key uint16, includeInjected bool) {
	err := w32.WatchKeyPresses(ctx, key, 5, 1500*time.Millisecond, includeInjected, func() {
		rdpbridge.Logf("goui: emergency stop (stop key x5), exiting")
		os.Exit(130)
	})
	if err != nil {
		rdpbridge.Logf("goui: emergency stop unavailable: %v", err)
	}
}

// parseStopKey turns a key name such as "insert" or "esc" into a virtual key for
// the emergency stop. Modifiers are not allowed: the stop must be one plain key.
func parseStopKey(name string) (uint16, error) {
	c, err := w32.ParseChord(name)
	if err != nil {
		return 0, fmt.Errorf("-stop-key: %w", err)
	}
	if len(c.Modifiers) > 0 {
		return 0, errors.New("-stop-key must be a single key, without Ctrl, Shift or Alt")
	}
	return c.Key, nil
}

// pauseHotkey toggles goui's pause with Scroll Lock while a remote command runs.
// Paused, goui sends no keystrokes to the remote and starts no new calls until
// Scroll Lock is pressed again.
func pauseHotkey(ctx context.Context) {
	err := w32.RunHotkey(ctx, w32.Chord{Key: w32.VK_SCROLL}, func() {
		paused := !rdpbridge.Paused()
		rdpbridge.SetPaused(paused)
		if paused {
			rdpbridge.Logf("goui: paused (Scroll Lock to resume)")
		} else {
			rdpbridge.Logf("goui: resumed")
		}
	})
	if err != nil {
		rdpbridge.Logf("goui: pause hotkey unavailable: %v", err)
	}
}

// remoteTeamsSubs are the `goui teams` subcommands the helper will run for the
// host. Sending is not among them: it needs the person's confirmation first.
var remoteTeamsSubs = map[string]bool{"status": true, "chats": true, "open": true, "read": true, "scroll": true, "search": true, "clear-search": true, "snapshot": true}

// logEdgeHub notes at helper start whether an edgeai hub can be used, so a
// missing install shows up in the log before the first Edge command.
func logEdgeHub() {
	exe, err := edgehub.FindExe(edgeaiPath)
	if err != nil {
		rdpbridge.Logf("edge: edgeai not found, Edge control unavailable")
		return
	}
	if port, ok := edgehub.Alive(); ok {
		rdpbridge.Logf("edge: edgeai hub found on port %d (%s)", port, filepath.Base(exe))
	} else if edgeAutoStart {
		rdpbridge.Logf("edge: edgeai found (%s), hub not running; it starts on first use", filepath.Base(exe))
	} else {
		rdpbridge.Logf("edge: edgeai found (%s), hub not running and -edge-start is off", filepath.Base(exe))
	}
}

// runLocalTeams runs `goui teams <args>` in this process's session, exactly as
// typed locally, and returns what it printed. Only allowlisted subcommands run.
// runLocalTeams runs a "goui teams" command in this process, as typed locally,
// and returns what it printed. Only allowlisted subcommands run. It runs in a
// goroutine so a Teams call that never returns cannot hold the helper: the
// caller gets the error when its context ends.
func runLocalTeams(ctx context.Context, args []string) ([]byte, error) {
	if len(args) == 0 || !remoteTeamsSubs[args[0]] {
		return nil, fmt.Errorf("teams subcommand not available remotely (allowed: status, chats, open, read, scroll, search, clear-search, snapshot)")
	}
	type result struct {
		out []byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- result{err: fmt.Errorf("teams %s: %v", args[0], r)}
			}
		}()
		var buf bytes.Buffer
		err := runTeams(args, &buf)
		done <- result{out: buf.Bytes(), err: err}
	}()
	select {
	case r := <-done:
		return r.out, r.err
	case <-ctx.Done():
		return nil, fmt.Errorf("teams %s did not finish: %w", args[0], ctx.Err())
	}
}

// restartHelper starts a fresh helper process with the same arguments and exits
// this one after `after`, so a reply or a click has time to finish.
func restartHelper(after time.Duration) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find helper executable: %w", err)
	}
	cmd := goexec.Command(exe, os.Args[1:]...)
	cmd.Env = os.Environ()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start new helper: %w", err)
	}
	go func() {
		time.Sleep(after)
		os.Exit(0)
	}()
	return nil
}

// showLogOnBoard mirrors every log line onto the billboard (the last 5 lines,
// small text, under the code) as well as stderr.
func showLogOnBoard(bb *rdpbridge.Billboard) {
	bb.EnableLog(5)
	prev := rdpbridge.Logf
	rdpbridge.Logf = func(format string, args ...any) {
		prev(format, args...)
		bb.Log(time.Now().Format("15:04:05") + " " + fmt.Sprintf(format, args...))
	}
}

// compactAct is the act result as it travels back over the screen link. Every
// byte costs link time, and an element's class, position and long accessible name
// (which can hold chat text) are not needed to know the action worked: the host
// gets the action, how many elements matched, the element's type and a short
// name, and the window title.
func compactAct(r appsnap.ActResult) map[string]any {
	return map[string]any{
		"action":  r.Action,
		"matched": r.Matched,
		"element": map[string]any{"type": r.Element.Type, "name": shorten(r.Element.Name, 60)},
		"window":  shorten(r.Window, 80),
		"mode":    r.Mode,
	}
}

// shorten cuts s to at most n runes, marking the cut.
func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
