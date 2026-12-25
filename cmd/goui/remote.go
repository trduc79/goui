package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"os"
	goexec "os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"goui/internal/appsnap"
	"goui/internal/disktalk"
	"goui/internal/envx"
	"goui/internal/plugin"
	"goui/internal/rdpbridge"
	"goui/internal/remotedesktop"
	"goui/internal/shellx"
	"goui/internal/visualcode"
	"goui/internal/w32"
)

// linkKeyEnv names the environment variable holding the 32-byte link key, so the
// key never appears on a command line or in shell history.
const linkKeyEnv = "GOUI_LINK_KEY"

// defaultRemoteMax is the named-element cap per snapshot sent over the screen.
const defaultRemoteMax = 200

func linkKey() ([]byte, error) {
	// envx also reads the .env file and the Windows user/machine environment, so
	// a long-lived process (the hub, an MCP server) finds a key set after it
	// started. The value itself is never put into an error.
	// Values that a rotation replaced are passed over (linkkey.go).
	found := linkKeyCandidates()
	if len(found) == 0 {
		if len(envx.Candidates(linkKeyEnv)) > 0 {
			return nil, fmt.Errorf("every configured %s was replaced by a newer one that is not here: run goui remote keygen on one machine and goui remote keyimport on the other", linkKeyEnv)
		}
		return nil, fmt.Errorf("%s is not set: run goui remote keygen on one machine and goui remote keyimport on the other", linkKeyEnv)
	}
	v, src := found[0].Value, found[0].Source
	key, err := rdpbridge.ParseLinkKey(v)
	if err != nil {
		return nil, fmt.Errorf("%s from the %s environment: %w", linkKeyEnv, src, err)
	}
	return key, nil
}

// helperExecutor is the helper's complete allowlist: ping, the app list and the
// app snapshot. Anything else is refused by the executor.
// Plugin settings, set from the helper's flags: where a plugin's program is, which
// opt-in capabilities are on, and whether the helper may start a plugin's hub.
var (
	pluginExe       = map[string]string{}
	pluginAllow     = map[string]map[string]bool{}
	pluginAutoStart = true
	// pluginProfile is the default profile per plugin (the helper's -edgeai-profile
	// or GOUI_EDGEAI_PROFILE); a call that names a profile overrides it.
	pluginProfile = map[string]string{}

	pluginMu    sync.Mutex
	pluginReg   *plugin.Registry
	pluginStamp string

	// shellSvc serves the shell operations (PowerShell, Azure CLI, context) when the
	// helper was started with -shell; nil leaves those operations unregistered.
	shellSvc *shellx.Service
)

// registry returns the plugin manifests: the built-in ones and the *.json
// files in plugins folders next to goui.exe and in ~/goui/plugins. A changed
// set of files is re-read on the next call, so adding or editing a manifest
// needs no restart.
func registry() *plugin.Registry {
	pluginMu.Lock()
	defer pluginMu.Unlock()
	stamp := dirsStamp(plugin.DefaultDirs()...)
	if pluginReg == nil || stamp != pluginStamp {
		pluginReg = loadPluginRegistry()
		pluginStamp = stamp
	}
	return pluginReg
}

// loadPluginRegistry reads the manifests and logs the problems. pluginMu must
// be held.
func loadPluginRegistry() *plugin.Registry {
	reg, problems := plugin.Load(plugin.DefaultDirs()...)
	for _, p := range problems {
		rdpbridge.Logf("plugin: %s", p)
	}
	return reg
}

// dirsStamp fingerprints the manifest files (path, size, modification time) so
// an added, removed or edited JSON file is noticed.
func dirsStamp(dirs ...string) string {
	var parts []string
	for _, dir := range dirs {
		files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		sort.Strings(files)
		for _, f := range files {
			st, err := os.Stat(f)
			if err != nil {
				continue
			}
			parts = append(parts, fmt.Sprintf("%s:%d:%d", f, st.Size(), st.ModTime().UnixNano()))
		}
	}
	return strings.Join(parts, ";")
}

// allowPlugin turns on one capability, written plugin:capability.
func allowPlugin(spec string) error {
	name, cap, ok := strings.Cut(spec, ":")
	if !ok || name == "" || cap == "" {
		return fmt.Errorf("-plugin-allow wants <plugin>:<capability>, got %q", spec)
	}
	m, err := registry().Get(name)
	if err != nil {
		return err
	}
	if _, ok := m.Capabilities[cap]; !ok {
		var have []string
		for c := range m.Capabilities {
			have = append(have, c)
		}
		sort.Strings(have)
		return fmt.Errorf("plugin %s has no capability %q (has: %s)", name, cap, strings.Join(have, ", "))
	}
	if pluginAllow[name] == nil {
		pluginAllow[name] = map[string]bool{}
	}
	pluginAllow[name][cap] = true
	return nil
}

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
	register("probe-focus", rdpbridge.ExecProbeFocus, probeFocusOp)
	register("wake-stats", rdpbridge.ExecWakeStats, wakeStatsOp)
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
	register("plugin", rdpbridge.ExecPlugin, func(ctx context.Context, arg string) ([]byte, error) {
		var req struct {
			Plugin  string   `json:"plugin"`
			Args    []string `json:"args"`
			Profile string   `json:"profile"`
			Force   bool     `json:"force"`
		}
		if err := json.Unmarshal([]byte(arg), &req); err != nil {
			return nil, fmt.Errorf("plugin argument: %w", err)
		}
		profile := req.Profile
		if profile == "" {
			profile = pluginProfile[req.Plugin]
		}
		m, err := registry().Get(req.Plugin)
		if err != nil {
			return nil, err
		}
		if err := m.Check(req.Args, pluginAllow[req.Plugin]); err != nil {
			return nil, err
		}
		if !req.Force && req.Plugin == "edge" {
			if name, ok := edgeCloneTarget(req.Args); ok && cloneAlreadyThere(m.StateDir(), name) {
				return []byte(fmt.Sprintf("profile %q is already cloned; it was not cloned again (-force clones it again)", name)), nil
			}
		}
		exe, err := m.FindExe(pluginExe[req.Plugin])
		if err != nil {
			return nil, err
		}
		return m.Run(ctx, exe, req.Args, plugin.RunOptions{AutoStart: pluginAutoStart, Caps: pluginAllow[req.Plugin], Profile: profile})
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
	registerShellOps(exec)
	registerDiskOp(exec)
	return exec
}

// edgeCloneTarget returns the profile name (the --text value) when args are an
// edgeai "profile-open clone" command, so an existing clone is not made again.
// It reads the arguments the way the manifest allows them: --text <name> or
// --text=<name> after "profile-open clone".
func edgeCloneTarget(args []string) (string, bool) {
	if len(args) < 2 || args[0] != "profile-open" || args[1] != "clone" {
		return "", false
	}
	for i := 2; i < len(args); i++ {
		switch {
		case args[i] == "--text" && i+1 < len(args):
			return args[i+1], args[i+1] != ""
		case strings.HasPrefix(args[i], "--text="):
			return strings.TrimPrefix(args[i], "--text="), len(args[i]) > len("--text=")
		}
	}
	return "", false
}

// cloneAlreadyThere reports whether the edgeai profile name already has a
// folder in the plugin's state dir (profiles/<name>), so a clone can be
// skipped. An unknown state dir is never "already there".
func cloneAlreadyThere(stateDir, name string) bool {
	if stateDir == "" || name == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(stateDir, "profiles", name))
	return err == nil
}

