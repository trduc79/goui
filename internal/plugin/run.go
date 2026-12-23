package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"goui/internal/envx"
)

// expand resolves $EXEDIR, %VAR% and a leading ~ in a manifest path.
func expand(p string) string {
	if exe, err := os.Executable(); err == nil {
		p = strings.ReplaceAll(p, "$EXEDIR", filepath.Dir(exe))
	}
	for {
		i := strings.IndexByte(p, '%')
		if i < 0 {
			break
		}
		j := strings.IndexByte(p[i+1:], '%')
		if j < 0 {
			break
		}
		// envx so a variable set after the helper started is still found.
		v, _, _ := envx.Lookup(p[i+1 : i+1+j])
		p = p[:i] + v + p[i+j+2:]
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[1:])
		}
	}
	return filepath.FromSlash(p)
}

// FindExe locates the program: the explicit path, the manifest's environment
// variable, its folders, then PATH when the manifest says so.
func (m *Manifest) FindExe(explicit string) (string, error) {
	isFile := func(p string) bool {
		st, err := os.Stat(p)
		return err == nil && !st.IsDir()
	}
	if explicit != "" && isFile(explicit) {
		return explicit, nil
	}
	if m.Exe.Env != "" {
		if p, _, ok := envx.Lookup(m.Exe.Env); ok && isFile(p) {
			return p, nil
		}
	}
	for _, d := range m.Exe.Dirs {
		for _, n := range m.Exe.Names {
			if p := filepath.Join(expand(d), n); isFile(p) {
				return p, nil
			}
		}
	}
	if m.Exe.OnPath {
		for _, n := range m.Exe.Names {
			if p, err := exec.LookPath(n); err == nil {
				return p, nil
			}
		}
	}
	return "", fmt.Errorf("%s: program not found (set %s or pass -plugin-exe %s=<path>; looked in PATH and %d folders)", m.Name, m.Exe.Env, m.Name, len(m.Exe.Dirs))
}

func (h *HubSpec) stateDir() string {
	if h.StateDirEnv != "" {
		if d, _, ok := envx.Lookup(h.StateDirEnv); ok {
			return d
		}
	}
	return expand(h.StateDir)
}

// StateDir is the folder the plugin's hub keeps its state in (its orchestrator
// file, profiles, logs), or empty when the plugin has no hub. The
// state_dir_env variable overrides the manifest's state_dir.
func (m *Manifest) StateDir() string {
	if m.Hub == nil {
		return ""
	}
	return m.Hub.stateDir()
}

// Alive reports whether the plugin's hub answers: it reads the port the hub
// published and connects to it on loopback. It never reads a token.
func (m *Manifest) Alive() (port int, ok bool) {
	if m.Hub == nil {
		return 0, true
	}
	b, err := os.ReadFile(filepath.Join(m.Hub.stateDir(), m.Hub.StateFile))
	if err != nil {
		return 0, false
	}
	var st map[string]json.RawMessage
	if json.Unmarshal(b, &st) != nil {
		return 0, false
	}
	port, err = strconv.Atoi(strings.TrimSpace(string(st[m.Hub.PortKey])))
	if err != nil || port <= 0 || port > 65535 {
		return 0, false
	}
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), time.Second)
	if err != nil {
		return port, false
	}
	c.Close()
	return port, true
}

// errDisabled refuses work for a plugin the operator turned off.
func (m *Manifest) errDisabled() error {
	if !m.Disabled() {
		return nil
	}
	return fmt.Errorf("%s is disabled (enable it in the portal: goui dashboard)", m.Name)
}

