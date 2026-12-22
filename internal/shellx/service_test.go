package shellx

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"goui/internal/shellreq"
)

func isWindows() bool { return runtime.GOOS == "windows" }

func writeFile(path, s string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(s), 0o600)
}

// newTestService makes a service whose az calls go to fake, recording the argument
// list az would have been started with.
func newTestService(t *testing.T, families string, mod func(*Config)) (*Service, *[][]string) {
	t.Helper()
	fams, err := ParseFamilies(families)
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Families: fams, Dir: t.TempDir(), Redact: true, NoRest: true}
	if mod != nil {
		mod(&cfg)
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		calls = append(calls, args)
		return procResult{Stdout: []byte(`[{"name":"p1"},{"name":"p2"}]`)}, nil
	}
	return s, &calls
}

func azArg(t *testing.T, r shellreq.AzReq) string {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func decodeReply(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("reply is not JSON: %s", b)
	}
	return m
}

// A requested family with nothing configured is a warning, not a failure: the
// helper still starts for the others.
func TestMissingSQLServerOnlyWarns(t *testing.T) {
	fams, _ := ParseFamilies("sql,az")
	s, err := New(Config{Families: fams, Dir: t.TempDir(), SQLHosts: map[string]SQLHost{}})
	if err != nil {
		t.Fatal(err)
	}
	if s.Config().Has("sql") {
		t.Error("sql was left on without a server")
	}
	if !s.Config().Has("az") {
		t.Error("az was dropped too")
	}
	if w := s.Warnings(); len(w) != 1 || !strings.Contains(w[0], "no server is configured") {
		t.Errorf("warnings = %v", w)
	}
	// sql alone: the service is still made, with no family.
	fams, _ = ParseFamilies("sql")
	s, err = New(Config{Families: fams, Dir: t.TempDir(), SQLHosts: map[string]SQLHost{}})
	if err != nil || s.Config().Has("sql") {
		t.Errorf("sql alone: %v, families %v", err, s.Config().Families)
	}
}

