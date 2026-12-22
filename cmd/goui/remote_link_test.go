//go:build windows

package main

import (
	"flag"
	"io"
	"strings"
	"testing"

	"goui/internal/rdpbridge"
)

// shellSubcommands are the remote commands that cmdRemoteShell runs.
var shellSubcommands = []string{"az", "ps", "cmd", "ctx", "adf", "sql", "recipe", "job", "disk"}

// keepStrict restores the strict guard, a process global, when the test ends.
func keepStrict(t *testing.T) {
	t.Helper()
	was := rdpbridge.StrictEnabled()
	t.Cleanup(func() { rdpbridge.SetStrict(was) })
}

func parseLinkFlags(t *testing.T, args ...string) (string, error) {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	apply := addLinkFlags(fs)
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	return apply()
}

func TestAddLinkFlags(t *testing.T) {
	keepStrict(t)
	t.Setenv("GOUI_STRICT", "")
	t.Setenv("GOUI_CODE_RESISTANCE", "")
	rdpbridge.SetStrict(true)
	if r, err := parseLinkFlags(t); err != nil || r != "" || rdpbridge.StrictEnabled() {
		t.Fatalf("defaults: resistance %q, strict %v, %v; want empty (low), off", r, rdpbridge.StrictEnabled(), err)
	}
	if r, err := parseLinkFlags(t, "-strict", "-code-resistance", "medium"); err != nil || r != "medium" || !rdpbridge.StrictEnabled() {
		t.Fatalf("-strict -code-resistance medium: resistance %q, strict %v, %v", r, rdpbridge.StrictEnabled(), err)
	}
	// An unknown resistance is refused before anything is applied.
	if _, err := parseLinkFlags(t, "-strict=false", "-code-resistance", "bogus"); err == nil || !strings.Contains(err.Error(), "-code-resistance") {
		t.Fatalf("unknown -code-resistance: %v", err)
	}
	if !rdpbridge.StrictEnabled() {
		t.Fatal("a refused -code-resistance still changed the strict guard")
	}
}

// GOUI_STRICT and GOUI_CODE_RESISTANCE are the defaults of -strict and
// -code-resistance; the flags win over them.
func TestAddLinkFlagsReadsTheEnvironment(t *testing.T) {
	keepStrict(t)
	t.Setenv("GOUI_STRICT", "1")
	t.Setenv("GOUI_CODE_RESISTANCE", "medium")
	rdpbridge.SetStrict(false)
	if r, err := parseLinkFlags(t); err != nil || r != "medium" || !rdpbridge.StrictEnabled() {
		t.Fatalf("from the environment: resistance %q, strict %v, %v", r, rdpbridge.StrictEnabled(), err)
	}
	if r, err := parseLinkFlags(t, "-strict=false", "-code-resistance", "high"); err != nil || r != "high" || rdpbridge.StrictEnabled() {
		t.Fatalf("flags over the environment: resistance %q, strict %v, %v", r, rdpbridge.StrictEnabled(), err)
	}
}

// Every shell subcommand takes -strict and -code-resistance, and checks the
// resistance before it connects.
func TestShellCommandsTakeTheLinkFlags(t *testing.T) {
	keepStrict(t)
	t.Setenv("GOUI_STRICT", "")
	t.Setenv("GOUI_CODE_RESISTANCE", "")
	for _, sub := range shellSubcommands {
		err := cmdRemoteShell(sub, []string{"-strict", "-code-resistance", "bogus", "-stats=false"})
		if err == nil || !strings.Contains(err.Error(), "-code-resistance: visualcode: resistance must be") {
			t.Errorf("remote %s -strict -code-resistance bogus: %v", sub, err)
		}
	}
}

// The shell commands, and so the MCP tools that run them without either flag,
// follow GOUI_STRICT and GOUI_CODE_RESISTANCE. A bad -stop-key ends each call
// after the flags are applied and before anything connects.
func TestShellCommandsFollowTheEnvironment(t *testing.T) {
	keepStrict(t)
	for _, sub := range shellSubcommands {
		t.Setenv("GOUI_STRICT", "")
		t.Setenv("GOUI_CODE_RESISTANCE", "sideways")
		if err := cmdRemoteShell(sub, []string{"-stats=false"}); err == nil || !strings.Contains(err.Error(), "-code-resistance") {
			t.Errorf("remote %s with GOUI_CODE_RESISTANCE=sideways: %v", sub, err)
		}
		t.Setenv("GOUI_CODE_RESISTANCE", "medium")
		for _, c := range []struct {
			env  string
			args []string
			want bool
		}{
			{"1", []string{"-stop-key", "bogus", "-stats=false"}, true},
			{"1", []string{"-strict=false", "-stop-key", "bogus", "-stats=false"}, false},
			{"", []string{"-stop-key", "bogus", "-stats=false"}, false},
		} {
			t.Setenv("GOUI_STRICT", c.env)
			rdpbridge.SetStrict(!c.want)
			if err := cmdRemoteShell(sub, c.args); err == nil || !strings.Contains(err.Error(), "-stop-key") {
				t.Fatalf("remote %s %s: %v, want the -stop-key error", sub, strings.Join(c.args, " "), err)
			}
			if got := rdpbridge.StrictEnabled(); got != c.want {
				t.Errorf("remote %s %s with GOUI_STRICT=%q: strict %v, want %v", sub, strings.Join(c.args, " "), c.env, got, c.want)
			}
		}
	}
}

// The other remote commands register the same two flags through
// addLinkFlags, and now refuse an unknown resistance before they connect.
func TestRemoteCommandsTakeTheLinkFlags(t *testing.T) {
	keepStrict(t)
	t.Setenv("GOUI_STRICT", "")
	t.Setenv("GOUI_CODE_RESISTANCE", "")
	err := cmdRemote([]string{"ping", "-strict", "-code-resistance", "bogus", "-stats=false"})
	if err == nil || !strings.Contains(err.Error(), "-code-resistance: visualcode: resistance must be") {
		t.Fatalf("remote ping -strict -code-resistance bogus: %v", err)
	}
	t.Setenv("GOUI_CODE_RESISTANCE", "sideways")
	if err := cmdRemote([]string{"ping", "-stats=false"}); err == nil || !strings.Contains(err.Error(), "-code-resistance") {
		t.Fatalf("remote ping with GOUI_CODE_RESISTANCE=sideways: %v", err)
	}
}