// Ensure makes sure the hub is up: used as it is when it answers, started with
// the manifest's start arguments when it does not. It reports whether it started
// it.
func (m *Manifest) Ensure(ctx context.Context, exe string) (started bool, err error) {
	if err := m.errDisabled(); err != nil {
		return false, err
	}
	if m.Hub == nil {
		return false, nil
	}
	if _, ok := m.Alive(); ok {
		return false, nil
	}
	timeout := 60 * time.Second
	if d, err := time.ParseDuration(m.Hub.StartTimeout); err == nil && d > 0 {
		timeout = d
	}
	sctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(sctx, exe, m.Hub.Start...)
	hide(cmd)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return false, fmt.Errorf("start %s hub: %w: %s", m.Name, err, firstLine(out.String()))
	}
	for i := 0; i < 20; i++ {
		if _, ok := m.Alive(); ok {
			return true, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return false, fmt.Errorf("%s hub did not come up after start", m.Name)
}

// RestartHub stops the plugin's hub with the manifest's stop arguments, waits for
// it to go away, and starts it again. It is for the helper's "Restart plugins"
// button, so a hub left in a bad state can be replaced from inside the session.
// A hub that was not running is just started.
func (m *Manifest) RestartHub(ctx context.Context, exe string) error {
	if err := m.errDisabled(); err != nil {
		return err
	}
	if m.Hub == nil {
		return fmt.Errorf("%s has no hub to restart", m.Name)
	}
	if len(m.Hub.Stop) == 0 {
		return fmt.Errorf("%s: the manifest has no hub stop command", m.Name)
	}
	if _, ok := m.Alive(); ok {
		sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		cmd := exec.CommandContext(sctx, exe, m.Hub.Stop...)
		hide(cmd)
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		err := cmd.Run()
		cancel()
		if err != nil {
			return fmt.Errorf("stop %s hub: %w: %s", m.Name, err, firstLine(out.String()))
		}
		gone := false
		// The stop command may have to be scheduled behind the whole test
		// suite on a slow machine, so wait generously, bounded by ctx.
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			if _, ok := m.Alive(); !ok {
				gone = true
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
		}
		if !gone {
			return fmt.Errorf("%s hub still answers 30 s after stop", m.Name)
		}
	}
	_, err := m.Ensure(ctx, exe)
	return err
}

// RunOptions control one run.
type RunOptions struct {
	// AutoStart starts the hub when it is not running.
	AutoStart bool
	// Caps are the enabled capabilities of this plugin.
	Caps map[string]bool
	// Profile is the profile this command is for. Empty means the program's own
	// choice (its environment, or the only profile when there is just one).
	Profile string
}

var profileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._ -]{0,63}$`)

// ValidProfile reports whether name is a safe profile name: it cannot start with
// a dash, so it can never be taken for a flag.
func ValidProfile(name string) bool { return profileName.MatchString(name) }

// withProfile adds the manifest's profile flag and the profile to args, unless the
// command already names a profile or never takes one.
func (m *Manifest) withProfile(args []string, profile string) []string {
	if profile == "" || m.ProfileFlag == "" || len(args) == 0 {
		return args
	}
	for _, c := range m.NoProfile {
		if args[0] == c {
			return args
		}
	}
	for _, a := range args {
		if a == m.ProfileFlag || strings.HasPrefix(a, m.ProfileFlag+"=") {
			return args
		}
	}
	return append(append([]string(nil), args...), m.ProfileFlag, profile)
}

// callTrace collects what Run measured, for Stats.
type callTrace struct {
	checked   bool // the manifest accepted the call, so its command name is safe to record
	hubWait   time.Duration
	truncated bool
}

// Run checks args against the manifest, makes sure the hub is up, runs the
// program and returns its output, cut to the manifest's MaxOutput. Every call
// that passes the check is recorded in Stats.
func (m *Manifest) Run(ctx context.Context, exe string, args []string, o RunOptions) ([]byte, error) {
	var tr callTrace
	t0 := time.Now()
	out, err := m.run(ctx, exe, args, o, &tr)
	if tr.checked && len(args) > 0 {
		Stats.Record(CallStat{
			Plugin:    m.Name,
			Command:   args[0],
			Duration:  time.Since(t0),
			HubWait:   tr.hubWait,
			OutBytes:  len(out),
			Truncated: tr.truncated,
			Err:       err != nil,
			Timeout:   err != nil && ctx.Err() != nil,
		})
	}
	return out, err
}

func (m *Manifest) run(ctx context.Context, exe string, args []string, o RunOptions, tr *callTrace) ([]byte, error) {
	if err := m.errDisabled(); err != nil {
		return nil, err
	}
	if err := m.Check(args, o.Caps); err != nil {
		return nil, err
	}
	tr.checked = true
	if o.Profile != "" && !ValidProfile(o.Profile) {
		return nil, fmt.Errorf("%s: %q is not a valid profile name (letters, digits, space, . _ -; at most 64)", m.Name, o.Profile)
	}
	args = m.withProfile(args, o.Profile)
	if m.Hub != nil {
		h0 := time.Now()
		if o.AutoStart {
			if _, err := m.Ensure(ctx, exe); err != nil {
				tr.hubWait = time.Since(h0)
				return nil, err
			}
		} else if _, ok := m.Alive(); !ok {
			tr.hubWait = time.Since(h0)
			return nil, fmt.Errorf("%s hub is not running and starting it is off", m.Name)
		}
		tr.hubWait = time.Since(h0)
	}
	limit := m.MaxOutput
	if limit <= 0 {
		limit = 64 << 10
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	hide(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	out := stdout.Bytes()
	if len(out) > limit {
		out = append(out[:limit:limit], []byte("\n[truncated]")...)
		tr.truncated = true
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%s %s did not finish: %w", m.Name, args[0], ctx.Err())
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return nil, fmt.Errorf("%s %s: %v: %s", m.Name, args[0], err, firstLine(msg))
	}
	return out, nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}
