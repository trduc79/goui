package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"goui/internal/shellx"
)

// The -debug command-line flag of the helper turns on every optional capability
// (GOUI_DEBUG alone only turns logging on). This file decides what that means:
// resolveDebug is pure, gatherDebugInput reads the machine for it.

// debugAllFamilies is what -debug serves when -shell and GOUI_SHELL are unset.
var debugAllFamilies = []string{"az", "sql", "ps", "cmd"}

// debugInput is the helper's settings as the flags and the environment left
// them, and what is configured on the machine.
type debugInput struct {
	explicit map[string]bool // flags given on the command line

	shell    string // -shell (default GOUI_SHELL)
	adfWrite bool   // -shell-adf-write
	adfRest  bool   // -shell-adf-rest
	fixLease bool   // -fix lease

	disk       string // -disk (default GOUI_DISK)
	diskUpdate bool
	diskQueue  bool

	radar, rules, ssis string // -radar, -radar-rules, -ssis-outputs

	// radarDefault and rulesDefault are radar.json and rules.json next to
	// goui.exe, empty when there is no such file. rulesErr says why that
	// rules.json cannot be used.
	radarDefault string
	rulesDefault string
	rulesErr     error

	sqlServers int
	sqlErr     error
	fixAllowed int // entries of GOUI_FIX_LEASE_ALLOW
	blobs      int // entries of GOUI_BLOB_ALLOW
	workspaces int // GOUI_DBX_<ALIAS>_PROFILE

	caps   map[string][]string // every plugin's opt-in capabilities
	denied map[string]bool     // plugin:capability refused on the command line
}

// debugPlan is the settings to run with, and what to tell the operator.
type debugPlan struct {
	shell                 string
	adfWrite, fixLease    bool
	diskUpdate, diskQueue bool
	radar, rules          string
	allow                 []string // plugin:capability to turn on
	on, off               []string
}