// registerShellOps adds the shell operations the helper was switched on for.
// Nothing is registered without -shell, so the executor refuses these opcodes.
// A failed call logs only that it failed: its message can quote what was asked
// (resource names, script text); the audit log is the record of the calls.
func registerShellOps(exec *rdpbridge.Executor) {
	if shellSvc == nil {
		return
	}
	reg := func(name string, op uint8, fn rdpbridge.ExecFunc) {
		exec.Register(op, func(ctx context.Context, arg string) ([]byte, error) {
			rdpbridge.Logf("op %s: started", name)
			if a, err := resolveUploadRef(uploadRoot(), op, arg); err != nil {
				return nil, err
			} else {
				arg = a
			}
			res, err := fn(ctx, arg)
			if err != nil {
				rdpbridge.Logf("op %s: failed", name)
			} else {
				rdpbridge.Logf("op %s: ok, %d bytes", name, len(res))
			}
			return res, err
		})
	}
	cfg := shellSvc.Config()
	if cfg.Has("az") {
		reg("az", rdpbridge.ExecAz, shellSvc.Jobbed("az", shellSvc.Az))
	}
	if cfg.Has("cmd") {
		reg("cmd", rdpbridge.ExecCmd, shellSvc.Jobbed("cmd", shellSvc.Cmd))
	}
	if cfg.Has("ps") {
		reg("ps", rdpbridge.ExecPS, shellSvc.Jobbed("ps", shellSvc.PS))
		// The streaming form (ExecPSStream) lets stdin lines reach the script
		// ([Console]::In.ReadLine()). It has its own opcode so the jobbed path
		// above stays the default for every normal ps call.
		exec.RegisterStream(rdpbridge.ExecPSStream, func(ctx context.Context, arg string, stdin <-chan string) ([]byte, error) {
			rdpbridge.Logf("op ps-stream: started")
			if a, err := resolveUploadRef(uploadRoot(), rdpbridge.ExecPSStream, arg); err != nil {
				return nil, err
			} else {
				arg = a
			}
			res, err := shellSvc.PSStream(ctx, arg, stdin)
			if err != nil {
				rdpbridge.Logf("op ps-stream: failed")
			} else {
				rdpbridge.Logf("op ps-stream: ok, %d bytes", len(res))
			}
			return res, err
		})
	}
	if cfg.Has("sql") {
		reg("sql", rdpbridge.ExecSQL, shellSvc.Jobbed("sql", shellSvc.SQL))
	}
	if cfg.Has("az") || cfg.Has("sql") {
		reg("recipe", rdpbridge.ExecRecipe, shellSvc.Jobbed("recipe", shellSvc.Recipe))
		reg("job", rdpbridge.ExecJob, shellSvc.Job)
	}
	reg("ctx", rdpbridge.ExecCtx, shellSvc.Ctx)
}

// registerDiskOp serves op 0x2C when the helper was started with -disk. Nothing is
// registered without it, so the executor refuses the opcode.
func registerDiskOp(exec *rdpbridge.Executor) {
	if diskHelper == nil {
		return
	}
	var jobs disktalk.JobReader
	if shellSvc != nil {
		jobs = func(id int) (disktalk.JobData, error) {
			d, err := shellSvc.JobSource(id)
			return disktalk.JobData{Family: d.Family, Verb: d.Verb, IsText: d.IsText, Text: d.Text, Cols: d.Cols, Rows: d.Rows, More: d.More}, err
		}
	}
	fn := diskHelper.Handler(jobs)
	exec.Register(rdpbridge.ExecDisk, func(ctx context.Context, arg string) ([]byte, error) {
		rdpbridge.Logf("op disk: started")
		res, err := fn(ctx, arg)
		if err != nil {
			rdpbridge.Logf("op disk: failed")
		}
		return res, err
	})
}

// lenientFamilies is ParseFamilies that leaves an unknown family out and says
// why, instead of refusing the whole list: the valid ones still start.
func lenientFamilies(list string) (fams, bad []string) {
	seen := map[string]bool{}
	for _, name := range strings.Split(list, ",") {
		one, err := shellx.ParseFamilies(name)
		if err != nil {
			bad = append(bad, err.Error())
			continue
		}
		for _, f := range one {
			if !seen[f] {
				seen[f] = true
				fams = append(fams, f)
			}
		}
	}
	return fams, bad
}

// setupShell turns -shell into a service and logs what it allows.
func setupShell(families string, cfg shellx.Config) error {
	fams, bad := lenientFamilies(families)
	for _, w := range bad {
		fmt.Fprintln(os.Stderr, "goui: ignoring shell family: "+w)
	}
	if len(fams) == 0 {
		return nil
	}
	cfg.Families = fams
	svc, err := shellx.New(cfg)
	if err != nil {
		return err
	}
	shellSvc = svc
	for _, w := range svc.Warnings() {
		fmt.Fprintln(os.Stderr, "goui: "+w)
	}
	for _, line := range svc.Describe() {
		rdpbridge.Logf("%s", line)
	}
	if svc.Config().Has("ps") {
		rdpbridge.Logf("WARNING: the ps family lets whoever holds the link key run any PowerShell as %s in this session", os.Getenv("USERNAME"))
	}
	if svc.Config().Has("cmd") {
		rdpbridge.Logf("WARNING: the cmd family lets whoever holds the link key run any cmd.exe command as %s in this session", os.Getenv("USERNAME"))
	}
	return nil
}

