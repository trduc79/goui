//go:build windows

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"goui/internal/appsnap"
	"goui/internal/rdpbridge"
)

// The act result sent back over the screen link is small even when the matched
// element has a very long accessible name, and keeps what the host needs.
func TestCompactActIsSmall(t *testing.T) {
	r := appsnap.ActResult{
		Action: "click", Matched: 2, Window: "Chat | " + strings.Repeat("w", 200),
		Element: appsnap.Element{Type: "button", Name: strings.Repeat("n", 600), Class: strings.Repeat("c", 80), X: 1, Y: 2, W: 3, H: 4},
	}
	b, err := json.Marshal(compactAct(r))
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > 260 {
		t.Fatalf("compact act result is %d bytes", len(b))
	}
	var out struct {
		Action  string `json:"action"`
		Matched int    `json:"matched"`
		Window  string `json:"window"`
	}
	if json.Unmarshal(b, &out) != nil || out.Action != "click" || out.Matched != 2 || out.Window == "" {
		t.Fatalf("lost fields: %s", b)
	}
}

// Teams commands run in the helper's own process, and only the allowlisted ones.
func TestRunLocalTeamsAllowlist(t *testing.T) {
	if _, err := runLocalTeams(context.Background(), []string{"write", "-text", "x"}); err == nil {
		t.Fatal("write must not be available remotely")
	}
	if _, err := runLocalTeams(context.Background(), []string{"write-team", "-team", "x", "-channel", "y", "-text", "z", "-confirm"}); err == nil {
		t.Fatal("team writes must not be available remotely")
	}
	if _, err := runLocalTeams(context.Background(), nil); err == nil {
		t.Fatal("no subcommand must be refused")
	}
}

func TestPlanRemoteTeamsDirectoryArgs(t *testing.T) {
	fs := newFlagSet("remote teams")
	fs.String("filter", "all", "")
	fs.String("team-input-mode", "background", "")
	_ = fs.Parse([]string{"-filter", "owned", "-team-input-mode", "auto"})
	call, err := planRemoteCall("teams", fs, remoteOpts{teamsSub: "teams"})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"args":["teams","-filter","owned","-team-input-mode","auto"]}`
	if call.arg != want {
		t.Fatalf("arg = %s, want %s", call.arg, want)
	}
}

func TestPlanEdgeCall(t *testing.T) {
	fs := newFlagSet("remote edge")
	call, err := planRemoteCall("edge", fs, remoteOpts{pluginName: "edge", pluginArgs: []string{"teams", "chats", "--json"}})
	if err != nil {
		t.Fatal(err)
	}
	if call.op != rdpbridge.ExecPlugin || call.arg != `{"args":["teams","chats","--json"],"plugin":"edge"}` {
		t.Fatalf("unexpected call: op %#x arg %s", call.op, call.arg)
	}
}

// TestPlanEdgeProfile: a call that names a profile carries it to the helper; one
// that does not leaves the field out, so the helper's default applies.
func TestPlanEdgeProfile(t *testing.T) {
	fs := newFlagSet("remote edge")
	call, err := planRemoteCall("edge", fs, remoteOpts{pluginName: "edge", pluginArgs: []string{"tabs"}, pluginProfile: "work"})
	if err != nil {
		t.Fatal(err)
	}
	if call.arg != `{"args":["tabs"],"plugin":"edge","profile":"work"}` {
		t.Fatalf("arg = %s", call.arg)
	}
}

// TestPlanEdgeForce: -force travels to the helper only when given, so an
// existing clone is made again.
func TestPlanEdgeForce(t *testing.T) {
	fs := newFlagSet("remote edge")
	call, err := planRemoteCall("edge", fs, remoteOpts{pluginName: "edge", pluginArgs: []string{"profile-open", "clone", "--profile", "Default", "--text", "work", "--yes"}, pluginForce: true})
	if err != nil {
		t.Fatal(err)
	}
	if call.arg != `{"args":["profile-open","clone","--profile","Default","--text","work","--yes"],"force":true,"plugin":"edge"}` {
		t.Fatalf("arg = %s", call.arg)
	}
}

// TestEdgeCloneTarget: the clone name is read from --text, in both spellings,
// and only for a profile-open clone.
func TestEdgeCloneTarget(t *testing.T) {
	for _, tc := range []struct {
		args []string
		name string
		ok   bool
	}{
		{[]string{"profile-open", "clone", "--profile", "Default", "--text", "work", "--yes"}, "work", true},
		{[]string{"profile-open", "clone", "--text=work", "--yes"}, "work", true},
		{[]string{"profile-open", "clone", "--profile", "Default", "--yes"}, "", false},
		{[]string{"profile-open", "attach"}, "", false},
		{[]string{"tabs", "--text", "work"}, "", false},
	} {
		name, ok := edgeCloneTarget(tc.args)
		if name != tc.name || ok != tc.ok {
			t.Errorf("edgeCloneTarget(%q) = %q, %v; want %q, %v", tc.args, name, ok, tc.name, tc.ok)
		}
	}
}

// TestCloneAlreadyThere: the skip check looks for the profile folder under the
// state dir, and never skips without one.
func TestCloneAlreadyThere(t *testing.T) {
	dir := t.TempDir()
	if cloneAlreadyThere(dir, "work") {
		t.Fatal("nothing cloned yet")
	}
	if err := os.MkdirAll(filepath.Join(dir, "profiles", "work"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !cloneAlreadyThere(dir, "work") {
		t.Fatal("the profile folder exists")
	}
	if cloneAlreadyThere(dir, "attach") {
		t.Fatal("another profile is not there")
	}
	if cloneAlreadyThere("", "work") {
		t.Fatal("an unknown state dir must not skip")
	}
}
