//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"goui/internal/applink"
)

func runAppLinkForTest(t *testing.T, args ...string) string {
	t.Helper()
	var buf bytes.Buffer
	if err := runAppLink(args, &buf); err != nil {
		t.Fatalf("runAppLink(%v): %v", args, err)
	}
	return buf.String()
}

func TestAppLinkMatrixText(t *testing.T) {
	out := runAppLinkForTest(t, "-app", "slack")
	for _, want := range []string{"slack", "native", "web", "read", "background", "brief"} {
		if !strings.Contains(out, want) {
			t.Errorf("output misses %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "teams") {
		t.Errorf("-app slack kept teams:\n%s", out)
	}
}

func TestAppLinkMatrixJSON(t *testing.T) {
	out := runAppLinkForTest(t, "-app", "mail", "-json")
	var m applink.Matrix
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Apps) != 1 || m.Apps[0].Name != "outlook" {
		t.Fatalf("apps = %+v", m.Apps)
	}
	if len(m.Supports) == 0 {
		t.Fatal("no support entries")
	}
}

func TestAppLinkMatrixMarkdown(t *testing.T) {
	out := runAppLinkForTest(t, "-app", "teams", "-markdown")
	if !strings.Contains(out, "| App | Backend |") || !strings.Contains(out, "| teams |") {
		t.Errorf("markdown output looks wrong:\n%s", out)
	}
}

func TestAppLinkPlan(t *testing.T) {
	out := runAppLinkForTest(t, "-app", "slack", "-capability", "read", "-mode", "background")
	if !strings.Contains(out, "web") || !strings.Contains(out, "background") {
		t.Errorf("plan output looks wrong:\n%s", out)
	}
	if !strings.Contains(out, "skipped native needs brief") {
		t.Errorf("plan does not explain the skipped native variant:\n%s", out)
	}
}

func TestAppLinkPlanJSONFallback(t *testing.T) {
	out := runAppLinkForTest(t, "-app", "slack", "-capability", "read", "-prefer", "native", "-fallback", "-json")
	var p applink.Plan
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Candidates) != 2 || p.Candidates[0].Backend != applink.Native || p.Candidates[1].Backend != applink.Web {
		t.Fatalf("plan = %+v", p)
	}
}

func TestAppLinkErrors(t *testing.T) {
	for _, args := range [][]string{
		{"-json", "-markdown"},
		{"-mode", "background"},
		{"-app", "slack", "-prefer", "native"},
		{"-capability", "read", "-markdown"},
		{"-capability", "read", "-mode", "loud"},
		{"-capability", "read", "-prefer", "cloud"},
		{"-capability", "read", "-unavailable", "cloud"},
		{"-app", "nope"},
		{"-app", "slack", "-capability", "fly"},
	} {
		var buf bytes.Buffer
		if err := runAppLink(args, &buf); err == nil {
			t.Errorf("runAppLink(%v) did not fail", args)
		}
	}
}
