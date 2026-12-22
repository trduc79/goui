//go:build windows

package shellx

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"goui/internal/shellreq"
)

func cmdArg(t *testing.T, command string) string {
	t.Helper()
	b, err := json.Marshal(shellreq.CmdReq{Command: command})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func needCmd(t *testing.T) {
	t.Helper()
	if _, err := findCmd(); err != nil {
		t.Skip("cmd.exe not available")
	}
}

func TestParseFamiliesCmd(t *testing.T) {
	got, err := ParseFamilies("ps, CMD")
	if err != nil || strings.Join(got, ",") != "ps,cmd" {
		t.Errorf("families = %v, %v", got, err)
	}
}

func TestCmdFamilyOff(t *testing.T) {
	s, _ := newTestService(t, "az", nil)
	if _, err := s.Cmd(context.Background(), cmdArg(t, "echo hi")); err == nil || !strings.Contains(err.Error(), "off") {
		t.Errorf("cmd ran with the family off: %v", err)
	}
}

func TestCmdRefusals(t *testing.T) {
	s, _ := newTestService(t, "cmd", nil)
	for name, arg := range map[string]string{
		"empty":     cmdArg(t, "  "),
		"multiline": cmdArg(t, "echo a\r\necho b"),
		"newline":   cmdArg(t, "echo a\necho b"),
		"unknown":   `{"command":"echo hi","bogus":1}`,
	} {
		if _, err := s.Cmd(context.Background(), arg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCmdTTL(t *testing.T) {
	s, _ := newTestService(t, "cmd", func(c *Config) { c.CmdTTL = time.Millisecond })
	time.Sleep(20 * time.Millisecond)
	if _, err := s.Cmd(context.Background(), cmdArg(t, "echo hi")); err == nil || !strings.Contains(err.Error(), "switched itself off") {
		t.Errorf("ttl not enforced: %v", err)
	}
}

func TestCmdRuns(t *testing.T) {
	needCmd(t)
	s, _ := newTestService(t, "cmd", nil)
	b, err := s.Cmd(context.Background(), cmdArg(t, "echo hello & echo oops 1>&2"))
	if err != nil {
		t.Fatal(err)
	}
	r := string(b)
	if !strings.Contains(r, "hello") || !strings.Contains(r, "oops") {
		t.Errorf("reply = %s", r)
	}
}

func TestCmdExitCodeIsAnError(t *testing.T) {
	needCmd(t)
	s, _ := newTestService(t, "cmd", nil)
	if _, err := s.Cmd(context.Background(), cmdArg(t, "exit 3")); err == nil || !strings.Contains(err.Error(), "exit 3") {
		t.Errorf("err = %v", err)
	}
}
