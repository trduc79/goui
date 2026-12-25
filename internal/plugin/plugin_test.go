package plugin

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func edge(t *testing.T) *Manifest {
	r, problems := Load()
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	m, err := r.Get("edge")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestEdgeAllowAndRefuse(t *testing.T) {
	m := edge(t)
	ok := [][]string{
		{"tabs"}, {"status"}, {"snapshot"}, {"teams", "chats", "--json"}, {"teams", "read", "--chat", "x", "-L", "5"},
		{"slack", "search", "words"}, {"mail", "list", "-f", "Inbox", "-u"}, {"mail", "read", "2"},
		{"powerbi", "slicers"}, {"powerbi", "read", "-r", "1"}, {"scroll", "-1"}, {"bookmarks", "some words"}, {"powerbi", "cache"},
		{"cyberark", "open"}, {"cyberark", "accounts"},
		{"profile-open", "OR"}, {"profile-open", "attach"},
	}
	for _, a := range ok {
		if err := m.Check(a, nil); err != nil {
			t.Errorf("%v refused: %v", a, err)
		}
	}
	bad := [][]string{
		nil, {}, {"eval", "1"}, {"screenshot"}, {"close"}, {"stop"}, {"serve"}, {"mcp"}, {"-j", "tabs"},
		{"mail", "move", "--yes"}, {"mail", "markread"}, {"mail", "flag"}, {"mail", "mkfolder"}, {"powerbi", "refresh"},
		{"powerbi", "cache", "clear"}, {"teams", "chats", "--yes"}, {"tabs", "-y"}, {"text", "-E"}, {"tabs", "--allow-eval"},
		{"cyberark", "connect", "0"},
		{"text", "-F", "x.js"}, {"tabs", "--no-session"}, {"tabs", "--endpoint=http://x"}, {"tabs", "-jy"}, {"teams", "write"},
		{"profile-open", "clone"}, {"profile-open", "OR", "--yes"}, {"profile-open"},
	}
	for _, a := range bad {
		if err := m.Check(a, nil); err == nil {
			t.Errorf("%v was allowed", a)
		}
	}
}

func TestCapabilities(t *testing.T) {
	m := edge(t)
	err := m.Check([]string{"eval", "document.title"}, nil)
	if err == nil || !strings.Contains(err.Error(), "-plugin-allow edge:eval") {
		t.Fatalf("eval without the capability: %v", err)
	}
	if err := m.Check([]string{"eval", "document.title"}, map[string]bool{"eval": true}); err != nil {
		t.Errorf("eval refused with the capability: %v", err)
	}
	for _, a := range [][]string{{"eval", "--file", "x.js"}, {"eval", "-F", "x.js"}, {"eval", "1", "--allow-eval"}, {"eval", "1", "--endpoint=http://x"}} {
		if m.Check(a, map[string]bool{"eval": true}) == nil {
			t.Errorf("%v allowed with eval on", a)
		}
	}
	clone := []string{"profile-open", "clone", "--profile", "Default", "--text", "work", "--yes"}
	if err := m.Check(clone, nil); err == nil || !strings.Contains(err.Error(), "edge:clone") {
		t.Errorf("clone without the capability: %v", err)
	}
	cl := map[string]bool{"clone": true}
	if err := m.Check(clone, cl); err != nil {
		t.Errorf("clone refused with the capability: %v", err)
	}
	for _, a := range [][]string{
		{"profile-open", "clone", "--user-data-dir", "x", "--yes"}, {"profile-open", "clone", "--endpoint", "x"},
		{"profile-open", "clone", "-y"}, {"profile-open", "clone", "--profile", "Default", "--force"},
	} {
		if m.Check(a, cl) == nil {
			t.Errorf("%v allowed", a)
		}
	}
	// A capability only adds what it lists.
	if m.Check([]string{"mail", "move", "--yes"}, cl) == nil || m.Check([]string{"close"}, cl) == nil {
		t.Error("a capability opened other commands")
	}
}

func TestLoadUserManifest(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "demo.json"), []byte(`{"name":"demo","exe":{"names":["demo.exe"]},"commands":[{"name":"list"},{"name":"get","subs":["a","b"]}],"blocked_flags":["danger"]}`), 0o600)
	os.WriteFile(filepath.Join(dir, "bad.json"), []byte(`{"name":"bad name"}`), 0o600)
	os.WriteFile(filepath.Join(dir, "broken.json"), []byte(`{`), 0o600)
	r, problems := Load(dir)
	if len(problems) != 2 {
		t.Fatalf("problems: %v", problems)
	}
	m, err := r.Get("demo")
	if err != nil {
		t.Fatal(err)
	}
	if m.Check([]string{"get", "a"}, nil) != nil || m.Check([]string{"get", "c"}, nil) == nil ||
		m.Check([]string{"list", "--danger"}, nil) == nil || m.Check([]string{"rm"}, nil) == nil {
		t.Error("user manifest rules not applied")
	}
	if r.Sources["demo"] == "built in" || r.Sources["edge"] != "built in" {
		t.Errorf("sources: %v", r.Sources)
	}
	if _, err := r.Get("nope"); err == nil || !strings.Contains(err.Error(), "known:") {
		t.Errorf("unknown plugin error: %v", err)
	}
}

