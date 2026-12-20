package edgehub

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	ok := [][]string{
		{"tabs"}, {"status"}, {"snapshot"}, {"teams", "chats", "--json"}, {"teams", "read", "--chat", "x", "-L", "5"},
		{"slack", "search", "words"}, {"mail", "list", "-f", "Inbox", "-u"}, {"mail", "read", "2"},
		{"powerbi", "slicers"}, {"powerbi", "read", "-r", "1"}, {"scroll", "-1"}, {"bookmarks", "some words"}, {"powerbi", "cache"},
	}
	for _, a := range ok {
		if err := Check(a); err != nil {
			t.Errorf("%v refused: %v", a, err)
		}
	}
	bad := [][]string{
		nil, {}, {"eval", "1"}, {"screenshot"}, {"close"}, {"stop"}, {"serve"}, {"mcp"}, {"profile-open", "clone"}, {"-j", "tabs"},
		{"mail", "move", "--yes"}, {"mail", "markread"}, {"mail", "flag"}, {"mail", "mkfolder"}, {"powerbi", "refresh"},
		{"powerbi", "cache", "clear"}, {"teams", "chats", "--yes"}, {"tabs", "-y"}, {"text", "-E"}, {"tabs", "--allow-eval"},
		{"text", "-F", "x.js"}, {"tabs", "--no-session"}, {"tabs", "--endpoint=http://x"}, {"tabs", "-jy"}, {"teams", "write"},
	}
	for _, a := range bad {
		if err := Check(a); err == nil {
			t.Errorf("%v was allowed", a)
		}
	}
}

func TestEvalIsOptIn(t *testing.T) {
	args := []string{"eval", "document.title"}
	if Check(args) == nil {
		t.Fatal("eval allowed by default")
	}
	if err := CheckEval(args, true); err != nil {
		t.Fatalf("eval refused with opt-in: %v", err)
	}
	for _, a := range [][]string{{"eval", "--file", "x.js"}, {"eval", "-F", "x.js"}, {"eval", "1", "--allow-eval"}, {"eval", "1", "--endpoint=http://x"}} {
		if CheckEval(a, true) == nil {
			t.Errorf("%v allowed with eval on", a)
		}
	}
}

func TestAlive(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("EDGEAI_STATE_DIR", dir)
	if _, ok := Alive(); ok {
		t.Fatal("alive without a state file")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	os.WriteFile(filepath.Join(dir, "orchestrator.json"), []byte(`{"port":`+strconv.Itoa(port)+`,"token":"x"}`), 0o600)
	if p, ok := Alive(); !ok || p != port {
		t.Fatalf("not alive: %d %v", p, ok)
	}
	ln.Close()
	if _, ok := Alive(); ok {
		t.Fatal("alive after the listener closed")
	}
}

func TestFindExe(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "edgeai.exe")
	os.WriteFile(exe, []byte("x"), 0o755)
	if got, err := FindExe(exe); err != nil || got != exe {
		t.Fatalf("explicit: %v %v", got, err)
	}
	t.Setenv(EnvExe, exe)
	if got, err := FindExe(""); err != nil || got != exe {
		t.Fatalf("env: %v %v", got, err)
	}
	t.Setenv(EnvExe, filepath.Join(dir, "missing.exe"))
	if _, err := FindExe(filepath.Join(dir, "nope")); err != nil && !strings.Contains(err.Error(), "edgeai not found") {
		t.Fatalf("unexpected: %v", err)
	}
}
