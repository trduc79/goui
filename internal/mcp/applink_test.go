package mcp

import (
	"testing"

	"goui/internal/applink"
)

func TestAppLinkToolMatrix(t *testing.T) {
	tl := appLinkTool()
	res, err := tl.run(args{"app": "mail"})
	if err != nil {
		t.Fatal(err)
	}
	m, ok := res.(applink.Matrix)
	if !ok {
		t.Fatalf("result type %T", res)
	}
	if len(m.Apps) != 1 || m.Apps[0].Name != "outlook" || len(m.Supports) == 0 {
		t.Fatalf("matrix = %+v", m)
	}
}

func TestAppLinkToolPlan(t *testing.T) {
	tl := appLinkTool()
	res, err := tl.run(args{
		"app":        "slack",
		"capability": "read",
		"mode":       "background",
	})
	if err != nil {
		t.Fatal(err)
	}
	p, ok := res.(applink.Plan)
	if !ok {
		t.Fatalf("result type %T", res)
	}
	if len(p.Candidates) != 1 || p.Candidates[0].Backend != applink.Web {
		t.Fatalf("plan = %+v", p)
	}
}

func TestAppLinkToolErrors(t *testing.T) {
	tl := appLinkTool()
	for _, a := range []args{
		{"app": "nope"},
		{"mode": "background"},
		{"app": "slack", "capability": "read", "mode": "loud"},
		{"app": "slack", "capability": "read", "prefer": "cloud"},
		{"app": "slack", "capability": "read", "unavailable": []any{"cloud"}},
	} {
		if _, err := tl.run(a); err == nil {
			t.Errorf("run(%v) did not fail", a)
		}
	}
	// An empty entry in unavailable means nothing, not an unknown backend.
	if _, err := tl.run(args{"app": "slack", "capability": "read", "unavailable": []any{""}}); err != nil {
		t.Errorf("empty unavailable entry: %v", err)
	}
}
