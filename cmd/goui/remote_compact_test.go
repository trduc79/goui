//go:build windows

package main

import (
	"context"
	"encoding/json"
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
	if _, err := runLocalTeams(context.Background(), nil); err == nil {
		t.Fatal("no subcommand must be refused")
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
