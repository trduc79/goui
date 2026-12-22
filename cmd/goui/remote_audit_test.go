package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"goui/internal/audit"
	"goui/internal/rdpbridge"
)

func TestRemoteAuditEntry(t *testing.T) {
	fg, bg := rdpbridge.TypedLines()
	a := &remoteAudit{op: rdpbridge.ExecSQL, fg0: fg - 2, bg0: bg - 5, session: 0x131de6, input: "background", technique: "focus"}
	e := a.entry(nil)
	if e.Action != "remote sql" || e.Target != "session 0x131de6" || e.Outcome != "ok" {
		t.Errorf("entry = %+v", e)
	}
	if e.Input != "background" || e.Technique != "focus" || e.LinesForeground != 2 || e.LinesBackground != 5 {
		t.Errorf("input fields = %+v", e)
	}
	// Not connected: no target and no mode, only the outcome.
	e = startRemoteAudit(rdpbridge.ExecLinkPing).entry(errors.New("no visible remote session found"))
	if e.Action != "remote ping" || e.Target != "" || e.Input != "" || e.Outcome != "no visible remote session found" {
		t.Errorf("unconnected entry = %+v", e)
	}
}

func TestRemoteAuditKeepsTheUserNameOut(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	p := filepath.Join(home, "goui-test", "audit.jsonl")
	t.Setenv("GOUI_AUDIT_FILE", p)
	if got := shortPathsIn("open " + p + ": access denied"); strings.Contains(got, home) || !strings.Contains(got, "~") {
		t.Errorf("shortPathsIn = %q", got)
	}
}

func TestRemoteAuditDoneWritesOneEntry(t *testing.T) {
	var got []audit.Entry
	old := writeAudit
	writeAudit = func(e audit.Entry) error { got = append(got, e); return nil }
	defer func() { writeAudit = old }()
	a := startRemoteAudit(rdpbridge.ExecAz)
	a.done(errors.New("helper: denied"))
	if len(got) != 1 || got[0].Action != "remote az" || got[0].Outcome != "helper: denied" {
		t.Errorf("written = %+v", got)
	}
}