// resolveDebug applies -debug to the settings. A flag or setting that was given
// wins; a setting that needs a value uses the configured one and is otherwise
// left off. It never makes up a folder, an allowlist or a target.
func resolveDebug(in debugInput) debugPlan {
	p := debugPlan{
		shell: in.shell, adfWrite: in.adfWrite, fixLease: in.fixLease,
		diskUpdate: in.diskUpdate, diskQueue: in.diskQueue,
		radar: in.radar, rules: in.rules,
	}
	on := func(s string) { p.on = append(p.on, s) }
	off := func(what, why string) { p.off = append(p.off, what+" ("+why+")") }

	// Shell families.
	if !in.explicit["shell"] && strings.TrimSpace(in.shell) == "" {
		var fams []string
		for _, f := range debugAllFamilies {
			switch {
			case f == "sql" && in.sqlErr != nil:
				off("-shell sql", in.sqlErr.Error())
			case f == "sql" && in.sqlServers == 0:
				off("-shell sql", "no GOUI_SQL_<ALIAS>_SERVER is set")
			default:
				fams = append(fams, f)
			}
		}
		p.shell = strings.Join(fams, ",")
		on("-shell " + p.shell)
	}
	fams, _ := lenientFamilies(p.shell)
	has := map[string]bool{}
	for _, f := range fams {
		has[f] = true
	}
	if strings.TrimSpace(in.shell) != "" || in.explicit["shell"] {
		var missing []string
		for _, f := range debugAllFamilies {
			if !has[f] {
				missing = append(missing, f)
			}
		}
		if len(missing) > 0 {
			off("-shell "+strings.Join(missing, ","), "-shell or GOUI_SHELL says which families are on")
		}
	}

	// adf write.
	switch {
	case in.explicit["shell-adf-write"]:
		if !p.adfWrite {
			off("-shell-adf-write", "set on the command line")
		}
	case p.adfWrite:
	case !has["az"]:
		off("-shell-adf-write", "needs the az family")
	case !in.adfRest:
		off("-shell-adf-write", "needs -shell-adf-rest")
	default:
		p.adfWrite = true
		on("-shell-adf-write")
	}

	// Lease fix.
	switch {
	case in.explicit["fix"]:
		if !p.fixLease {
			off("-fix lease", "set on the command line")
		}
	case !has["az"]:
		off("-fix lease", "needs the az family")
	case in.fixAllowed == 0:
		off("-fix lease", "GOUI_FIX_LEASE_ALLOW is not set")
	default:
		p.fixLease = true
		on("-fix lease")
	}

	// The recipes of az that only reach what is allowlisted.
	if has["az"] {
		if in.blobs == 0 {
			off("blob recipes", "GOUI_BLOB_ALLOW is not set")
		}
		if in.workspaces == 0 {
			off("dbx recipes", "no GOUI_DBX_<ALIAS>_PROFILE is set")
		}
	}

	// Disk path.
	if in.disk == "" {
		why := "no shared folder: set GOUI_DISK or -disk"
		off("-disk", why)
		if !p.diskUpdate {
			off("-disk-update", why)
		}
		if !p.diskQueue {
			off("-disk-queue", why)
		}
	} else {
		on("-disk (the configured shared folder)")
		for _, f := range []struct {
			name string
			v    *bool
		}{{"disk-update", &p.diskUpdate}, {"disk-queue", &p.diskQueue}} {
			switch {
			case in.explicit[f.name]:
				if !*f.v {
					off("-"+f.name, "set on the command line")
				}
			case !*f.v:
				*f.v = true
				on("-" + f.name)
			}
		}
	}

	// Radar watch and its reviewed files.
	switch {
	case in.explicit["radar"]:
		if p.radar == "" {
			off("-radar", "set on the command line")
		}
	case len(fams) == 0:
		off("-radar", "needs -shell")
	case in.radarDefault == "":
		off("-radar", "no radar.json next to goui.exe")
	default:
		p.radar = in.radarDefault
		on("-radar (radar.json next to goui.exe)")
	}
	switch {
	case in.explicit["radar-rules"]:
	case in.rulesDefault == "":
		off("-radar-rules", "no rules.json next to goui.exe; the built-in rules are used")
	case in.rulesErr != nil:
		off("-radar-rules", "rules.json next to goui.exe is not usable: "+in.rulesErr.Error())
	case len(fams) == 0:
		off("-radar-rules", "needs -shell")
	default:
		p.rules = in.rulesDefault
		on("-radar-rules (rules.json next to goui.exe)")
	}
	if !in.explicit["ssis-outputs"] && in.ssis == "" {
		off("-ssis-outputs", "it needs a reviewed map file: give the flag")
	}

	// Plugin capabilities.
	var names []string
	for name, caps := range in.caps {
		for _, c := range caps {
			names = append(names, name+":"+c)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		if in.denied[n] {
			off(n, "set on the command line")
			continue
		}
		p.allow = append(p.allow, n)
		on(n)
	}

	off("-disk-raw", "-debug keeps redaction")
	// -dock gives the key holder nothing and hides the log -debug shows.
	if !in.explicit["dock"] {
		off("-dock", "a window behaviour, not a capability: give the flag")
	}
	return p
}

// warning is the one line the helper logs at start.
func (p debugPlan) warning() string {
	list := func(s []string) string {
		if len(s) == 0 {
			return "nothing"
		}
		return strings.Join(s, ", ")
	}
	return fmt.Sprintf("WARNING: -debug turns on every optional capability for whoever holds the link key. ON: %s. OFF: %s.",
		list(p.on), strings.Join(p.off, "; "))
}

// gatherDebugInput fills in what the machine has configured.
func gatherDebugInput(in debugInput) debugInput {
	env := os.Environ()
	hosts, err := shellx.LoadSQLHosts(env)
	in.sqlServers, in.sqlErr = len(hosts), err
	// A bad allowlist stops the shell service, which reports it itself.
	if s, err := shellx.LoadBlobAllowNamed(env, "GOUI_FIX_LEASE_ALLOW"); err == nil {
		in.fixAllowed = len(s)
	}
	if s, err := shellx.LoadBlobAllow(env); err == nil {
		in.blobs = len(s)
	}
	if d, err := shellx.LoadDbxProfiles(env); err == nil {
		in.workspaces = len(d)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		if p := filepath.Join(dir, "radar.json"); isRegularFile(p) {
			in.radarDefault = p
		}
		if p := filepath.Join(dir, "rules.json"); isRegularFile(p) {
			in.rulesDefault = p
			if _, err := shellx.LoadRules(p); err != nil {
				// The reason goes to the log: no folder in it.
				in.rulesErr = fmt.Errorf("%s", strings.ReplaceAll(err.Error(), dir+string(filepath.Separator), ""))
			}
		}
	}
	reg := registry()
	in.caps = map[string][]string{}
	for _, name := range reg.Names() {
		if m, err := reg.Get(name); err == nil {
			for c := range m.Capabilities {
				in.caps[name] = append(in.caps[name], c)
			}
		}
	}
	return in
}

func isRegularFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

// optInFlag is the value of an older on/off spelling of -plugin-allow: it turns
// spec on, or with =false records that -debug must not turn it on either.
func optInFlag(spec string, denied map[string]bool) func(string) error {
	return func(v string) error {
		yes, err := strconv.ParseBool(v)
		if err != nil {
			return err
		}
		if !yes {
			denied[spec] = true
			return nil
		}
		delete(denied, spec)
		return allowPlugin(spec)
	}
}
