package main

import (
	"flag"
	"io"
	"strings"
	"testing"

	"goui/internal/rdpbridge"
)

func parseInputFlags(t *testing.T, args ...string) (rdpbridge.HostOptions, error) {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	read := addInputFlags(fs)
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	return read()
}

func TestAddInputFlags(t *testing.T) {
	t.Setenv("GOUI_REMOTE_INPUT", "")
	if o, err := parseInputFlags(t); err != nil || o != (rdpbridge.HostOptions{Input: rdpbridge.InputBackground}) {
		t.Fatalf("defaults = %+v, %v; want background, auto technique", o, err)
	}
	o, err := parseInputFlags(t, "-input", "auto", "-technique", "attach")
	if err != nil || o.Input != rdpbridge.InputAuto || o.Technique != rdpbridge.InputAttachFocus {
		t.Fatalf("-input auto -technique attach = %+v, %v", o, err)
	}
	if _, err := parseInputFlags(t, "-input", "sideways"); err == nil || !strings.Contains(err.Error(), "-input") {
		t.Fatalf("unknown -input: %v", err)
	}
	if _, err := parseInputFlags(t, "-technique", "bogus"); err == nil || !strings.Contains(err.Error(), "-technique") {
		t.Fatalf("unknown -technique: %v", err)
	}
}

// GOUI_REMOTE_INPUT is the default of -input; the flag wins over it.
func TestAddInputFlagsReadsTheEnvironment(t *testing.T) {
	t.Setenv("GOUI_REMOTE_INPUT", "background")
	if o, err := parseInputFlags(t); err != nil || o.Input != rdpbridge.InputBackground {
		t.Fatalf("with GOUI_REMOTE_INPUT=background: %+v, %v", o, err)
	}
	if o, err := parseInputFlags(t, "-input", "foreground"); err != nil || o.Input != rdpbridge.InputForeground {
		t.Fatalf("-input foreground over the environment: %+v, %v", o, err)
	}
}

// Every shell subcommand takes -input and -technique (the MCP tools on them
// pass neither, so they follow GOUI_REMOTE_INPUT), and checks them before it
// connects.
func TestShellCommandsTakeTheInputFlags(t *testing.T) {
	t.Setenv("GOUI_REMOTE_INPUT", "")
	for _, sub := range []string{"az", "ps", "cmd", "ctx", "adf", "sql", "recipe", "job", "disk", "update"} {
		for _, c := range []struct{ flag, want string }{
			{"-input", "-input: unknown input mode"},
			{"-technique", "-technique: unknown input technique"},
		} {
			err := cmdRemoteShell(sub, []string{c.flag, "bogus", "-stats=false"})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("remote %s %s bogus: %v, want %q", sub, c.flag, err, c.want)
			}
		}
	}
}

// With GOUI_REMOTE_INPUT set to something unknown, a shell command refuses
// to run instead of quietly typing in the foreground.
func TestShellCommandsRefuseAnUnknownEnvironmentMode(t *testing.T) {
	t.Setenv("GOUI_REMOTE_INPUT", "sideways")
	if err := cmdRemoteShell("sql", []string{"-stats=false"}); err == nil || !strings.Contains(err.Error(), "-input") {
		t.Fatalf("remote sql with GOUI_REMOTE_INPUT=sideways: %v", err)
	}
}