// cmdHelper runs inside the remote desktop session: it shows the billboard and
// serves only the registered operations to the host.
func cmdHelper(args []string) error {
	if len(args) == 0 || args[0] != "serve" {
		return errors.New("usage: goui helper serve [-x N] [-y N] [-w N] [-h N]  (run inside the remote session)")
	}
	var x, y, w, h, margin, module, quiet int
	var codeResistance string
	var corner string
	fs := newFlagSet("helper serve")
	fs.IntVar(&module, "module", defaultCodeModule, "code module size in px; must match the host (smaller fits less screen)")
	fs.IntVar(&quiet, "quiet", defaultCodeQuiet, "code quiet zone in modules; must match the host")
	fs.StringVar(&codeResistance, "code-resistance", os.Getenv("GOUI_CODE_RESISTANCE"), "code error correction: low (default), medium or high; must match the host; env GOUI_CODE_RESISTANCE")
	fs.IntVar(&x, "x", 0, "billboard x position on the remote desktop (overrides -corner)")
	fs.IntVar(&y, "y", 0, "billboard y position on the remote desktop (overrides -corner)")
	fs.StringVar(&corner, "corner", "br", "billboard corner: br (lower right), bl, tr, tl")
	fs.IntVar(&margin, "margin", 16, "gap in pixels between the billboard and the screen edge")
	var keepFocus, debug bool
	var focusEvery, focusIdle, sessionTimeout, taskTimeout time.Duration
	var stopKey string
	fs.StringVar(&stopKey, "stop-key", "insert", "press this key five times quickly to stop the helper at once (a single key name, e.g. insert, esc, pause)")
	fs.DurationVar(&taskTimeout, "task-timeout", 2*time.Minute, "longest one task may run; the billboard code is yellow while a task that drives windows runs, and goes back to normal after this even if the task has not returned (0 = no limit)")
	var maxParallel int
	fs.IntVar(&maxParallel, "max-parallel", 2, "commands that may run at once when none drives windows (shells, az, sql, disk); a command that drives windows always runs alone")
	fs.DurationVar(&sessionTimeout, "session-timeout", envDuration("GOUI_SESSION_TIMEOUT", 30*time.Second), "end a host session after this long with no traffic and no running command; a new host knock starts a new one (0 = never); env GOUI_SESSION_TIMEOUT, e.g. 45s")
	fs.BoolVar(&keepFocus, "keep-focus", true, "keep the billboard the focused window so the host's typed frames arrive (set false to share focus)")
	fs.DurationVar(&focusIdle, "focus-idle", 5*time.Second, "with -keep-focus, do not take focus back while the mouse or keyboard was used in this session less than this long ago (0 = take it back without waiting)")
	fs.DurationVar(&focusEvery, "focus-interval", 5*time.Second, "with -keep-focus, how often the billboard checks it still has focus and takes it back")
	var wakeSpec string
	fs.StringVar(&wakeSpec, "wake-keys", rdpbridge.DefaultWakeKeys, "keys F13 to F24 (up to four, comma separated, in order) the helper registers as hotkeys so the host can reach it without the focus; off = none")
	var dock bool
	dockCfg := rdpbridge.DefaultDockConfig()
	fs.BoolVar(&dock, "dock", false, "hide the billboard while nothing needs it (no session, or a long task running) and keep a small \"goui helper\" tab: the host wakes it with the -wake-keys or a click on the tab")
	fs.DurationVar(&dockCfg.Quiet, "dock-after", dockCfg.Quiet, "with -dock, how long after a session, a key or a click the billboard docks")
	fs.DurationVar(&dockCfg.Trial, "dock-trial", dockCfg.Trial, "with -dock, a helper that was never woken shows the billboard again this long after docking, and stays shown")
	var dwell time.Duration
	fs.DurationVar(&dwell, "dwell", rdpbridge.HelperDwell, "least time each code of a burst stays on the billboard; the host must read it in this time (raise it if frames are missed, lower it to go faster)")
	fs.Func("plugin-exe", "path of a plugin's program, as name=path (default: the plugin's environment variable, PATH, then its usual folders); repeatable", func(v string) error {
		name, path, ok := strings.Cut(v, "=")
		if !ok || name == "" || path == "" {
			return fmt.Errorf("-plugin-exe wants <plugin>=<path>, got %q", v)
		}
		pluginExe[name] = path
		return nil
	})
	fs.Func("plugin-allow", "turn on an opt-in plugin capability, as plugin:capability (see: goui plugins); repeatable, e.g. edge:clone, edge:eval", allowPlugin)
	fs.BoolVar(&pluginAutoStart, "plugin-start", true, "start a plugin's hub when it is not running (false: use it only if it already runs)")
	fs.BoolVar(&pluginAutoStart, "edge-start", true, "same as -plugin-start (older name)")
	fs.Func("edgeai-profile", "default edgeai profile for commands that do not name one (when there are several); env GOUI_EDGEAI_PROFILE; a call can override it", setEdgeProfile)
	fs.Func("ep", "same as -edgeai-profile", setEdgeProfile)
	fs.Func("plugin-profile", "default profile of a plugin, as plugin=profile; repeatable", func(v string) error {
		name, prof, ok := strings.Cut(v, "=")
		if !ok || name == "" || !plugin.ValidProfile(prof) {
			return fmt.Errorf("-plugin-profile wants <plugin>=<profile>, got %q", v)
		}
		pluginProfile[name] = prof
		return nil
	})
	fs.Func("edgeai", "path of edgeai.exe; same as -plugin-exe edge=<path>", func(v string) error { pluginExe["edge"] = v; return nil })
	denied := map[string]bool{} // opt-ins refused on the command line, over -debug
	fs.BoolFunc("edge-eval", "same as -plugin-allow edge:eval (JavaScript in Edge pages)", optInFlag("edge:eval", denied))
	fs.BoolFunc("edge-clone", "same as -plugin-allow edge:clone (copy an Edge profile with edgeai)", optInFlag("edge:clone", denied))
	var shellFamilies string
	var shellCfg shellx.Config
	fs.StringVar(&shellFamilies, "shell", os.Getenv("GOUI_SHELL"), "serve shell operations for the host: a comma-separated list of az (read-only Azure CLI and the adf recipes), sql (read-only SELECT on servers set as GOUI_SQL_<ALIAS>_*), ps (FREE POWERSHELL SCRIPTS, high risk); env GOUI_SHELL; default none (see docs/shell.md)")
	fs.StringVar(&shellCfg.PSExe, "shell-exe", "", "PowerShell program for the ps family (default powershell.exe, Windows PowerShell 5.1); env GOUI_PS_EXE")
	fs.BoolVar(&shellCfg.UsePwsh, "shell-pwsh", false, "run ps scripts with pwsh.exe (PowerShell 7) instead of powershell.exe")
	fs.StringVar(&shellCfg.AzExe, "az-exe", "", "path of az.cmd (or az) for the az family (default: PATH)")
	fs.IntVar(&shellCfg.MaxBytes, "shell-max-bytes", 6<<10, "default size budget of a shell reply in bytes; a call can ask for more (at most 256 KB) but the screen link carries a few hundred bytes a second")
	fs.IntVar(&shellCfg.MaxRows, "shell-max-rows", 200, "default row limit of a shell reply")
	fs.BoolVar(&shellCfg.ADFWrite, "shell-adf-write", false, "allow the adf write actions (rerun, cancel): two steps, a preview and a confirm token; needs -shell az and the REST path")
	var radarJSON string
	fs.StringVar(&radarJSON, "radar", "", "run the Radar watch from this radar.json inside the helper (the schedule is read only from this file; the host can only pause, resume or force it once): see docs/plan-radar.md")
	fs.StringVar(&shellCfg.RulesPath, "radar-rules", "", "reviewed rules.json for ADF failure classification (replaces the built-in rules; invalid files stop the helper)")
	fs.StringVar(&shellCfg.SSISOutputsPath, "ssis-outputs", "", "reviewed SSIS component/package -> allowlisted blob paths/prefixes JSON (invalid files stop the helper)")
	fs.Func("fix", "enable fixes: lease (break a blob lease on GOUI_FIX_LEASE_ALLOW, preview then confirm)", func(v string) error {
		switch v {
		case "lease":
			shellCfg.FixLease = true
			return nil
		case "":
			return nil
		}
		return fmt.Errorf("-fix: %q is not a fix (lease)", v)
	})
	var diskCfg diskFlags
	diskCfg.register(fs)
	fs.IntVar(&shellCfg.ScriptCache, "shell-script-cache", 32, "ps scripts kept in memory so the host can run them again by hash (0 = none)")
	fs.DurationVar(&shellCfg.PSTTL, "shell-ps-ttl", 60*time.Minute, "the ps family switches itself off this long after the helper starts (0 = never)")
	fs.BoolVar(&shellCfg.PSCLM, "shell-ps-clm", false, "run ps scripts in PowerShell's ConstrainedLanguage mode")
	fs.DurationVar(&shellCfg.CmdTTL, "shell-cmd-ttl", 60*time.Minute, "the cmd family switches itself off this long after the helper starts (0 = never)")
	fs.StringVar(&shellCfg.Audit, "shell-audit", "full", "audit log of shell calls in <shell-dir>\\audit.jsonl: full (the default: also the az arguments, SQL text and script text), hash (hashes only) or off")
	fs.BoolVar(&shellCfg.Redact, "shell-redact", true, "mask payment card numbers and e-mail addresses in ps and sql output")
	fs.DurationVar(&shellCfg.JobWait, "shell-wait", 15*time.Second, "how long the host waits for a shell call before it goes on in the background as a job (a call can ask for another wait, at most 100s)")
	var adfRest bool
	fs.BoolVar(&adfRest, "shell-adf-rest", true, "let the adf recipes call the Azure management REST API directly (a token from az stays in memory) instead of starting az each time; falls back to az when it cannot")
	fs.IntVar(&shellCfg.Jobs, "shell-jobs", 2, "background shell jobs running at once; more wait in a queue")
	fs.DurationVar(&shellCfg.JobTimeout, "shell-job-timeout", 30*time.Minute, "a job running longer than this is stopped")
	fs.DurationVar(&shellCfg.JobKeep, "shell-keep", 24*time.Hour, "how long finished jobs and their results are kept (total at most 500 MB)")
	fs.StringVar(&shellCfg.Dir, "shell-dir", "", "folder for the shell context, audit log and temp scripts (default ~/goui/shell)")
	fs.BoolVar(&debug, "debug", envBool("GOUI_DEBUG"), "TURN ON EVERY OPTIONAL CAPABILITY (all -shell families, adf write, -fix lease, plugin opt-ins, the disk path with update and queue; a flag or setting you give wins), show the last few log lines in small text under the code on the billboard, and log plugin metrics; env GOUI_DEBUG=1 turns on the logging only")
	fs.IntVar(&w, "w", 0, "billboard width (must hold the whole code; 0 = to fit the code and the buttons)")
	fs.IntVar(&h, "h", 0, "billboard height above the button bar (must hold the whole code; 0 = to fit the code, the version line and the -debug log)")
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	// Only the command-line flag turns everything on: a GOUI_DEBUG left in a
	// .env must not open free PowerShell.
	if explicit["debug"] && debug {
		plan := resolveDebug(gatherDebugInput(debugInput{
			explicit: explicit, denied: denied,
			shell: shellFamilies, adfWrite: shellCfg.ADFWrite, adfRest: adfRest, fixLease: shellCfg.FixLease,
			disk: diskCfg.path, diskUpdate: diskCfg.update, diskQueue: diskCfg.queue,
			radar: radarJSON, rules: shellCfg.RulesPath, ssis: shellCfg.SSISOutputsPath,
		}))
		shellFamilies, shellCfg.ADFWrite, shellCfg.FixLease = plan.shell, plan.adfWrite, plan.fixLease
		diskCfg.update, diskCfg.queue = plan.diskUpdate, plan.diskQueue
		radarJSON, shellCfg.RulesPath = plan.radar, plan.rules
		for _, spec := range plan.allow {
			if err := allowPlugin(spec); err != nil {
				rdpbridge.Logf("plugin: -debug could not turn on %s: %v", spec, err)
			}
		}
		rdpbridge.Logf("%s", plan.warning())
	}
	for spec := range denied {
		name, c, _ := strings.Cut(spec, ":")
		delete(pluginAllow[name], c)
	}
	diskCfg.apply(&shellCfg)
	wakeKeys, err := rdpbridge.ParseWakeKeys(wakeSpec)
	if err != nil {
		warnDefault("-wake-keys", wakeSpec, err, rdpbridge.DefaultWakeKeys)
		wakeKeys, _ = rdpbridge.ParseWakeKeys(rdpbridge.DefaultWakeKeys)
	}
	stopVK, err := parseStopKey(stopKey)
	if err != nil {
		warnDefault("-stop-key", stopKey, err, "insert")
		stopVK, _ = parseStopKey("insert")
	}
	switch corner {
	case "br", "bl", "tr", "tl":
	default:
		warnDefault("-corner", corner, errors.New("use br, bl, tr or tl"), "br")
		corner = "br"
	}
	switch shellCfg.Audit {
	case "full", "hash", "off":
	default:
		warnDefault("-shell-audit", shellCfg.Audit, errors.New("use full, hash or off"), "full")
		shellCfg.Audit = "full"
	}
	logLines := 0
	if debug {
		logLines = helperLogLines
	}
	autoW, autoH := rdpbridge.BoardSize(rdpbridge.CodeSide(visualcode.Params{N: visualcode.Default().N, Module: module, Quiet: quiet}), logLines)
	if w <= 0 {
		w = autoW
	}
	if h <= 0 {
		h = autoH
	}
	// Windows go inside the work area, so none sits on the taskbar.
	work := image.Rect(0, 0, int(w32.SystemMetric(w32.SM_CXSCREEN)), int(w32.SystemMetric(w32.SM_CYSCREEN)))
	if wa, ok := w32.WorkArea(); ok {
		work = image.Rect(int(wa.Left), int(wa.Top), int(wa.Right), int(wa.Bottom))
	}
	if !explicit["x"] && !explicit["y"] {
		var perr error
		if x, y, perr = cornerPosition(corner, work, w, h+rdpbridge.ButtonBarHeight, margin); perr != nil {
			return perr
		}
	}
	var tabAt image.Point
	if dock {
		// Beside the tab: neither window covers the other.
		var boardAt image.Point
		boardAt, tabAt = rdpbridge.DockPlaces(work, corner, margin, w, h+rdpbridge.ButtonBarHeight, debug)
		if !explicit["x"] && !explicit["y"] {
			x, y = boardAt.X, boardAt.Y
		}
	}
	rdpbridge.HelperDwell = dwell
	if v, _, ok := envx.Lookup("GOUI_EDGEAI_PROFILE"); ok && pluginProfile["edge"] == "" {
		if !plugin.ValidProfile(v) {
			return fmt.Errorf("GOUI_EDGEAI_PROFILE: %q is not a valid profile name", v)
		}
		pluginProfile["edge"] = v
	}
	logPlugins()
	shellCfg.NoRest = !adfRest
	if err := setupShell(shellFamilies, shellCfg); err != nil {
		return err
	}
	key, err := linkKey()
	if err != nil {
		return err
	}
	// Only one helper per session, settled before the disk helper touches
	// state the two would share.
	claimed, err := claimHelper(rdpbridge.Logf)
	if err != nil {
		return err
	}
	defer claimed()
	// The executor is made after the disk helper (it registers the disk op), so
	// -disk-yield asks through a closure.
	var exec *rdpbridge.Executor
	queueExec := func(ctx context.Context, op uint8, arg string) ([]byte, error) {
		if exec == nil {
			return nil, errors.New("the executor is not ready")
		}
		return exec.Call(ctx, op, arg)
	}
	if err := setupDisk(diskCfg, key, func() bool { return exec != nil && exec.Busy() }, queueExec); err != nil {
		return err
	}
	bb, err := rdpbridge.NewBillboard("goui helper", x, y, w, h+rdpbridge.ButtonBarHeight)
	if err != nil {
		return err
	}
	defer bb.Close()
	stampHelper(bb.HWND())
	claimed()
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
	if debug {
		startPluginDebug(ctx)
	}
	// The Radar watch runs beside the helper. Its schedule comes only from
	// radar.json; the control channel is where the host's pause, resume and
	// now requests will arrive.
	if radarJSON != "" {
		if shellSvc == nil {
			rdpbridge.Logf("radar: -radar needs -shell (the watch runs the shell recipes)")
		} else {
			control := make(chan shellx.RadarControl)
			shellSvc.SetRadarControl(control) // the host's pause/resume/now path
			go func() {
				events := filepath.Join(filepath.Dir(radarJSON), "events.jsonl")
				if err := runRadarWatch(ctx, shellSvc, radarJSON, events, 30*time.Second, control); err != nil {
					rdpbridge.Logf("radar watch stopped: %v", err)
				}
			}()
		}
	}
	bb.SetVersion(buildCommit()) // the version number rarely changes; the commit says which build
	hostDoneWait = bb.WaitHostDone
	rdpbridge.Logf("helper: goui %s (%s)", version, buildCommit())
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
		hostDoneWait = func() {} // no board is left for the host to type into
		if err := restartHelper(500 * time.Millisecond); err != nil {
			rdpbridge.Logf("helper: restart failed: %v", err)
		}
	})
	setupPluginMenu(bb)
	// Whether a person is using this session: the board and the wake keys say
	// which input is the host's.
	presence := rdpbridge.NewPresence(focusIdle, w32.IdleTime)
	bb.SetPresence(presence)
	w32.SetInjectHook(presence.Injected)
	go presence.Run(ctx)
	// The docker is made before the wake keys, which wake it.
	var docker *rdpbridge.Docker
	if dock {
		if len(wakeKeys) == 0 {
			rdpbridge.Logf("helper: -dock needs -wake-keys; the billboard stays shown")
		} else {
			docker, err = rdpbridge.StartDocker(ctx, bb, rdpbridge.DockOptions{
				Tab: tabAt, Keys: wakeKeys, Config: dockCfg, Presence: presence, Greet: debug,
				Ready:   func() bool { return helperWake.Status().Registered },
				Running: func() bool { return exec != nil && exec.Busy() },
			})
			if err != nil {
				return err
			}
			rdpbridge.Logf("helper: docking is on; it starts once a host that can wake the helper has connected")
		}
	}
	// Esc five times in quick succession closes the helper at once.
	// The helper runs inside the remote session, where the person's keys may
	// arrive marked as injected, so it counts those too.
	go emergencyStop(ctx, stopVK, true)
	startWakeKeys(ctx, wakeKeys, presence.Heard, func() { docker.Wake("the wake keys") })
	if keepFocus {
		// The host types into the remote desktop, which only delivers keys to its
		// focused window. Take focus now and retake it whenever it is lost.
		if err := w32.EnsureForeground(bb.HWND(), 2*time.Second); err != nil {
			fmt.Fprintln(os.Stderr, "goui helper: could not take focus:", err)
		}
		go keepBillboardFocusedIdle(ctx, bb, focusEvery, focusIdle)
	}
	// The code turns yellow while a task that drives windows runs, so the host
	// does not type into it and the billboard leaves the driven window alone;
	// it turns itself back after the task limit. Shells and the other
	// windowless commands leave it black and may overlap (plan 13.9).
	exec = helperExecutor()
	exec.SetTaskTimeout(taskTimeout)
	exec.SetMaxParallel(maxParallel)
	exec.SetWindowOps(rdpbridge.DrivesWindows)
	bb.SetBusyLimit(taskTimeout)
	exec.SetWorkHook(bb.SetBusy)
	exec.SetPersonGate(&rdpbridge.PersonGate{Presence: presence, Watch: func(since time.Time) func() {
		w32.SetInterrupt(func() error {
			if presence.UsedSince(since) {
				return rdpbridge.ErrPersonTookOver
			}
			return nil
		})
		return func() { w32.SetInterrupt(nil) }
	}})
	resistance, err := visualcode.ParseResistance(codeResistance)
	if err != nil {
		return err
	}
	params, err := rdpbridge.CodeParams(module, quiet, resistance)
	if err != nil {
		return err
	}
	caps := uint16(1) | rdpbridge.HelloCapLowerLines
	if shellSvc != nil {
		caps |= rdpbridge.HelloCapShell
	}
	if diskHelper != nil {
		caps |= rdpbridge.HelloCapDisk
	}
	return rdpbridge.ServeHelper(ctx, bb, key,
		rdpbridge.Hello{Host: host, User: os.Getenv("USERNAME"), Caps: caps | rdpbridge.HelloCapHold, Ver: 1, Build: buildCommit()}, exec, params, sessionTimeout)
}