func TestParseFamilies(t *testing.T) {
	got, err := ParseFamilies("AZ, ps,az")
	if err != nil || strings.Join(got, ",") != "az,ps" {
		t.Errorf("families = %v, %v", got, err)
	}
	for _, bad := range []string{"adf", "bash", "az,zsh"} {
		if _, err := ParseFamilies(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if got, err := ParseFamilies(""); err != nil || len(got) != 0 {
		t.Errorf("empty = %v, %v", got, err)
	}
}

func TestNewNeedsAFamily(t *testing.T) {
	if _, err := New(Config{Dir: t.TempDir()}); err == nil {
		t.Error("a service with no family was created")
	}
	if _, err := New(Config{Families: []string{"az"}, Dir: t.TempDir(), Audit: "loud"}); err == nil {
		t.Error("bad audit mode accepted")
	}
}

func TestAzEndToEnd(t *testing.T) {
	s, calls := newTestService(t, "az", nil)
	ctx := context.Background()
	if _, err := s.Ctx(ctx, `{"op":"set","kv":{"rg":"rg-data","df":"adf-prod","sub":"My Sub"}}`); err != nil {
		t.Fatal(err)
	}
	out, err := s.Az(ctx, azArg(t, shellreq.AzReq{
		Args: []string{"datafactory", "pipeline", "list", "-g", "@rg", "--factory-name", "@df"}, Query: "[].{name:name}"}))
	if err != nil {
		t.Fatal(err)
	}
	want := "datafactory pipeline list -g rg-data --factory-name adf-prod --query [].{name:name} --subscription My Sub -o json --only-show-errors"
	if len(*calls) != 1 || strings.Join((*calls)[0], " ") != want {
		t.Fatalf("az was started with %q, want %q", *calls, want)
	}
	rep := decodeReply(t, out)
	if rep["n"].(float64) != 2 || len(rep["rows"].([]any)) != 2 || rep["cols"].([]any)[0] != "name" {
		t.Errorf("reply = %s", out)
	}
	if strings.ContainsAny(string(out), "\n") {
		t.Errorf("reply has a newline: %s", out)
	}
}

func TestAzSubscriptionIsNotAddedWhereInvalid(t *testing.T) {
	s, calls := newTestService(t, "az", nil)
	_, _ = s.Ctx(context.Background(), `{"op":"set","kv":{"sub":"S1"}}`)
	for _, args := range [][]string{{"account", "list"}, {"version"}} {
		if _, err := s.Az(context.Background(), azArg(t, shellreq.AzReq{Args: args})); err != nil {
			t.Fatal(err)
		}
	}
	// An explicit --subscription wins over the context.
	_, _ = s.Az(context.Background(), azArg(t, shellreq.AzReq{Args: []string{"group", "list", "--subscription", "S2"}}))
	for _, c := range (*calls)[:2] {
		if strings.Contains(strings.Join(c, " "), "--subscription") {
			t.Errorf("--subscription added to %v", c)
		}
	}
	if j := strings.Join((*calls)[2], " "); strings.Count(j, "--subscription") != 1 || !strings.Contains(j, "S2") {
		t.Errorf("explicit subscription: %s", j)
	}
}

func TestAzRefusesBeforeRunning(t *testing.T) {
	s, calls := newTestService(t, "az", nil)
	for _, req := range []shellreq.AzReq{
		{Args: []string{"account", "get-access-token"}},
		{Args: []string{"datafactory", "pipeline", "delete", "--name", "p"}},
		{Args: []string{"group", "list", "-o", "tsv"}},
		{Args: []string{"group", "list", "-g", "@missing"}},
		{Args: []string{"group", "show", "-n", "@file.json"}},
		{Args: []string{"group", "list", "--query", "[].name"}, Query: "[].id"}, // query given twice
		{Args: []string{"datafactory", "pipeline-run", "show", "--run-id", "#deadbeef"}},
		{Args: nil},
	} {
		if _, err := s.Az(context.Background(), azArg(t, req)); err == nil {
			t.Errorf("%v was accepted", req.Args)
		}
	}
	if len(*calls) != 0 {
		t.Errorf("az was started for refused requests: %v", *calls)
	}
	// Unknown request fields are an error, not ignored.
	if _, err := s.Az(context.Background(), `{"args":["group","list"],"shell":"cmd"}`); err == nil {
		t.Error("an unknown field was ignored")
	}
}

func TestAzFamilyOff(t *testing.T) {
	s, calls := newTestService(t, "ps", nil)
	_, err := s.Az(context.Background(), azArg(t, shellreq.AzReq{Args: []string{"group", "list"}}))
	if err == nil || !strings.Contains(err.Error(), "-shell az") || len(*calls) != 0 {
		t.Errorf("az ran with the family off: %v", err)
	}
	s2, _ := newTestService(t, "az", nil)
	if _, err := s2.PS(context.Background(), `{"script":"1"}`); err == nil || !strings.Contains(err.Error(), "-shell ps") {
		t.Errorf("ps ran with the family off: %v", err)
	}
}

func TestAzErrorMapping(t *testing.T) {
	s, _ := newTestService(t, "az", nil)
	cases := []struct {
		res  procResult
		want string
	}{
		{procResult{Exit: 1, Stderr: "ERROR: Please run 'az login' to setup account."}, "not logged in"},
		{procResult{Exit: 1, Stderr: "AADSTS70043: The refresh token has expired"}, "not logged in"},
		{procResult{Exit: 2, Stderr: "ERROR: 'datafactory' is misspelled or not recognized by the system."}, "extension add --name datafactory"},
		{procResult{Exit: 3, Stderr: "line1\nERROR: The Resource 'x' was not found\n"}, "was not found"},
		{procResult{Exit: 3, Stderr: "Authorization: Bearer eyJhbGciOi\nERROR: denied\n"}, "denied"},
	}
	for _, c := range cases {
		res := c.res
		s.runAz = func(ctx context.Context, args []string) (procResult, error) { return res, nil }
		_, err := s.Az(context.Background(), azArg(t, shellreq.AzReq{Args: []string{"group", "list"}}))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("stderr %q gave %v, want %q", c.res.Stderr, err, c.want)
		}
		if err != nil && strings.Contains(strings.ToLower(err.Error()), "bearer") {
			t.Errorf("a credential line reached the error: %v", err)
		}
	}
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		return procResult{Stdout: []byte("Welcome to az")}, nil
	}
	if _, err := s.Az(context.Background(), azArg(t, shellreq.AzReq{Args: []string{"group", "list"}})); err == nil || !strings.Contains(err.Error(), "not JSON") {
		t.Errorf("non-JSON output: %v", err)
	}
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		return procResult{Stdout: []byte("[]"), Truncated: true}, nil
	}
	if _, err := s.Az(context.Background(), azArg(t, shellreq.AzReq{Args: []string{"group", "list"}})); err == nil {
		t.Error("truncated output accepted")
	}
}

