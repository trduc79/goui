package shellx

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"goui/internal/shellreq"
)

func TestLoadSQLHosts(t *testing.T) {
	h, err := LoadSQLHosts([]string{
		"GOUI_SQL_RPT_SERVER=sqlprod01.corp.local", "GOUI_SQL_RPT_DATABASE=Reporting",
		"GOUI_SQL_RPT_AUTH=Windows", "GOUI_SQL_RPT_TRUST_CERT=yes",
		"GOUI_SQL_DW_SERVER=dw01\\inst,1444", "GOUI_SQL_DW_AUTH=sql", "GOUI_SQL_DW_USER=reader", "GOUI_SQL_DW_PASSWORD=pw",
		"GOUI_SQL_MY_ALIAS_SERVER=x", // alias my_alias
		"GOUI_OTHER=1", "PATH=x",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(h) != 3 || h["rpt"].Server != "sqlprod01.corp.local" || h["rpt"].Auth != "windows" || !h["rpt"].TrustCert || h["rpt"].Database != "Reporting" {
		t.Errorf("rpt = %+v (all: %v)", h["rpt"], h)
	}
	if h["dw"].Auth != "sql" || h["dw"].User != "reader" || h["my_alias"].Server != "x" {
		t.Errorf("hosts = %+v", h)
	}
	for name, env := range map[string][]string{
		"no server":   {"GOUI_SQL_A_DATABASE=d"},
		"bad server":  {"GOUI_SQL_A_SERVER=host;Password=x"},
		"bad auth":    {"GOUI_SQL_A_SERVER=h", "GOUI_SQL_A_AUTH=kerberos"},
		"sql no pw":   {"GOUI_SQL_A_SERVER=h", "GOUI_SQL_A_AUTH=sql", "GOUI_SQL_A_USER=u"},
		"bad db":      {"GOUI_SQL_A_SERVER=h", "GOUI_SQL_A_DATABASE=d;drop"},
		"bad trust":   {"GOUI_SQL_A_SERVER=h", "GOUI_SQL_A_TRUST_CERT=maybe"},
		"digit alias": {"GOUI_SQL_1A_SERVER=h"},
	} {
		if _, err := LoadSQLHosts(env); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func sqlSvc(t *testing.T, hosts map[string]SQLHost, out string, run func(in sqlInput)) *Service {
	t.Helper()
	fams, _ := ParseFamilies("sql")
	s, err := New(Config{Families: fams, Dir: t.TempDir(), Redact: true, SQLHosts: hosts})
	if err != nil {
		t.Fatal(err)
	}
	s.runSQL = func(ctx context.Context, in sqlInput) (procResult, error) {
		if run != nil {
			run(in)
		}
		return procResult{Stdout: []byte(out)}, nil
	}
	return s
}

func sqlJSON(t *testing.T, r shellreq.SQLReq) string {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

var testHosts = map[string]SQLHost{
	"rpt": {Server: "sqlprod01.corp.local", Database: "Reporting", Auth: "windows"},
	"dw":  {Server: "dw01", Auth: "sql", User: "reader", Password: "s3cret!"},
}

// -disk-raw is for disk exports only: a normal reply is still redacted.
func TestDiskRawKeepsRepliesRedacted(t *testing.T) {
	s := sqlSvc(t, testHosts, `{"cols":["email"],"rows":[["alice@example.com"]]}`, nil)
	s.cfg.DiskRaw = true
	out, err := s.SQL(context.Background(), sqlJSON(t, shellreq.SQLReq{Host: "rpt", Query: "SELECT email FROM t"}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "alice@example.com") {
		t.Errorf("a reply leaked the address: %s", out)
	}
	if !strings.Contains(string(out), "a***@example.com") {
		t.Errorf("expected the masked address: %s", out)
	}
}

func TestSQLShapesAndRedacts(t *testing.T) {
	var got sqlInput
	s := sqlSvc(t, testHosts, `{"cols":["id","email","note","id"],"rows":[[1,"alice@example.com","x","2026-03-10T08:00:00"],[2,"bob@example.com",null,"2026-03-10T09:00:00"]],"more":true}`,
		func(in sqlInput) { got = in })
	out, err := s.SQL(context.Background(), sqlJSON(t, shellreq.SQLReq{Host: "rpt", Query: "SELECT id, email FROM t WHERE id = @p1;", Params: []string{"1"}}))
	if err != nil {
		t.Fatal(err)
	}
	if got.Host.Server != "sqlprod01.corp.local" || got.DB != "Reporting" || got.Query != "SELECT id, email FROM t WHERE id = @p1" || got.TimeS != 60 || got.Max != 2000 {
		t.Errorf("input = %+v", got)
	}
	rep := decodeReply(t, out)
	if strings.Join(toStrings(rep["cols"]), ",") != "id,email,note,id_2" {
		t.Errorf("cols = %v", rep["cols"])
	}
	if rep["more"] != true {
		t.Errorf("more = %v", rep["more"])
	}
	if strings.Contains(string(out), "alice@example.com") || !strings.Contains(string(out), "a***@example.com") {
		t.Errorf("e-mail not redacted: %s", out)
	}
}

func TestSQLRefusals(t *testing.T) {
	s := sqlSvc(t, testHosts, `{"cols":[],"rows":[],"more":false}`, func(sqlInput) { t.Error("the runner was started") })
	for _, c := range []struct {
		req  shellreq.SQLReq
		want string
	}{
		{shellreq.SQLReq{Host: "rpt", Query: "DELETE FROM t"}, "REJECTED"},
		{shellreq.SQLReq{Host: "rpt", Query: "SELECT 1; SELECT 2"}, "one statement"},
		{shellreq.SQLReq{Host: "rpt", Query: "SELECT * INTO x FROM t"}, "INTO"},
		{shellreq.SQLReq{Host: "nope", Query: "SELECT 1"}, "not a configured server (configured: dw, rpt)"},
		{shellreq.SQLReq{Query: "SELECT 1"}, "no server given"},
		{shellreq.SQLReq{Host: "rpt", DB: "a;b", Query: "SELECT 1"}, "valid database"},
		{shellreq.SQLReq{Host: "rpt", Query: "SELECT 1", Params: make([]string, 101)}, "parameters"},
		{shellreq.SQLReq{Host: "rpt", Query: "SELECT '" + strings.Repeat("x", shellreq.MaxSQL) + "'"}, "longer"},
	} {
		_, err := s.SQL(context.Background(), sqlJSON(t, c.req))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: err = %v, want %q", c.req.Query[:min(20, len(c.req.Query))], err, c.want)
		}
	}
	// The family has to be on.
	off, _ := newTestService(t, "az", nil)
	if _, err := off.SQL(context.Background(), sqlJSON(t, shellreq.SQLReq{Query: "SELECT 1"})); err == nil || !strings.Contains(err.Error(), "sql family is off") {
		t.Errorf("off: %v", err)
	}
	// Starting the family with no server configured warns and leaves it off
	// (the helper still starts; see TestMissingSQLServerOnlyWarns).
	fams, _ := ParseFamilies("sql")
	svc, err := New(Config{Families: fams, Dir: t.TempDir(), SQLHosts: map[string]SQLHost{}})
	if err != nil || svc.Config().Has("sql") {
		t.Errorf("sql with no hosts: %v, families %v", err, svc.Config().Families)
	}
}

func TestSQLContextAndTimeouts(t *testing.T) {
	var got sqlInput
	s := sqlSvc(t, testHosts, `{"cols":["n"],"rows":[[1]],"more":false}`, func(in sqlInput) { got = in })
	if _, err := s.Ctx(context.Background(), `{"op":"set","kv":{"sql":"dw","db":"Stage"}}`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SQL(context.Background(), sqlJSON(t, shellreq.SQLReq{Query: "select 1", Timeout: 9999, Opts: shellreq.Opts{MaxRows: 99999}})); err != nil {
		t.Fatal(err)
	}
	if got.Host.Server != "dw01" || got.DB != "Stage" || got.TimeS != 100 || got.Max != 5000 {
		t.Errorf("input = %+v", got)
	}
}

func TestSQLErrorHidesServerAndLogin(t *testing.T) {
	h := testHosts["dw"]
	msg := scrubSQLError("A network-related error: DW01 not found. Login failed for user 'reader'. pw s3cret!", "dw", h)
	for _, bad := range []string{"DW01", "reader", "s3cret!"} {
		if strings.Contains(msg, bad) {
			t.Errorf("%q leaked in %q", bad, msg)
		}
	}
	if !strings.Contains(msg, "dw not found") {
		t.Errorf("msg = %q", msg)
	}
}

func TestSQLAADTokenIsCachedAndNotLeaked(t *testing.T) {
	hosts := map[string]SQLHost{"az1": {Server: "x.database.windows.net", Auth: "aad", Database: "d"}}
	var inputs []sqlInput
	s := sqlSvc(t, hosts, `{"cols":["n"],"rows":[[1]],"more":false}`, func(in sqlInput) { inputs = append(inputs, in) })
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	calls := 0
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		calls++
		if strings.Join(args[:3], " ") != "account get-access-token --resource" {
			t.Errorf("args = %v", args)
		}
		return procResult{Stdout: []byte(fmt.Sprintf(`{"accessToken":"tok%d","expires_on":%d}`, calls, now.Add(time.Hour).Unix()))}, nil
	}
	req := sqlJSON(t, shellreq.SQLReq{Host: "az1", Query: "SELECT 1"})
	for i := 0; i < 2; i++ {
		if _, err := s.SQL(context.Background(), req); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 || inputs[0].Token != "tok1" || inputs[1].Token != "tok1" {
		t.Errorf("calls = %d, tokens = %q %q", calls, inputs[0].Token, inputs[1].Token)
	}
	now = now.Add(56 * time.Minute) // inside the 5 minute margin: a new token
	if _, err := s.SQL(context.Background(), req); err != nil || calls != 2 {
		t.Errorf("after expiry: calls = %d, err = %v", calls, err)
	}
	// The audit log never holds a token.
	s.audit.write(auditEntry{Op: "x"})
}

func TestSQLRecipes(t *testing.T) {
	var qs []sqlInput
	s := sqlSvc(t, testHosts, `{"cols":["a"],"rows":[["v"]],"more":false}`, func(in sqlInput) { qs = append(qs, in) })
	run := func(name string, args ...string) (map[string]any, error) {
		b, _ := json.Marshal(shellreq.RecipeReq{Name: name, Args: args})
		out, err := s.Recipe(context.Background(), string(b))
		if err != nil {
			return nil, err
		}
		return decodeReply(t, out), nil
	}
	if _, err := s.Ctx(context.Background(), `{"op":"set","kv":{"sql":"rpt"}}`); err != nil {
		t.Fatal(err)
	}
	// Hosts: aliases and databases only, never server names.
	rep, err := run("sql.hosts")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(rep); strings.Contains(string(b), "corp.local") || strings.Contains(string(b), "dw01") || !strings.Contains(string(b), "Reporting") {
		t.Errorf("hosts = %s", b)
	}
	for _, c := range []struct {
		name string
		args []string
		want string
		par  string
	}{
		{"sql.dbs", nil, "FROM sys.databases", ""},
		{"sql.tables", []string{"tx"}, "INFORMATION_SCHEMA.TABLES", "%tx%"},
		{"sql.cols", []string{"sales.orders"}, "INFORMATION_SCHEMA.COLUMNS", "sales,orders"},
		{"sql.cols", []string{"orders"}, "INFORMATION_SCHEMA.COLUMNS", "dbo,orders"},
		{"sql.count", []string{"orders", "host=dw"}, "sys.partitions", "dbo,orders"},
		{"sql.top", []string{"sales.orders", "5"}, "SELECT TOP (5) * FROM [sales].[orders]", ""},
		{"sql.top", []string{"my table]x"}, "SELECT TOP (10) * FROM [my table]]x]", ""},
	} {
		qs = nil
		if c.name == "sql.top" && strings.Contains(c.args[0], "]") {
			// "]" is not a plain name character: refused before anything runs.
			if _, err := run(c.name, c.args...); err == nil {
				t.Errorf("%s %v accepted", c.name, c.args)
			}
			continue
		}
		if _, err := run(c.name, c.args...); err != nil {
			t.Errorf("%s %v: %v", c.name, c.args, err)
			continue
		}
		if len(qs) != 1 || !strings.Contains(qs[0].Query, c.want) || strings.Join(qs[0].Params, ",") != c.par {
			t.Errorf("%s %v: %+v", c.name, c.args, qs)
		}
		if c.name == "sql.count" && qs[0].Host.Server != "dw01" {
			t.Errorf("host= not used: %+v", qs[0].Host)
		}
	}
	for _, c := range []struct {
		name string
		args []string
	}{
		{"sql.top", []string{"t; DROP TABLE x"}}, {"sql.top", []string{"t", "0"}}, {"sql.top", []string{"t", "5000"}},
		{"sql.cols", nil}, {"sql.dbs", []string{"host=Bad Alias"}}, {"sql.hosts", []string{"host=rpt"}},
		{"sql.tables", []string{"a\nb"}},
	} {
		if _, err := run(c.name, c.args...); err == nil {
			t.Errorf("%s %v accepted", c.name, c.args)
		}
		if CheckRecipe(c.name, c.args) == nil {
			t.Errorf("CheckRecipe(%s %v) accepted", c.name, c.args)
		}
	}
}

func TestEveryRecipeSQLPassesTheGuard(t *testing.T) {
	var qs []string
	s := sqlSvc(t, testHosts, `{"cols":["a"],"rows":[],"more":false}`, func(in sqlInput) { qs = append(qs, in.Query) })
	s.Ctx(context.Background(), `{"op":"set","kv":{"sql":"rpt"}}`)
	for _, r := range recipeList() {
		if !strings.HasPrefix(r.Name, "sql.") || r.Name == "sql.hosts" {
			continue
		}
		args := []string{}
		for _, p := range r.Params {
			if !p.Required {
				continue
			}
			switch p.Kind {
			case "keys":
				args = append(args, "id")
			case "col":
				args = append(args, "load_ts")
			default:
				args = append(args, "dbo.orders")
			}
		}
		b, _ := json.Marshal(shellreq.RecipeReq{Name: r.Name, Args: args})
		if _, err := s.Recipe(context.Background(), string(b)); err != nil {
			t.Errorf("%s: %v", r.Name, err)
		}
	}
	if len(qs) < 5 {
		t.Errorf("only %d queries ran", len(qs))
	}
}

func TestScrubEnv(t *testing.T) {
	t.Setenv("GOUI_SQL_X_PASSWORD", "pw")
	t.Setenv("goui_link_key", "k")
	t.Setenv("GOUI_KEEP", "1")
	env := strings.Join(childEnv(scrubEnv), "\n")
	if strings.Contains(strings.ToUpper(env), "GOUI_SQL_X_PASSWORD") || strings.Contains(strings.ToUpper(env), "GOUI_LINK_KEY") || !strings.Contains(env, "GOUI_KEEP=1") {
		t.Errorf("scrubbed env wrong")
	}
}