// envBool reports whether the environment variable is set to a true value
// (1, true, yes or on); unset or anything else is false.
func envBool(name string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "", "0", "false", "no", "off":
		return false
	}
	warnDefault(name, os.Getenv(name), errors.New("want 1, true, yes, on, 0, false, no or off"), "off")
	return false
}

// warnDefault says that a setting was not usable and what is used instead. A
// bad setting must not stop the helper from starting: it is often in a .env
// nobody is watching, in a VM.
func warnDefault(name, value string, why error, def string) {
	fmt.Fprintf(os.Stderr, "goui: ignoring %s=%q (%v); using %s\n", name, value, why, def)
}

// envDuration reads a duration such as "45s" or "2m" from the environment (the
// .env next to goui.exe is loaded into it at start). An unset or unreadable
// value gives def, so a typo cannot stop the helper from starting.
func envDuration(name string, def time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		warnDefault(name, v, errors.New("want a duration such as 45s"), def.String())
		return def
	}
	return d
}

// keepBillboardFocused retakes foreground for the billboard whenever another
// window has taken it. It runs until ctx is done.
func keepBillboardFocused(ctx context.Context, bb *rdpbridge.Billboard, every time.Duration) {
	keepBillboardFocusedIdle(ctx, bb, every, 0)
}

