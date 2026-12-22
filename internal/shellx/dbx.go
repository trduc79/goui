package shellx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// The Databricks family reads through the Databricks CLI with a login profile,
// like the az family reads through az: an external program that keeps its own
// credentials. goui never sees a Databricks token.
//
// The helper always injects --profile <name> -o json, refuses any argument that
// could override the profile or carry a credential, scrubs the ambient
// Databricks and ARM variables from the child's environment, and only runs a
// fixed list of read commands. A login that expired is reported as such, with
// no token text.
//
//	GOUI_DBX_PROD_PROFILE=prod                                  # profile in ~/.databrickscfg
//	GOUI_DBX_PROD_HOST=adb-1234567890.7.azuredatabricks.net     # to match runPageUrl hosts

// DbxProfile is one workspace alias: the CLI profile and the workspace host.
type DbxProfile struct {
	Profile string
	Host    string
}

var (
	dbxAliasRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,23}$`)
	dbxHostRe  = regexp.MustCompile(`^[A-Za-z0-9.-]+$`)
)

// LoadDbxProfiles reads GOUI_DBX_<ALIAS>_PROFILE and GOUI_DBX_<ALIAS>_HOST.
func LoadDbxProfiles(environ []string) (map[string]DbxProfile, error) {
	const prefix = "GOUI_DBX_"
	out := map[string]DbxProfile{}
	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !strings.HasPrefix(strings.ToUpper(k), prefix) {
			continue
		}
		rest := strings.ToUpper(k)[len(prefix):]
		var alias, field string
		switch {
		case strings.HasSuffix(rest, "_PROFILE"):
			alias, field = strings.TrimSuffix(rest, "_PROFILE"), "profile"
		case strings.HasSuffix(rest, "_HOST"):
			alias, field = strings.TrimSuffix(rest, "_HOST"), "host"
		default:
			continue
		}
		alias = strings.ToLower(alias)
		if !dbxAliasRe.MatchString(alias) {
			return nil, fmt.Errorf("GOUI_DBX_%s_*: the alias must be letters, digits and _ and start with a letter (at most 24)", strings.ToUpper(alias))
		}
		p := out[alias]
		switch field {
		case "profile":
			p.Profile = strings.TrimSpace(v)
		case "host":
			p.Host = strings.TrimSpace(v)
		}
		out[alias] = p
	}
	for a, p := range out {
		if p.Profile == "" {
			return nil, fmt.Errorf("GOUI_DBX_%s_PROFILE is not set", strings.ToUpper(a))
		}
		if p.Host != "" && !dbxHostRe.MatchString(p.Host) {
			return nil, fmt.Errorf("GOUI_DBX_%s_HOST is not a host name", strings.ToUpper(a))
		}
	}
	return out, nil
}

// ProfileForHost finds the alias whose workspace a runPageUrl host names.
func ProfileForHost(profiles map[string]DbxProfile, host string) (string, bool) {
	for a, p := range profiles {
		if p.Host != "" && strings.EqualFold(p.Host, host) {
			return a, true
		}
	}
	return "", false
}

// dbxAllow is the fixed command list: group -> read verbs.
var dbxAllow = map[string]string{
	"version":      "version",
	"jobs":         "get-run get-run-output list-runs get list",
	"clusters":     "get events",
	"workspace":    "export",
	"current-user": "me",
	"api":          "get",
}

// dbxDenyGroups are refused whatever the list says.
var dbxDenyGroups = map[string]bool{
	"auth": true, "configure": true, "secrets": true, "tokens": true,
	"token-management": true, "bundle": true, "sync": true, "labs": true,
	"ssh": true, "experimental": true, "completion": true,
}

// dbxWriteVerbs are refused even if a group ever lists them.
var dbxWriteVerbs = map[string]bool{
	"create": true, "update": true, "delete": true, "run-now": true,
	"submit": true, "cancel-run": true, "repair-run": true, "start": true,
	"restart": true, "edit": true, "import": true,
}

// dbxRefusedFlags are set by the helper (or carry a credential): never accepted
// from the caller.
var dbxRefusedFlags = map[string]bool{
	"--profile": true, "-p": true, "--host": true, "--token": true,
	"--client-id": true, "--client-secret": true, "--account-id": true,
}

// CheckDbx reports why a Databricks CLI argument list may not run, or nil. It is
// pure, so the host can check before typing anything.
func CheckDbx(args []string) error {
	if len(args) == 0 {
		return errors.New("dbx: no command given")
	}
	if len(args) > 64 {
		return errors.New("dbx: more than 64 arguments")
	}
	for _, a := range args {
		if hasControl(a) {
			return errors.New("dbx: an argument has a control character")
		}
		if strings.HasPrefix(a, "-") {
			name := a
			if i := strings.IndexByte(a, '='); i >= 0 {
				name = a[:i]
			}
			if dbxRefusedFlags[name] {
				return fmt.Errorf("dbx: %s is set by the helper, not by the caller", name)
			}
		}
	}
	// The command words come before the first flag; values may follow them.
	var path []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			break
		}
		path = append(path, a)
	}
	if len(path) == 0 {
		return errors.New("dbx: the command comes first (for example: jobs get-run 123)")
	}
	group := path[0]
	if dbxDenyGroups[group] {
		return fmt.Errorf("dbx: the %q group is never allowed", group)
	}
	if group == "api" {
		if len(path) < 2 || path[1] != "get" {
			return errors.New("dbx: only api get is allowed")
		}
		return nil
	}
	verbs, ok := dbxAllow[group]
	if !ok {
		return fmt.Errorf("dbx: %q is not an allowed command", group)
	}
	if len(path) == 1 {
		if group == "version" {
			return nil
		}
		return fmt.Errorf("dbx: %s needs one of: %s", group, verbs)
	}
	verb := path[1]
	if dbxWriteVerbs[verb] {
		return fmt.Errorf("dbx: %q changes something and is never allowed", verb)
	}
	for _, v := range strings.Fields(verbs) {
		if v == verb {
			return nil
		}
	}
	return fmt.Errorf("dbx: %s %s is not allowed (have: %s)", group, verb, verbs)
}

// dbxArgs checks the command and appends the helper's own flags.
func dbxArgs(args []string, profile string) ([]string, error) {
	if err := CheckDbx(args); err != nil {
		return nil, err
	}
	out := append([]string(nil), args...)
	return append(out, "--profile", profile, "-o", "json"), nil
}

// dbxEnvDropped are removed from the child so nothing can override the profile.
var dbxEnvDropped = map[string]bool{
	"DATABRICKS_TOKEN": true, "DATABRICKS_HOST": true, "DATABRICKS_CLIENT_ID": true,
	"DATABRICKS_CLIENT_SECRET": true, "DATABRICKS_CONFIG_PROFILE": true,
}

// dbxEnv scrubs the ambient credentials and adds the quiet, no-telemetry flags.
func dbxEnv(base []string) []string {
	out := make([]string, 0, len(base)+2)
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		up := strings.ToUpper(k)
		if dbxEnvDropped[up] || strings.HasPrefix(up, "ARM_") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "DATABRICKS_CLI_DO_NOT_TRACK=1", "NO_COLOR=1")
}

// dbxLoginRe are the CLI's ways of saying "the login is gone".
var dbxLoginRe = []*regexp.Regexp{
	regexp.MustCompile(`(?i)databricks auth login`),
	regexp.MustCompile(`(?i)invalid_grant`),
	regexp.MustCompile(`(?i)refresh token.*(expired|invalid|revoked)`),
	regexp.MustCompile(`(?i)(cannot|failed to) get token`),
	regexp.MustCompile(`(?i)no valid (credential|token)`),
}

// mapDbxError turns the CLI's stderr into a short error. An expired login says
// so; nothing else keeps a token or a query string.
func mapDbxError(stderr, alias string) error {
	for _, re := range dbxLoginRe {
		if re.MatchString(stderr) {
			return fmt.Errorf("databricks profile for %q needs a login on the remote (run: databricks auth login --profile <name>)", alias)
		}
	}
	return fmt.Errorf("dbx: %s", shorten(Redact(strings.TrimSpace(stderr)), 300))
}

// dbxExec runs the CLI; tests replace it.
type dbxExec func(ctx context.Context, exe string, args, env []string) (procResult, error)

// DbxRunner runs one Databricks CLI command under the rules.
type DbxRunner struct {
	Exe     string // default "databricks"
	Profile DbxProfile
	Alias   string
	Exec    dbxExec
	Timeout time.Duration // default 60s
}

// Run checks the command, injects the profile, scrubs the environment and runs it.
func (r *DbxRunner) Run(ctx context.Context, baseEnv []string, args []string) (procResult, error) {
	argv, err := dbxArgs(args, r.Profile.Profile)
	if err != nil {
		return procResult{}, err
	}
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	exe := r.Exe
	if exe == "" {
		exe = "databricks"
	}
	run := r.Exec
	if run == nil {
		run = execDbx
	}
	res, err := run(cctx, exe, argv, dbxEnv(baseEnv))
	if err != nil {
		return res, err
	}
	if res.Exit != 0 {
		return res, mapDbxError(res.Stderr, r.Alias)
	}
	return res, nil
}

// execDbx is the real runner: an argv array (never a shell), stdin closed.
func execDbx(ctx context.Context, exe string, args, env []string) (procResult, error) {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = env
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	res := procResult{Stdout: out.Bytes(), Stderr: errb.String()}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			res.Exit = ee.ExitCode()
			return res, nil
		}
		return res, err
	}
	return res, nil
}
