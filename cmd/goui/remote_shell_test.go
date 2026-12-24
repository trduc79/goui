//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goui/internal/rdpbridge"
	"goui/internal/shellreq"
	"goui/internal/shellx"
)

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int{"": 0, "6144": 6144, "6k": 6 << 10, "6K": 6 << 10, "1m": 1 << 20, " 2k ": 2 << 10} {
		if got, err := parseSize(in); err != nil || got != want {
			t.Errorf("parseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"x", "-1", "1g", "k", "1.5k"} {
		if _, err := parseSize(bad); err == nil {
			t.Errorf("parseSize(%q) accepted", bad)
		}
	}
}

func TestPlanAz(t *testing.T) {
	call, err := planShellCall("az", strings.Fields("datafactory pipeline list -g @rg --factory-name @df"),
		shellCLI{query: "[].name", maxRows: 20, cols: "name, status", maxBytes: "2k"})
	if err != nil {
		t.Fatal(err)
	}
	if call.op != rdpbridge.ExecAz {
		t.Errorf("op = %#x", call.op)
	}
	var req shellreq.AzReq
	if err := json.Unmarshal([]byte(call.arg), &req); err != nil {
		t.Fatal(err)
	}
	if strings.Join(req.Args, " ") != "datafactory pipeline list -g @rg --factory-name @df" || req.Query != "[].name" ||
		req.MaxRows != 20 || req.MaxBytes != 2048 || strings.Join(req.Cols, "|") != "name|status" || req.As != "" {
		t.Errorf("request = %+v", req)
	}
	// A small request must get the compact form: that is the point of the codec.
	wire := len(rdpbridge.Pack(rdpbridge.Exec{ID: 1, Op: call.op, Arg: call.arg}.Encode()))
	if wire >= len(call.arg)/2 {
		t.Errorf("request is %d bytes on the link for %d bytes of JSON", wire, len(call.arg))
	}
}

func TestPlanAzRefusesOnTheHost(t *testing.T) {
	for _, args := range [][]string{
		strings.Fields("account get-access-token"),
		strings.Fields("datafactory pipeline delete --name p"),
		strings.Fields("group list -o tsv"),
		{},
	} {
		if _, err := planShellCall("az", args, shellCLI{}); err == nil {
			t.Errorf("%v was planned", args)
		}
	}
	// The query field is checked like --query.
	if _, err := planShellCall("az", []string{"group", "list"}, shellCLI{query: strings.Repeat("a", 600)}); err == nil {
		t.Error("an oversized query was planned")
	}
	if _, err := planShellCall("az", []string{"group", "list"}, shellCLI{maxBytes: "lots"}); err == nil {
		t.Error("a bad -max-bytes was planned")
	}
}

func TestPlanCtx(t *testing.T) {
	call, err := planShellCall("ctx", []string{"set", "rg=rg-data", "df=adf-prod"}, shellCLI{})
	if err != nil || call.op != rdpbridge.ExecCtx {
		t.Fatalf("set: %v", err)
	}
	var req shellreq.CtxReq
	_ = json.Unmarshal([]byte(call.arg), &req)
	if req.Op != "set" || req.KV["rg"] != "rg-data" || req.KV["df"] != "adf-prod" {
		t.Errorf("set request = %+v", req)
	}
	call, err = planShellCall("ctx", nil, shellCLI{})
	if err != nil || call.arg != `{"op":"show"}` {
		t.Errorf("show = %q, %v", call.arg, err)
	}
	call, _ = planShellCall("ctx", []string{"unset", "df", "x"}, shellCLI{})
	if call.arg != `{"op":"unset","keys":["df","x"]}` {
		t.Errorf("unset = %q", call.arg)
	}
	for _, args := range [][]string{{"set"}, {"set", "rg"}, {"set", "rg=a;b"}, {"set", "Bad=x"}, {"unset"}, {"drop"}, {"show", "x"}} {
		if _, err := planShellCall("ctx", args, shellCLI{}); err == nil {
			t.Errorf("ctx %v was planned", args)
		}
	}
}

func TestPlanPS(t *testing.T) {
	call, err := planShellCall("ps", nil, shellCLI{script: "Get-Service | ? Name -like $P.n", as: "table", params: []string{"n=win*", "x=a=b"}})
	if err != nil || call.op != rdpbridge.ExecPS {
		t.Fatalf("plan: %v", err)
	}
	stream, err := planShellCall("ps", nil, shellCLI{script: "1", stream: true})
	if err != nil || stream.op != rdpbridge.ExecPSStream {
		t.Fatalf("stream plan: op=%d err=%v", stream.op, err)
	}
	if !rdpbridge.IsStreamOp(stream.op) || rdpbridge.IsStreamOp(call.op) {
		t.Fatalf("stream op classification is wrong: %d/%d", stream.op, call.op)
	}
	var req shellreq.PSReq
	if err := json.Unmarshal([]byte(call.arg), &req); err != nil {
		t.Fatal(err)
	}
	if req.Script != "Get-Service | ? Name -like $P.n" || req.As != "table" || req.Params["n"] != "win*" || req.Params["x"] != "a=b" {
		t.Errorf("request = %+v", req)
	}
	if strings.Contains(call.arg, `\u003c`) || strings.Contains(call.arg, `\u0026`) {
		t.Errorf("the request is HTML escaped: %s", call.arg)
	}

	file := filepath.Join(t.TempDir(), "s.ps1")
	if err := os.WriteFile(file, []byte("Get-Date"), 0o600); err != nil {
		t.Fatal(err)
	}
	call, err = planShellCall("ps", nil, shellCLI{file: file})
	if err != nil || !strings.Contains(call.arg, "Get-Date") {
		t.Errorf("-f: %q, %v", call.arg, err)
	}
	if err := os.WriteFile(file, []byte{0xff, 0xfe, 0x00}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := planShellCall("ps", nil, shellCLI{file: file}); err == nil {
		t.Error("a non-UTF-8 file was planned")
	}
	for name, cli := range map[string]shellCLI{
		"nothing":     {},
		"both":        {script: "1", file: file},
		"bad as":      {script: "1", as: "xml"},
		"bad param":   {script: "1", params: []string{"novalue"}},
		"huge script": {script: strings.Repeat("a", shellreq.MaxScript+1)},
		"missing":     {file: file + ".nope"},
	} {
		if _, err := planShellCall("ps", nil, cli); err == nil {
			t.Errorf("%s: planned", name)
		}
	}
	if _, err := planShellCall("ps", []string{"stray"}, shellCLI{script: "1"}); err == nil {
		t.Error("a stray argument was ignored")
	}
}

func TestRequestPreview(t *testing.T) {
	call, _ := planShellCall("az", strings.Fields("datafactory pipeline list -g @rg --factory-name @df"), shellCLI{})
	line := requestPreview(call, 8*time.Millisecond)
	if !strings.Contains(line, "bytes on the link") || !strings.Contains(line, "typing") {
		t.Errorf("preview = %q", line)
	}
}

func TestShellOpsNeedTheHelpersCapability(t *testing.T) {
	// The hub and the direct path both call checkHelperOffers; the rule itself:
	if !rdpbridge.IsShellOp(rdpbridge.ExecAz) || rdpbridge.IsShellOp(rdpbridge.ExecTeams) {
		t.Fatal("IsShellOp is wrong")
	}
	if !strings.Contains(errShellNotOffered.Error(), "-shell") {
		t.Errorf("unhelpful message: %v", errShellNotOffered)
	}
}

// The helper registers shell operations only for the families it was started
// with; everything else stays refused by the executor.
func TestHelperRegistersOnlyTheFamiliesSwitchedOn(t *testing.T) {
	t.Cleanup(func() { shellSvc = nil })
	shell := []uint8{rdpbridge.ExecAz, rdpbridge.ExecPS, rdpbridge.ExecCtx}
	has := func(e *rdpbridge.Executor) (out [3]bool) {
		for i, op := range shell {
			out[i] = e.Has(op)
		}
		return
	}

	shellSvc = nil
	if got := has(helperExecutor()); got != [3]bool{} {
		t.Errorf("without -shell: az/ps/ctx registered = %v", got)
	}
	if !helperExecutor().Has(rdpbridge.ExecLinkPing) {
		t.Error("the ordinary operations are gone")
	}

	cfg := shellx.Config{Dir: t.TempDir(), Audit: "off"}
	for families, want := range map[string][3]bool{
		"az":    {true, false, true},
		"ps":    {false, true, true},
		"az,ps": {true, true, true},
	} {
		shellSvc = nil
		if err := setupShell(families, cfg); err != nil {
			t.Fatal(err)
		}
		if got := has(helperExecutor()); got != want {
			t.Errorf("-shell %s: az/ps/ctx registered = %v, want %v", families, got, want)
		}
	}
	shellSvc = nil
	if err := setupShell("", cfg); err != nil || shellSvc != nil {
		t.Errorf("an empty -shell must leave the shell off: %v", err)
	}
	// An unknown family is warned about and left out, not a reason to stop.
	if err := setupShell("adf", cfg); err != nil || shellSvc != nil {
		t.Errorf("-shell adf must be ignored with a warning, got err=%v svc=%v", err, shellSvc != nil)
	}
}

func TestPlanRecipe(t *testing.T) {
	c, err := planShellCall("adf", []string{"runs", "since=24h", "status=Failed"}, shellCLI{})
	if err != nil {
		t.Fatal(err)
	}
	if c.op != rdpbridge.ExecRecipe || !strings.Contains(c.arg, `"name":"adf.runs"`) {
		t.Fatalf("call = %+v", c)
	}
	if c2, err := planShellCall("recipe", []string{"adf.runs", "since=24h", "status=Failed"}, shellCLI{}); err != nil || c2.arg != c.arg {
		t.Errorf("recipe form: %v %q", err, c2.arg)
	}
	// The wire form of the usual call is a handful of bytes.
	if n := len(rdpbridge.Pack(rdpbridge.Exec{ID: 1, Op: c.op, Arg: c.arg}.Encode())); n > 20 {
		t.Errorf("adf runs request is %d bytes on the link", n)
	}
	for _, args := range [][]string{nil, {"nope"}, {"runs", "since=forever"}, {"run"}, {"runs", "status=Bad"}} {
		if _, err := planShellCall("adf", args, shellCLI{}); err == nil {
			t.Errorf("adf %v was accepted", args)
		}
	}
}

func TestPlanSQL(t *testing.T) {
	c, err := planShellCall("sql", []string{"SELECT", "1"}, shellCLI{host: "rpt", db: "Reporting", params: []string{"7"}})
	if err != nil {
		t.Fatal(err)
	}
	if c.op != rdpbridge.ExecSQL || !strings.Contains(c.arg, `"host":"rpt"`) || !strings.Contains(c.arg, `"query":"SELECT 1"`) || !strings.Contains(c.arg, `"params":["7"]`) {
		t.Fatalf("call = %+v", c)
	}
	// A recipe name runs a recipe, and -host/-db travel as arguments.
	c, err = planShellCall("sql", []string{"top", "dbo.orders", "5"}, shellCLI{host: "rpt"})
	if err != nil || c.op != rdpbridge.ExecRecipe || !strings.Contains(c.arg, `"name":"sql.top"`) || !strings.Contains(c.arg, `host=rpt`) {
		t.Fatalf("recipe call = %+v %v", c, err)
	}
	c, err = planShellCall("sql", []string{"ssis.recent", "since=24h"}, shellCLI{host: "ssis"})
	if err != nil || c.op != rdpbridge.ExecRecipe || !strings.Contains(c.arg, `"name":"ssis.recent"`) || !strings.Contains(c.arg, `host=ssis`) {
		t.Fatalf("SSIS recipe call = %+v %v", c, err)
	}
	c, err = planShellCall("sql", []string{"ssis.status", "12345"}, shellCLI{host: "ssis"})
	if err != nil || !strings.Contains(c.arg, `"name":"ssis.status"`) {
		t.Fatalf("SSIS status call = %+v %v", c, err)
	}
	for _, args := range [][]string{nil, {"DELETE", "FROM", "t"}, {"SELECT", "1;", "DROP", "TABLE", "t"}, {"top"}, {"cols", "a;b"}} {
		if _, err := planShellCall("sql", args, shellCLI{}); err == nil {
			t.Errorf("sql %v was accepted", args)
		}
	}
	if _, err := planShellCall("sql", []string{"SELECT 1"}, shellCLI{host: "Bad Alias"}); err == nil {
		t.Error("bad alias accepted")
	}
}

func TestRemoteRecipeFamiliesReachPlanner(t *testing.T) {
	for _, sub := range []string{"dbx", "blob", "radar", "fix"} {
		t.Run(sub, func(t *testing.T) {
			err := cmdRemote([]string{sub, "invalid-recipe"})
			if err == nil || strings.Contains(err.Error(), "unknown remote subcommand") {
				t.Fatalf("remote %s did not reach recipe validation: %v", sub, err)
			}
		})
	}
}

func TestPlanJob(t *testing.T) {
	c, err := planShellCall("job", []string{"get", "7"}, shellCLI{where: []string{"status=Failed"}, sort: "-start", from: 20, wait: 90})
	if err != nil || c.op != rdpbridge.ExecJob {
		t.Fatalf("%+v %v", c, err)
	}
	for _, want := range []string{`"op":"get"`, `"id":7`, `"where":["status=Failed"]`, `"sort":"-start"`, `"from":20`, `"wait":90`} {
		if !strings.Contains(c.arg, want) {
			t.Errorf("arg lacks %s: %s", want, c.arg)
		}
	}
	if c, err = planShellCall("job", nil, shellCLI{}); err != nil || !strings.Contains(c.arg, `"op":"list"`) {
		t.Errorf("default: %+v %v", c, err)
	}
	for _, args := range [][]string{{"nope"}, {"get", "x"}, {"get", "0"}, {"get", "70000"}, {"list", "1"}, {"get", "1", "2"}} {
		if _, err := planShellCall("job", args, shellCLI{}); err == nil {
			t.Errorf("job %v accepted", args)
		}
	}
	if _, err := planShellCall("az", []string{"account", "list"}, shellCLI{wait: 101}); err == nil {
		t.Error("wait 101 accepted")
	}
}