func TestAzTimeout(t *testing.T) {
	s, _ := newTestService(t, "az", nil)
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		<-ctx.Done()
		return procResult{}, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := s.Az(ctx, azArg(t, shellreq.AzReq{Args: []string{"group", "list"}}))
	if err == nil || !strings.Contains(err.Error(), "did not finish") {
		t.Errorf("timeout = %v", err)
	}
}

func TestAzOptions(t *testing.T) {
	s, _ := newTestService(t, "az", nil)
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		return procResult{Stdout: []byte(`[{"name":"a","id":"A1B2C3D4-0000-1111-2222-333344445555"},{"name":"b","id":"B2C3D4E5-0000-1111-2222-333344445555"}]`)}, nil
	}
	out, err := s.Az(context.Background(), azArg(t, shellreq.AzReq{
		Args: []string{"group", "list"}, Opts: shellreq.Opts{Cols: []string{"id"}, MaxRows: 1, FullIDs: true}}))
	if err != nil {
		t.Fatal(err)
	}
	rep := decodeReply(t, out)
	rows := rep["rows"].([]any)
	if len(rows) != 1 || rep["more"] != true || rep["n"].(float64) != 2 ||
		rows[0].([]any)[0] != "A1B2C3D4-0000-1111-2222-333344445555" || len(rep["cols"].([]any)) != 1 {
		t.Errorf("options not applied: %s", out)
	}
}

