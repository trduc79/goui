package shellx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"goui/internal/shellreq"
)

// fakeExport collects what the disk path would have cut.
type fakeExport struct {
	req     ExportRequest
	rows    [][]any
	lines   []string
	feedErr error
	err     error
}

func (f *fakeExport) fn(r ExportRequest) (ExportReply, error) {
	f.req = r
	if f.err != nil {
		return ExportReply{}, f.err
	}
	err := r.Feed(func(c []any) error { f.rows = append(f.rows, c); return nil },
		func(l string) error { f.lines = append(f.lines, l); return nil })
	if err != nil {
		f.feedErr = err
		return ExportReply{}, err
	}
	return ExportReply{Rows: int64(len(f.rows)), Chunks: 1, Bytes: 99, Format: r.Format, Disk: "ok"}, nil
}

func streamSvc(t *testing.T, out string, res procResult, fe *fakeExport) *Service {
	t.Helper()
	s := sqlSvc(t, map[string]SQLHost{"rpt": {Server: "sqlprod01.corp.local", Auth: "windows"}}, "", nil)
	s.streamSQL = func(ctx context.Context, in sqlInput, consume func(io.Reader) error) (procResult, error) {
		return res, consume(strings.NewReader(out))
	}
	if fe != nil {
		s.SetExporter(fe.fn)
	}
	return s
}

const goodStream = `["id","name","amt"]
[1,"a",12.50]
[2,"b \"q\"",null]
#end 2
`

func sqlToDiskReq(q string, o shellreq.Opts) string {
	o.To = shellreq.ToDisk
	b, _ := json.Marshal(shellreq.SQLReq{Host: "rpt", Query: q, Opts: o})
	return string(b)
}

func TestSQLToDiskStreams(t *testing.T) {
	fe := &fakeExport{}
	s := streamSvc(t, goodStream, procResult{}, fe)
	out, err := s.SQL(context.Background(), sqlToDiskReq("SELECT 1", shellreq.Opts{Fmt: "jsonl"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(fe.rows) != 2 || fe.req.Format != "jsonl" || len(fe.req.Cols) != 3 || fe.req.Cols[2] != "amt" || fe.req.Verb != "rpt" || fe.req.Family != "sql" {
		t.Fatalf("export got %+v rows %v", fe.req, fe.rows)
	}
	if fe.rows[1][1] != `b "q"` || fe.rows[1][2] != nil || fe.rows[0][2].(interface{ String() string }).String() != "12.50" {
		t.Errorf("rows = %#v", fe.rows)
	}
	if strings.Contains(string(out), "SELECT") || !strings.Contains(string(out), `"rows"`) {
		t.Errorf("reply = %s", out)
	}
}

func TestSQLToDiskRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		s    *Service
		arg  string
		want string
	}{
		"no exporter":  {streamSvc(t, goodStream, procResult{}, nil), sqlToDiskReq("SELECT 1", shellreq.Opts{}), "disk path is off"},
		"bad format":   {streamSvc(t, goodStream, procResult{}, &fakeExport{}), sqlToDiskReq("SELECT 1", shellreq.Opts{Fmt: "xml"}), "csv or jsonl"},
		"guard stays":  {streamSvc(t, goodStream, procResult{}, &fakeExport{}), sqlToDiskReq("DELETE FROM t", shellreq.Opts{}), ""},
		"no end line":  {streamSvc(t, "[\"a\"]\n[1]\n", procResult{}, &fakeExport{}), sqlToDiskReq("SELECT 1", shellreq.Opts{}), "end marker"},
		"short row":    {streamSvc(t, "[\"a\",\"b\"]\n[1]\n#end 1\n", procResult{}, &fakeExport{}), sqlToDiskReq("SELECT 1", shellreq.Opts{}), "1 values"},
		"export fails": {streamSvc(t, goodStream, procResult{}, &fakeExport{err: errors.New("the staging folder is full")}), sqlToDiskReq("SELECT 1", shellreq.Opts{}), "staging folder"},
		"query fails": {streamSvc(t, "", procResult{Exit: 1, Stderr: "Login failed for user 'reader' on sqlprod01.corp.local"}, &fakeExport{}),
			sqlToDiskReq("SELECT 1", shellreq.Opts{}), "sql failed"},
	} {
		_, err := tc.s.SQL(context.Background(), tc.arg)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
		if err != nil && strings.Contains(err.Error(), "sqlprod01") {
			t.Errorf("%s: the server name leaked: %v", name, err)
		}
	}
}

func TestSQLToDiskCheckRequest(t *testing.T) {
	if err := CheckSQLRequest(shellreq.SQLReq{Query: "SELECT 1", Opts: shellreq.Opts{To: "disk", Fmt: "csv"}}); err != nil {
		t.Error(err)
	}
	if err := CheckSQLRequest(shellreq.SQLReq{Query: "SELECT 1", Opts: shellreq.Opts{To: "elsewhere"}}); err == nil {
		t.Error("an unknown destination was accepted")
	}
}