func TestAliveUsesManifestState(t *testing.T) {
	m := edge(t)
	dir := t.TempDir()
	t.Setenv("EDGEAI_STATE_DIR", dir)
	if _, ok := m.Alive(); ok {
		t.Fatal("alive without a state file")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	os.WriteFile(filepath.Join(dir, "orchestrator.json"), []byte(`{"port":`+strconv.Itoa(port)+`,"token":"x"}`), 0o600)
	if p, ok := m.Alive(); !ok || p != port {
		t.Fatalf("not alive: %d %v", p, ok)
	}
	ln.Close()
	if _, ok := m.Alive(); ok {
		t.Fatal("alive after the listener closed")
	}
	nohub := &Manifest{Name: "x"}
	if _, ok := nohub.Alive(); !ok {
		t.Error("a plugin without a hub is always up")
	}
}

func TestFindExe(t *testing.T) {
	m := edge(t)
	dir := t.TempDir()
	exe := filepath.Join(dir, "edgeai.exe")
	os.WriteFile(exe, []byte("x"), 0o755)
	if got, err := m.FindExe(exe); err != nil || got != exe {
		t.Fatalf("explicit: %v %v", got, err)
	}
	t.Setenv("GOUI_EDGEAI", exe)
	if got, err := m.FindExe(""); err != nil || got != exe {
		t.Fatalf("env: %v %v", got, err)
	}
	t.Setenv("GOUI_EDGEAI", filepath.Join(dir, "missing.exe"))
	if _, err := m.FindExe(filepath.Join(dir, "nope")); err != nil && !strings.Contains(err.Error(), "program not found") {
		t.Fatalf("unexpected: %v", err)
	}
}

func TestWithProfile(t *testing.T) {
	r, _ := Load()
	m, _ := r.Get("edge")
	cases := []struct {
		args    []string
		profile string
		want    string
	}{
		{[]string{"tabs"}, "work", "tabs --use work"},
		{[]string{"teams", "chats", "--json"}, "work", "teams chats --json --use work"},
		{[]string{"tabs", "--use", "other"}, "work", "tabs --use other"}, // the call's own --use wins
		{[]string{"tabs", "--use=other"}, "work", "tabs --use=other"},
		{[]string{"profiles"}, "work", "profiles"}, // never for these
		{[]string{"session"}, "work", "session"},
		{[]string{"tabs"}, "", "tabs"},
	}
	for _, c := range cases {
		if got := strings.Join(m.withProfile(c.args, c.profile), " "); got != c.want {
			t.Errorf("withProfile(%v, %q) = %q, want %q", c.args, c.profile, got, c.want)
		}
	}
	// --use must pass the policy, or a caller could not name a profile itself.
	if err := m.Check([]string{"tabs", "--use", "work"}, nil); err != nil {
		t.Errorf("--use refused: %v", err)
	}
	for _, bad := range []string{"-x", "--yes", "a;b", "", " lead", "x/y"} {
		if ValidProfile(bad) {
			t.Errorf("ValidProfile(%q) = true", bad)
		}
	}
	for _, good := range []string{"work", "OR", "Profile 1", "a.b_c-d"} {
		if !ValidProfile(good) {
			t.Errorf("ValidProfile(%q) = false", good)
		}
	}
}

func TestGodisktalkManifest(t *testing.T) {
	r, problems := Load()
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	m, err := r.Get("godisktalk")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	job := `{"op":"blob.head","args":{"account":"a","container":"c","name":"x"}}`
	for _, a := range [][]string{{"op", "--json", job}, {"op", "--json=" + job}, {"ops"}, {"version"}} {
		if err := m.Check(a, nil); err != nil {
			t.Errorf("%v refused: %v", a, err)
		}
	}
	for _, a := range [][]string{
		{"op", "--job", "x.json"}, {"op", "--job", "-"}, {"op"}, {"op", "--json", job, "--allow-write"},
		{"agent"}, {"agent", "--allow", "x"}, {"mcp"}, {"web"}, {"run", "powershell.run"}, {"submit", "sql.select"}, {"cleanup"}, {"op", "--root", "x", "--json", job},
	} {
		if err := m.Check(a, nil); err == nil && !(len(a) == 1 && a[0] == "op") {
			t.Errorf("%v was allowed", a)
		}
	}
	// --allow-write needs the capability.
	err = m.Check([]string{"op", "--json", job, "--allow-write"}, nil)
	if err == nil || !strings.Contains(err.Error(), "-plugin-allow godisktalk:write") {
		t.Errorf("allow-write without the capability: %v", err)
	}
	if err := m.Check([]string{"op", "--json", job, "--allow-write"}, map[string]bool{"write": true}); err != nil {
		t.Errorf("allow-write with the capability: %v", err)
	}
	// Even with the capability, other flags stay refused.
	if err := m.Check([]string{"op", "--job", "f", "--allow-write"}, map[string]bool{"write": true}); err == nil {
		t.Error("--job allowed with the capability")
	}
}
