package main

import (
	"encoding/json"
	"strings"
	"testing"

	"goui/internal/rdpbridge"
	"goui/internal/shellreq"
)

func TestScriptCacheHostSide(t *testing.T) {
	script := "Get-Date -Format o; 'a script that is long enough to be worth caching on the link'"
	arg, _ := marshalArg(shellreq.PSReq{Script: script, Params: map[string]string{"x": "1"}, Opts: shellreq.Opts{As: "table"}})
	var c scriptsSent
	var sent []string
	helperKnows := false
	call := func(a string) ([]byte, bool, error) {
		sent = append(sent, a)
		var r shellreq.PSReq
		if err := json.Unmarshal([]byte(a), &r); err != nil {
			t.Fatal(err)
		}
		if r.Hash != "" && !helperKnows {
			return []byte("need-script " + r.Hash), false, nil
		}
		if r.Keep {
			helperKnows = true
		}
		return []byte("done"), true, nil
	}
	// First call: text with keep.
	if _, ok, err := c.callScript(rdpbridge.ExecPS, arg, call); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if !strings.Contains(sent[0], `"keep":true`) || !strings.Contains(sent[0], "worth caching") {
		t.Errorf("first call = %s", sent[0])
	}
	// Second call: hash only, options and params kept, much shorter.
	sent = nil
	if _, ok, err := c.callScript(rdpbridge.ExecPS, arg, call); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if len(sent) != 1 || strings.Contains(sent[0], "worth caching") || !strings.Contains(sent[0], `"hash":"`+shellreq.ScriptHash(script)+`"`) ||
		!strings.Contains(sent[0], `"as":"table"`) || !strings.Contains(sent[0], `"x":"1"`) || len(sent[0]) > len(arg)/2 {
		t.Errorf("second call = %v", sent)
	}
	// The helper forgot (restart): the text goes again, once, and the call succeeds.
	sent, helperKnows = nil, false
	data, ok, err := c.callScript(rdpbridge.ExecPS, arg, call)
	if !ok || err != nil || string(data) != "done" || len(sent) != 2 || !strings.Contains(sent[1], "worth caching") {
		t.Errorf("after restart: %s %v %v, calls %d", data, ok, err, len(sent))
	}
	// Short scripts and other ops are sent as they are.
	short, _ := marshalArg(shellreq.PSReq{Script: "1+1"})
	sent = nil
	_, _, _ = c.callScript(rdpbridge.ExecPS, short, call)
	other := `{"op":"show"}`
	_, _, _ = c.callScript(rdpbridge.ExecCtx, other, call)
	if sent[0] != short || sent[1] != other {
		t.Errorf("sent = %v", sent)
	}
}

func TestScriptCacheBytesOnTheLink(t *testing.T) {
	script := "$since=(Get-Date).AddHours(-24)\nGet-ChildItem -Path C:\\Logs -Recurse -ErrorAction SilentlyContinue |\n  Where-Object { $_.LastWriteTime -gt $since -and $_.Length -gt 1MB } |\n  Sort-Object -Property Length -Descending |\n  Select-Object -First 20 -Property FullName, Length, LastWriteTime"
	arg, _ := marshalArg(shellreq.PSReq{Script: script, Opts: shellreq.Opts{As: "table"}})
	var c scriptsSent
	first, h, _ := c.shorten(rdpbridge.ExecPS, arg)
	c.sent(h)
	second, _, _ := c.shorten(rdpbridge.ExecPS, arg)
	w := func(a string) int {
		return len(rdpbridge.Pack(rdpbridge.Exec{ID: 1, Op: rdpbridge.ExecPS, Arg: a}.Encode()))
	}
	t.Logf("script %d B: first call %d B on the link, repeat %d B (inline JSON %d, hash JSON %d)", len(script), w(first), w(second), len(first), len(second))
	if w(second)*2 > w(first) {
		t.Errorf("the repeat (%d B) is not much smaller than the first call (%d B)", w(second), w(first))
	}
}

func TestScriptCacheSkipsStreamOp(t *testing.T) {
	script := strings.Repeat("Write-Output 1; ", 50) // over MinCacheScript
	arg, _ := marshalArg(shellreq.PSReq{Script: script})
	var c scriptsSent
	if _, h, _ := c.shorten(rdpbridge.ExecPS, arg); h == "" {
		t.Fatal("normal ps was not shortenable")
	} else {
		c.sent(h) // the helper now knows the hash
	}
	if send, h, inline := c.shorten(rdpbridge.ExecPSStream, arg); send != arg || h != "" || inline {
		t.Fatalf("stream op was shortened: %q %q %v", send, h, inline)
	}
}