// keepBillboardFocusedIdle is keepBillboardFocused that also leaves the screen
// alone while someone is using the VM: focus is retaken only once the mouse and
// keyboard have been idle for idle (0 = retake without waiting). The code turns
// red meanwhile, as for any lost focus, and the host's click gives it focus
// back when it needs to type.
func keepBillboardFocusedIdle(ctx context.Context, bb *rdpbridge.Billboard, every, idle time.Duration) {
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
			if bb.Hidden() {
				// Docked: the focus stays where it is. Red until it is shown and
				// seen to have the focus again.
				active = false
				bb.SetFocused(false)
				continue
			}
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
			if bb.Leaving() {
				continue // about to dock: retaking now would only move the focus
			}
			if bb.IsBusy() {
				// A task is driving another window (typing, clicking). Taking focus
				// back now would cut its keystrokes off; the code stays red or yellow
				// and focus is retaken once the task is done.
				continue
			}
			if focusHeld() {
				continue // probe 7b keeps the code red for a while (probe-focus)
			}
			if time.Since(lastRetake) < every {
				continue // the code is red already; retaking is tried every `every`
			}
			if idle > 0 && w32.IdleTime() < idle {
				continue // someone is working in this session: wait until they stop
			}
			lastRetake = time.Now()
			if err := w32.EnsureForeground(hwnd, time.Second); err != nil {
				rdpbridge.Logf("helper: could not retake focus: %v", err)
			}
		}
	}
}

