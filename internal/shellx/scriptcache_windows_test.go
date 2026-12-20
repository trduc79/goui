//go:build windows

package shellx

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"goui/internal/shellreq"
)

func TestPSByHash(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", func(c *Config) { c.ScriptCache = 4 })
	ctx := context.Background()
	script := "Write-Output ('by-hash-' + (6*7)); # a long comment so that this is worth caching on the link"
	h := shellreq.ScriptHash(script)

	// Unknown hash: the helper asks for the text.
	_, err := s.PS(ctx, psArg(t, shellreq.PSReq{Hash: h}))
	if err == nil || !strings.HasPrefix(err.Error(), shellreq.NeedScript+" "+h) {
		t.Fatalf("unknown hash: %v", err)
	}
	// Not kept: still unknown afterwards.
	if _, err := s.PS(ctx, psArg(t, shellreq.PSReq{Script: script})); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PS(ctx, psArg(t, shellreq.PSReq{Hash: h})); err == nil {
		t.Fatal("a script that was not kept was found")
	}
	// Kept: run by hash alone.
	if _, err := s.PS(ctx, psArg(t, shellreq.PSReq{Script: script, Keep: true})); err != nil {
		t.Fatal(err)
	}
	out, err := s.PS(ctx, psArg(t, shellreq.PSReq{Hash: h}))
	if err != nil || !strings.Contains(string(out), "by-hash-42") {
		t.Fatalf("by hash: %s, %v", out, err)
	}
	// Both together are refused.
	if _, err := s.PS(ctx, psArg(t, shellreq.PSReq{Script: script, Hash: h})); err == nil {
		t.Error("script and hash together were accepted")
	}
	// The audit log never holds the text.
	b, _ := os.ReadFile(filepath.Join(s.cfg.Dir, "audit.jsonl"))
	if strings.Contains(string(b), "worth caching") || !strings.Contains(string(b), "script#") {
		t.Errorf("audit: %s", b)
	}
}

func TestPSCacheOffByDefault(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", nil)
	script := "Write-Output 'cache is off'; # padded padded padded padded padded padded padded"
	if _, err := s.PS(context.Background(), psArg(t, shellreq.PSReq{Script: script, Keep: true})); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PS(context.Background(), psArg(t, shellreq.PSReq{Hash: shellreq.ScriptHash(script)})); err == nil {
		t.Error("the cache is off but the script was found")
	}
}