func TestCtxOp(t *testing.T) {
	s, _ := newTestService(t, "az", nil)
	ctx := context.Background()
	out, err := s.Ctx(ctx, `{"op":"set","kv":{"rg":"rg1"}}`)
	if err != nil || !strings.Contains(string(out), `"rg"`) || !strings.Contains(string(out), `"rg1"`) {
		t.Errorf("set = %s, %v", out, err)
	}
	if _, err := s.Ctx(ctx, `{"op":"set","kv":{"rg":"a;b"}}`); err == nil {
		t.Error("a bad value was accepted")
	}
	if _, err := s.Ctx(ctx, `{"op":"set"}`); err == nil {
		t.Error("an empty set was accepted")
	}
	if _, err := s.Ctx(ctx, `{"op":"drop"}`); err == nil {
		t.Error("an unknown op was accepted")
	}
	out, err = s.Ctx(ctx, `{"op":"unset","keys":["rg"]}`)
	if err != nil || strings.Contains(string(out), `"rg1"`) {
		t.Errorf("unset = %s, %v", out, err)
	}
	// The context survives a new service on the same folder (a helper restart).
	_, _ = s.Ctx(ctx, `{"op":"set","kv":{"df":"adf1"}}`)
	again, err := New(s.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := again.ctx.Get("df"); v != "adf1" {
		t.Errorf("df after restart = %q", v)
	}
}

func TestAuditLog(t *testing.T) {
	s, _ := newTestService(t, "az", nil)
	argSecret := "values=topsecretvalue"
	_, _ = s.Az(context.Background(), azArg(t, shellreq.AzReq{Args: []string{"datafactory", "pipeline-run", "query-by-factory", "--filters", argSecret}}))
	_, _ = s.Az(context.Background(), azArg(t, shellreq.AzReq{Args: []string{"account", "get-access-token"}}))
	b, err := os.ReadFile(filepath.Join(s.cfg.Dir, "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d audit lines: %s", len(lines), b)
	}
	if strings.Contains(string(b), "topsecretvalue") {
		t.Error("hash mode wrote argument values")
	}
	var first, second map[string]any
	_ = json.Unmarshal([]byte(lines[0]), &first)
	_ = json.Unmarshal([]byte(lines[1]), &second)
	if first["verb"] != "datafactory pipeline-run query-by-factory" || len(first["args_sha256"].(string)) != 64 || first["exit"].(float64) != 0 {
		t.Errorf("first entry: %v", first)
	}
	if second["exit"].(float64) == 0 || !strings.Contains(second["err"].(string), "token") {
		t.Errorf("a refused call must be audited with its reason: %v", second)
	}

	// Full mode keeps the arguments; off writes nothing.
	full, _ := newTestService(t, "az", func(c *Config) { c.Audit = "full" })
	_, _ = full.Az(context.Background(), azArg(t, shellreq.AzReq{Args: []string{"group", "list", "-g", "rg9"}}))
	fb, _ := os.ReadFile(filepath.Join(full.cfg.Dir, "audit.jsonl"))
	if !strings.Contains(string(fb), `"rg9"`) {
		t.Errorf("full mode: %s", fb)
	}
	off, _ := newTestService(t, "az", func(c *Config) { c.Audit = "off" })
	_, _ = off.Az(context.Background(), azArg(t, shellreq.AzReq{Args: []string{"group", "list"}}))
	if _, err := os.Stat(filepath.Join(off.cfg.Dir, "audit.jsonl")); err == nil {
		t.Error("audit off still wrote a file")
	}
}

func TestAuditRotates(t *testing.T) {
	dir := t.TempDir()
	a := &auditLog{path: filepath.Join(dir, "audit.jsonl"), mode: "hash"}
	if err := writeFile(a.path, strings.Repeat("x", auditMaxBytes+1)); err != nil {
		t.Fatal(err)
	}
	a.write(auditEntry{Op: "az", Family: "az"})
	if _, err := os.Stat(a.path + ".1"); err != nil {
		t.Error("the old log was not kept as .1")
	}
	if st, _ := os.Stat(a.path); st == nil || st.Size() > 1000 {
		t.Error("a fresh log was not started")
	}
}

func TestWinQuote(t *testing.T) {
	for in, want := range map[string]string{
		"plain":        "plain",
		"":             `""`,
		"has space":    `"has space"`,
		`say "hi"`:     `"say \"hi\""`,
		`C:\dir name\`: `"C:\dir name\\"`,
	} {
		if got := winQuote(in); got != want {
			t.Errorf("winQuote(%q) = %s, want %s", in, got, want)
		}
	}
	tool := azTool{exe: `C:\az\az.cmd`, viaCmd: true}
	if _, err := tool.spec([]string{"group", "list", "--query", "a | b"}); err == nil && isWindows() {
		t.Error("a pipe was passed to cmd.exe")
	}
}

func TestAzSpecUsesPythonDirectly(t *testing.T) {
	tool := azTool{exe: `C:\CLI2\python.exe`, pre: []string{"-IBm", "azure.cli"}}
	spec, err := tool.spec([]string{"group", "list", "--query", "value[?a=='b'] | [0]"})
	if err != nil {
		t.Fatal(err)
	}
	if spec.Exe != tool.exe || spec.RawCmdLine != "" || len(spec.Args) != 6 || spec.Args[0] != "-IBm" || spec.Args[5] != "value[?a=='b'] | [0]" {
		t.Errorf("spec = %+v", spec)
	}
	env := strings.Join(spec.Env, " ")
	for _, want := range []string{"AZURE_CORE_COLLECT_TELEMETRY=false", "AZURE_EXTENSION_USE_DYNAMIC_INSTALL=no", "PYTHONIOENCODING=utf-8"} {
		if !strings.Contains(env, want) {
			t.Errorf("env lacks %s", want)
		}
	}
}

func TestCapWriter(t *testing.T) {
	var w capWriter
	w.max = 10
	n, err := w.Write([]byte("0123456789ABC"))
	if n != 13 || err != nil || w.buf.String() != "0123456789" || !w.truncated {
		t.Errorf("head: %d %v %q %v", n, err, w.buf.String(), w.truncated)
	}
	var tl capWriter
	tl.max, tl.tail = 5, true
	_, _ = tl.Write([]byte("abc"))
	_, _ = tl.Write([]byte("defgh"))
	if tl.buf.String() != "defgh" || !tl.truncated {
		t.Errorf("tail: %q", tl.buf.String())
	}
}