// cornerPosition returns the top-left corner of a w x h window placed in one
// corner of the work area (the screen without the taskbar), with margin pixels
// from its edges.
func cornerPosition(corner string, work image.Rectangle, w, h, margin int) (int, int, error) {
	if w > work.Dx()-2*margin || h > work.Dy()-2*margin {
		return 0, 0, fmt.Errorf("billboard %dx%d does not fit a %dx%d work area", w, h, work.Dx(), work.Dy())
	}
	left, top := work.Min.X+margin, work.Min.Y+margin
	right, bottom := work.Max.X-w-margin, work.Max.Y-h-margin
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
		return errors.New("usage: goui remote <keygen|keyimport|ping|apps|snapshot|teams-snapshot|act|restart|plugin|edge|az|ps|cmd|ctx|adf|dbx|blob|radar|fix|sql|recipe|job|disk|paste|update|keepalive|probe-input|wake-probe> [options]")
	}
	sub := args[0]
	if sub == "paste" {
		return cmdRemotePaste(args[1:])
	}
	if sub == "hub" {
		return cmdRemoteHub(args[1:])
	}
	if sub == "keepalive" {
		return cmdRemoteKeepAlive(args[1:])
	}
	if sub == "probe-input" {
		return cmdRemoteProbeInput(args[1:])
	}
	if sub == "wake-probe" {
		return cmdRemoteWakeProbe(args[1:])
	}
	if sub == "az" || sub == "ps" || sub == "cmd" || sub == "ctx" || sub == "adf" || sub == "dbx" || sub == "blob" || sub == "sql" || sub == "radar" || sub == "fix" || sub == "recipe" || sub == "job" || sub == "disk" || sub == "update" {
		return cmdRemoteShell(sub, args[1:])
	}
	if sub == "keygen" || sub == "keyimport" {
		return cmdRemoteKey(sub, args[1:], systemKeyHost(), os.Stdout)
	}
	switch sub {
	case "ping", "apps", "snapshot", "teams-snapshot", "act", "restart", "teams", "edge", "plugin":
	default:
		return fmt.Errorf("unknown remote subcommand %q", sub)
	}
	flagArgs := args[1:]
	var teamsSub string
	if sub == "teams" {
		if len(args) < 2 {
			return errors.New("usage: goui remote teams <status|chats|teams|channels|open|read|read-team|find-team|scroll|search|clear-search|snapshot> [options]")
		}
		teamsSub = args[1]
		flagArgs = args[2:]
	}
	// goui remote plugin <name> [goui flags] [--] <program arguments>
	// goui remote edge   [goui flags] [--] <edgeai arguments>   (plugin "edge")
	var pluginName string
	var pluginArgs []string
	var edgeProfile string // -edgeai-profile / -ep: the profile this call is for
	var pluginForce bool   // -force: edge clone runs again even if the profile exists
	if sub == "edge" || sub == "plugin" {
		rest := args[1:]
		pluginName = "edge"
		if sub == "plugin" {
			if len(rest) < 1 {
				return errors.New("usage: goui remote plugin <name> [options] [--] <arguments>   e.g. goui remote plugin edge tabs  (see: goui plugins)")
			}
			pluginName, rest = rest[0], rest[1:]
		}
		// A profile flag in front needs no "--": goui remote edge -ep work tabs
		for len(rest) > 0 {
			name, val, hasVal := strings.Cut(strings.TrimLeft(rest[0], "-"), "=")
			if !strings.HasPrefix(rest[0], "-") || (name != "ep" && name != "edgeai-profile") {
				break
			}
			if hasVal {
				edgeProfile, rest = val, rest[1:]
			} else if len(rest) >= 2 {
				edgeProfile, rest = rest[1], rest[2:]
			} else {
				return fmt.Errorf("goui remote %s: -%s needs a profile name", sub, name)
			}
		}
		if len(rest) == 0 {
			return fmt.Errorf("usage: goui remote %s [options] [--] <arguments>   e.g. goui remote edge tabs", sub)
		}
		flagArgs, pluginArgs = rest, nil
		for i, a := range rest {
			if a == "--" {
				flagArgs, pluginArgs = rest[:i], rest[i+1:]
				break
			}
		}
		if pluginArgs == nil {
			flagArgs, pluginArgs = nil, rest
		}
		if len(pluginArgs) == 0 {
			return fmt.Errorf("goui remote %s: no arguments after --", sub)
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
	fs.StringVar(&edgeProfile, "edgeai-profile", edgeProfile, "edge/plugin: which profile this call is for (overrides the helper's default)")
	fs.StringVar(&edgeProfile, "ep", edgeProfile, "same as -edgeai-profile")
	if sub == "edge" || sub == "plugin" {
		fs.BoolVar(&pluginForce, "force", false, "edge clone: clone the profile again even if it already exists")
	}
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
	applyLinkFlags := addLinkFlags(fs)
	inputOptions := addInputFlags(fs)
	fs.StringVar(&teamsChat, "chat", "", "teams: chat, team or channel name or row ID")
	fs.IntVar(&teamsLimit, "limit", 50, "teams: maximum messages to return (0 = all)")
	fs.StringVar(&teamsDirection, "direction", "up", "teams scroll: up or down")
	fs.IntVar(&teamsSteps, "steps", 1, "teams scroll: number of scroll iterations")
	var teamsQuery, teamsTab, teamsFilter, teamsTeam, teamsChannel, teamsText, teamsInputMode string
	fs.StringVar(&teamsQuery, "query", "", "teams search: text to search for")
	fs.StringVar(&teamsTab, "tab", "Messages", "teams search: results tab (People, Messages, Files, Communities)")
	fs.StringVar(&teamsFilter, "filter", "all", "teams: all or owned")
	fs.StringVar(&teamsTeam, "team", "", "teams: team name")
	fs.StringVar(&teamsChannel, "channel", "", "teams: channel name")
	fs.StringVar(&teamsText, "text", "", "teams find: text to find")
	fs.StringVar(&teamsInputMode, "team-input-mode", "background", "teams directory navigation: background, auto, or foreground")
	if err := parseFlags(fs, flagArgs); err != nil {
		return err
	}
	stopVK, err := parseStopKey(stopKey)
	if err != nil {
		return err
	}
	call, err := planRemoteCall(sub, fs, remoteOpts{actForeground: actForeground, pluginName: pluginName, pluginArgs: pluginArgs, pluginForce: pluginForce, pluginProfile: edgeProfile, teamsSub: teamsSub, actAction: actAction, actName: actName, actType: actType, actValue: actValue, actNth: actNth, app: app, out: out, max: max})
	if err != nil {
		return err
	}
	resistance, err := applyLinkFlags()
	if err != nil {
		return err
	}
	input, err := inputOptions()
	if err != nil {
		return err
	}
	// The mode is decided once, at connect (auto falls back to the foreground
	// there, before any command exists), so the command is sent only once.
	return executeRemote(call, remoteConn{
		direct: direct, showStats: showStats, stopVK: stopVK, hwnd: hwnd,
		module: module, quiet: quiet, resistance: resistance,
		timeout: timeout, typeDelay: typeDelay,
		input: input,
	})
}

// addInputFlags registers -input and -technique, which every remote command
// shares (the shell commands too, so the MCP tools on them follow
// GOUI_REMOTE_INPUT), and returns a function that reads them once the flags
// are parsed.
func addInputFlags(fs *flag.FlagSet) func() (rdpbridge.HostOptions, error) {
	mode := fs.String("input", os.Getenv("GOUI_REMOTE_INPUT"), "input mode: background (default: post key/mouse messages while the session stays behind your windows), foreground (bring the session to the front and type real keystrokes) or auto (background, or foreground when background fails while connecting); env GOUI_REMOTE_INPUT")
	technique := fs.String("technique", "auto", "background input delivery (with -input background or auto): auto (probe lines pick focus, attach or sendtimeout when the helper echoes them; otherwise the last that worked, or focus), focus (WM_SETFOCUS), attach (AttachThreadInput+SetFocus), sendtimeout, post or char (WM_CHAR, known negative)")
	return func() (rdpbridge.HostOptions, error) {
		m, err := rdpbridge.ParseInputMode(*mode)
		if err != nil {
			return rdpbridge.HostOptions{}, fmt.Errorf("-input: %w", err)
		}
		t, err := rdpbridge.ParseInputTechnique(*technique)
		if err != nil {
			return rdpbridge.HostOptions{}, fmt.Errorf("-technique: %w", err)
		}
		return rdpbridge.HostOptions{Input: m, Technique: t}, nil
	}
}

// addLinkFlags registers -strict and -code-resistance, which every remote
// command shares (the shell commands too, so the MCP tools on them follow
// GOUI_STRICT and GOUI_CODE_RESISTANCE), and returns a function that applies
// them once the flags are parsed: it refuses an unknown resistance before
// anything connects, sets the strict guard (a process global that the hub
// request carries) and returns the resistance for remoteConn.
func addLinkFlags(fs *flag.FlagSet) func() (string, error) {
	resistance := fs.String("code-resistance", os.Getenv("GOUI_CODE_RESISTANCE"), "code error correction: low (default), medium or high; must match the helper; env GOUI_CODE_RESISTANCE")
	strict := fs.Bool("strict", envBool("GOUI_STRICT"), "never press Enter unless the remote screen was just verified; text typed into the wrong window is reverted with Ctrl+Z (env GOUI_STRICT)")
	return func() (string, error) {
		if _, err := visualcode.ParseResistance(*resistance); err != nil {
			return "", fmt.Errorf("-code-resistance: %w", err)
		}
		rdpbridge.SetStrict(*strict)
		return *resistance, nil
	}
}

// remoteConn is how a host command reaches the helper: through the hub (the usual
// way, the session is reused) or directly from this process.
type remoteConn struct {
	direct, showStats bool
	stopVK            uint16
	hwnd              uint64
	module, quiet     int
	resistance        string
	timeout           time.Duration
	timeoutSet        bool // the user passed -timeout; do not override it with a size-based default
	typeDelay         time.Duration
	input             rdpbridge.HostOptions
	helper            *string // when set, receives the helper's goui build (helperBuild)
}

// sizedTimeout is a conservative client deadline for moving or expanding `bytes`
// over the redirected drive: a base (connect, hashing, a possible restart) plus
// a pessimistic floor throughput, capped. It is only a default; an explicit
// -timeout always wins (remoteConn.timeoutSet). The numbers are deliberately
// generous and meant to be tuned once real throughput is profiled.
func sizedTimeout(bytes int64) time.Duration {
	const (
		base  = 2 * time.Minute
		floor = 256 << 10 // bytes/sec assumed on a loaded VM over the share
		limit = 30 * time.Minute
	)
	if bytes < 0 {
		bytes = 0
	}
	d := base + time.Duration(bytes/floor)*time.Second
	if d > limit {
		d = limit
	}
	return d
}

// withSizedTimeout raises c.timeout to a size-based default when the user did not
// set -timeout and the default is larger. A large upload or unpack no longer
// fails on the fixed 3-minute default.
func (c remoteConn) withSizedTimeout(bytes int64) remoteConn {
	if !c.timeoutSet {
		if t := sizedTimeout(bytes); t > c.timeout {
			c.timeout = t
		}
	}
	return c
}

// hubInputFields are the input settings of a hub request. Posted is still set
// for a hub from an older build, which reads only that: there auto runs as
// background, without the fallback.
func hubInputFields(o rdpbridge.HostOptions) (input string, posted bool, technique string) {
	return o.Input.String(), o.Input != rdpbridge.InputForeground, o.Technique.String()
}

// executeRemote sends one planned call to the helper and prints the reply.
func executeRemote(call remoteCall, c remoteConn) error {
	rdpbridge.SetTypeDelay(c.typeDelay)
	if !c.direct {
		input, posted, technique := hubInputFields(c.input)
		return runViaHub(call, hubRequest{
			TimeoutMs: int(c.timeout / time.Millisecond), Hwnd: c.hwnd, Module: c.module, Quiet: c.quiet,
			Resistance: c.resistance, Input: input, Posted: posted, Strict: rdpbridge.StrictEnabled(),
			Technique: technique, TypeDelayMs: float64(c.typeDelay) / float64(time.Millisecond),
		}, c.showStats, c.helper)
	}
	if rdpbridge.IsStreamOp(call.op) {
		return errors.New("-stream needs the hub (it forwards stdin to the running command); do not use -direct")
	}
	aud := startRemoteAudit(call.op)
	err := executeDirect(call, c, aud)
	aud.done(err)
	return err
}

// executeDirect runs one command without the hub (-direct).
func executeDirect(call remoteCall, c remoteConn, aud *remoteAudit) error {
	key, err := linkKey()
	if err != nil {
		return err
	}
	session, err := findSession(uintptr(c.hwnd))
	if err != nil {
		return err
	}
	input := rdpbridge.FindInputWindow(session)
	if input == 0 {
		return errors.New("remote session input window not found; is the session open and not minimized?")
	}

	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()
	go pauseHotkey(ctx)
	go emergencyStop(ctx, c.stopVK, false)
	resistance, err := visualcode.ParseResistance(c.resistance)
	if err != nil {
		return err
	}
	params, err := rdpbridge.CodeParams(c.module, c.quiet, resistance)
	if err != nil {
		return err
	}
	if rec, rerr := rdpbridge.StartRecorder("host"); rerr == nil {
		defer rec.Stop()
	}
	if c.showStats {
		defer func() { fmt.Fprint(os.Stderr, rdpbridge.Stats.Report()) }()
	}
	sess, err := rdpbridge.ConnectHost(ctx, session, input, key, params, c.input)
	if err != nil {
		return err
	}
	defer sess.Close()
	aud.connected(session, sess)
	note := helperNote(helperBuild(sess), buildCommit())
	if c.showStats {
		input, fallback, technique := sessionInputFields(sess)
		fmt.Fprintf(os.Stderr, "goui: connected%s\n", inputNote(hubReply{Input: input, Fallback: fallback, Technique: technique}))
		if note != "" {
			fmt.Fprintf(os.Stderr, "goui: %s\n", note)
		}
	}
	if c.helper != nil {
		*c.helper = helperBuild(sess)
	}
	if err := checkHelperOffers(sess, call.op); err != nil {
		return withHelperNote(err, note)
	}
	res, err := callOK(ctx, sess, call.op, call.arg)
	if err != nil {
		return withHelperNote(err, note)
	}
	return call.render(res, session)
}

// withHelperNote adds the helper-build note to an error, as runViaHub does.
func withHelperNote(err error, note string) error {
	if note == "" {
		return err
	}
	return fmt.Errorf("%w (%s)", err, note)
}

// callRemoteData sends one planned call and returns the helper's reply instead of
// printing it (a poll has no output of its own).
func callRemoteData(call remoteCall, c remoteConn) ([]byte, error) {
	var data []byte
	call.render = func(b []byte, _ uintptr) error {
		data = append([]byte(nil), b...)
		return nil
	}
	if err := executeRemote(call, c); err != nil {
		return nil, err
	}
	return data, nil
}

// checkHelperOffers refuses a shell operation when the helper did not say it
// serves them, before anything is typed for it.
func checkHelperOffers(sess *rdpbridge.HostSession, op uint8) error {
	if rdpbridge.IsShellOp(op) && sess.HelperHello().Caps&rdpbridge.HelloCapShell == 0 {
		return errShellNotOffered
	}
	if rdpbridge.IsDiskOp(op) && sess.HelperHello().Caps&rdpbridge.HelloCapDisk == 0 {
		return errDiskNotOffered
	}
	return nil
}

var errShellNotOffered = errors.New("the helper does not serve shell commands: start it with -shell az (or az,ps; see docs/shell.md); an older goui build on the remote also answers this way")

// findSession finds the session window every command connects through; the
// tests swap it (nolive_test.go) so that none of them reaches a real session.
var findSession = findSessionWindow

// findSessionWindow returns hwnd when given, otherwise the first visible remote
// desktop session.
func findSessionWindow(hwnd uintptr) (uintptr, error) {
	if hwnd != 0 {
		if p := remotedesktop.SessionBlocker(hwnd); p != nil {
			detail := p.Text
			if detail == "" {
				detail = p.Title
			}
			return 0, fmt.Errorf("remote session is %s: %s", p.State, detail)
		}
		if state, ok := queuedRemoteStateForSession(w32.WindowCaption(hwnd), 4*time.Second); ok && state == "locked" {
			return 0, errors.New("remote session is locked; unlock the remote desktop screen before using goui")
		}
		if state, ok := remotedesktop.ScreenState(hwnd); ok && state == "locked" {
			return 0, errors.New("remote session screen is locked; unlock it before using goui")
		}
		return hwnd, nil
	}
	// The session windows are found directly: the Remote Desktop Connection
	// dialog does not have to be open.
	if sessions := remotedesktop.VisibleSessions(); len(sessions) > 0 {
		if p := sessions[0].Prompt; p != nil {
			detail := p.Text
			if detail == "" {
				detail = p.Title
			}
			return 0, fmt.Errorf("remote session is %s: %s", p.State, detail)
		}
		if state, ok := queuedRemoteStateForSession(sessions[0].Title, 4*time.Second); ok && state == "locked" {
			return 0, errors.New("remote session is locked; unlock the remote desktop screen before using goui")
		}
		if state, ok := remotedesktop.ScreenState(uintptr(sessions[0].HWND)); ok && state == "locked" {
			return 0, errors.New("remote session screen is locked; unlock it before using goui")
		}
		return uintptr(sessions[0].HWND), nil
	}
	if st, err := remotedesktop.ReadStatus(0); err == nil && st.Prompt != nil {
		return 0, fmt.Errorf("remote session is %s: %s", st.Prompt.State, st.Prompt.Text)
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

// Default code geometry for the optical link: 6 px modules and a 2 module quiet
// zone, a 216 px picture. The host takes the module size from the screen, so it
// also reads a helper with the older 12 px default.
const (
	defaultCodeModule = 6
	defaultCodeQuiet  = 2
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
var remoteTeamsSubs = map[string]bool{
	"status": true, "chats": true, "teams": true, "channels": true,
	"open": true, "read": true, "read-team": true, "find-team": true,
	"scroll": true, "search": true, "clear-search": true, "snapshot": true, "windows": true,
}

// logPlugins notes at helper start which plugins can be used, so a missing
// install or an opt-in that is off shows up in the log before the first command.
// setupPluginMenu adds a "Plugins" (restart plugins) button to the billboard. Clicking it
// opens a row with "All" and one entry per installed plugin that has a hub which
// can be stopped, so a hub left in a bad state can be replaced from inside the
// session, one plugin or all of them.
func setupPluginMenu(bb *rdpbridge.Billboard) {
	type target struct {
		name string
		m    *plugin.Manifest
		exe  string
	}
	var targets []target
	reg := registry()
	for _, name := range reg.Names() {
		m, err := reg.Get(name)
		if err != nil || m.Hub == nil || len(m.Hub.Stop) == 0 || m.Disabled() {
			continue
		}
		if exe, err := m.FindExe(pluginExe[name]); err == nil {
			targets = append(targets, target{name, m, exe})
		}
	}
	if len(targets) == 0 {
		return
	}
	var busy atomic.Bool
	restart := func(ts []target) func() {
		return func() {
			if !busy.CompareAndSwap(false, true) {
				return
			}
			defer busy.Store(false)
			bb.SetBusy(true) // the code turns yellow: the host does not type meanwhile
			defer bb.SetBusy(false)
			for _, t := range ts {
				rdpbridge.Logf("helper: restarting plugin %s", t.name)
				if err := t.m.RestartHub(context.Background(), t.exe); err != nil {
					rdpbridge.Logf("helper: restart %s failed: %v", t.name, err)
					continue
				}
				if port, ok := t.m.Alive(); ok {
					rdpbridge.Logf("helper: plugin %s restarted, hub on port %d", t.name, port)
				} else {
					rdpbridge.Logf("helper: plugin %s restarted", t.name)
				}
			}
		}
	}
	items := []rdpbridge.MenuItem{}
	if len(targets) > 1 {
		items = append(items, rdpbridge.MenuItem{Label: "All", Run: restart(targets)})
	}
	for _, t := range targets {
		items = append(items, rdpbridge.MenuItem{Label: t.name, Run: restart([]target{t})})
	}
	bb.SetMenuButton("Plugins", items)
}

// setEdgeProfile is the -edgeai-profile / -ep flag of the helper.
func setEdgeProfile(v string) error {
	if !plugin.ValidProfile(v) {
		return fmt.Errorf("-edgeai-profile: %q is not a valid profile name", v)
	}
	pluginProfile["edge"] = v
	return nil
}

func logPlugins() {
	reg := registry()
	for _, name := range reg.Names() {
		m, _ := reg.Get(name)
		var caps []string
		for c := range pluginAllow[name] {
			caps = append(caps, c)
		}
		sort.Strings(caps)
		on := "no opt-ins"
		if len(caps) > 0 {
			on = "opt-ins on: " + strings.Join(caps, ", ")
		}
		if d := pluginProfile[name]; d != "" {
			on += "; default profile " + d
		}
		exe, err := m.FindExe(pluginExe[name])
		switch {
		case err != nil:
			rdpbridge.Logf("plugin %s: program not found, unavailable (%s)", name, on)
		case m.Hub == nil:
			rdpbridge.Logf("plugin %s: %s (%s)", name, filepath.Base(exe), on)
		default:
			if port, ok := m.Alive(); ok {
				rdpbridge.Logf("plugin %s: hub found on port %d (%s; %s)", name, port, filepath.Base(exe), on)
			} else if pluginAutoStart {
				rdpbridge.Logf("plugin %s: %s found, hub not running; it starts on first use (%s)", name, filepath.Base(exe), on)
			} else {
				rdpbridge.Logf("plugin %s: %s found, hub not running and -plugin-start is off (%s)", name, filepath.Base(exe), on)
			}
		}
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
		return nil, fmt.Errorf("teams subcommand not available remotely (writes require local confirmation; allowed: status, chats, teams, channels, open, read, read-team, find-team, scroll, search, clear-search, snapshot, windows)")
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

// restarting is set once a replacement helper has been started.
var restarting atomic.Bool

// hostDoneWait waits until the host has stopped typing into this helper's
// billboard; runHelper sets it once there is one.
var hostDoneWait = func() {}

// restartHelper starts a fresh helper process with the same arguments and exits
// this one after `after`, so a reply or a click has time to finish, and not
// before the host is done typing (hostDoneWait).
func restartHelper(after time.Duration) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find helper executable: %w", err)
	}
	cmd := goexec.Command(exe, os.Args[1:]...)
	// The new helper waits for this one to exit before it looks for others.
	cmd.Env = append(os.Environ(), envReplaces+"="+strconv.Itoa(os.Getpid()))
	if !restarting.CompareAndSwap(false, true) {
		return nil // a second click while the first restart is under way
	}
	if err := cmd.Start(); err != nil {
		restarting.Store(false)
		return fmt.Errorf("start new helper: %w", err)
	}
	go func() {
		time.Sleep(after)
		hostDoneWait()
		os.Exit(0)
	}()
	return nil
}

// showLogOnBoard mirrors every log line onto the billboard (the last 5 lines,
// small text, under the code) as well as stderr.
// helperLogLines is how many log lines -debug shows under the code.
const helperLogLines = 5

func showLogOnBoard(bb *rdpbridge.Billboard) {
	bb.EnableLog(helperLogLines)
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
