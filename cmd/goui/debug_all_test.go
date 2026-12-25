package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func debugFull() debugInput {
	return debugInput{
		explicit: map[string]bool{"debug": true}, adfRest: true,
		disk: "shared-folder", radarDefault: "radar.json", rulesDefault: "rules.json",
		sqlServers: 1, fixAllowed: 1, blobs: 1, workspaces: 1,
		caps:   map[string][]string{"edge": {"eval", "clone", "screenshot"}, "godisktalk": {"write"}},
		denied: map[string]bool{},
	}
}

func TestResolveDebugEverything(t *testing.T) {
	p := resolveDebug(debugFull())
	if p.shell != "az,sql,ps,cmd" || !p.adfWrite || !p.fixLease || !p.diskUpdate || !p.diskQueue ||
		p.radar != "radar.json" || p.rules != "rules.json" {
		t.Fatalf("plan = %+v", p)
	}
	want := []string{"edge:clone", "edge:eval", "edge:screenshot", "godisktalk:write"}
	if !slices.Equal(p.allow, want) {
		t.Fatalf("allow = %v, want %v", p.allow, want)
	}
}

func TestResolveDebugNothingConfigured(t *testing.T) {
	p := resolveDebug(debugInput{explicit: map[string]bool{"debug": true}, adfRest: true})
	if p.shell != "az,ps,cmd" || !p.adfWrite {
		t.Fatalf("plan = %+v", p)
	}
	if p.fixLease || p.diskUpdate || p.diskQueue || p.radar != "" || p.rules != "" {
		t.Fatalf("something without a value was turned on: %+v", p)
	}
	w := p.warning()
	for _, s := range []string{"GOUI_SQL_", "GOUI_FIX_LEASE_ALLOW", "GOUI_DISK", "radar.json", "-ssis-outputs", "GOUI_BLOB_ALLOW", "GOUI_DBX_"} {
		if !strings.Contains(w, s) {
			t.Errorf("warning does not say %q: %s", s, w)
		}
	}
}

func TestResolveDebugGivenSettingsWin(t *testing.T) {
	in := debugFull()
	in.shell = "az" // from -shell or GOUI_SHELL
	for _, f := range []string{"shell-adf-write", "fix", "disk-update", "disk-queue", "radar", "radar-rules"} {
		in.explicit[f] = true
	}
	in.denied["edge:eval"] = true
	p := resolveDebug(in)
	if p.shell != "az" || p.adfWrite || p.fixLease || p.diskUpdate || p.diskQueue || p.radar != "" || p.rules != "" {
		t.Fatalf("plan = %+v", p)
	}
	if slices.Contains(p.allow, "edge:eval") {
		t.Fatalf("a refused opt-in was turned on: %v", p.allow)
	}

	in = debugFull()
	in.explicit["shell"] = true // -shell ""
	p = resolveDebug(in)
	if p.shell != "" || p.adfWrite || p.fixLease || p.radar != "" || p.rules != "" {
		t.Fatalf("-shell \"\": plan = %+v", p)
	}
}

func TestResolveDebugBadSettings(t *testing.T) {
	in := debugFull()
	in.sqlErr = errors.New("bad alias")
	in.rulesErr = errors.New("bad rules")
	in.adfRest = false
	p := resolveDebug(in)
	if p.shell != "az,ps,cmd" || p.rules != "" || p.adfWrite {
		t.Fatalf("plan = %+v", p)
	}
}

func TestOptInFlagFalse(t *testing.T) {
	denied := map[string]bool{}
	if err := optInFlag("edge:eval", denied)("false"); err != nil || !denied["edge:eval"] {
		t.Fatalf("err %v, denied %v", err, denied)
	}
}
