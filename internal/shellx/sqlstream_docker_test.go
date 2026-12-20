//go:build windows

package shellx

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"goui/internal/disktalk"
	"goui/internal/shellreq"
)

// A real SQL Server in a throwaway Docker container, the real PowerShell template,
// and the real disk path with the helper and the collector sharing one folder (the
// folder stands in for the redirected drive). Skipped unless
//
//	GOUI_TEST_SQL_ADDR=localhost,14333   GOUI_TEST_SQL_PW=<sa password>
//
// are set. Nothing about the server goes into the repository.
func TestSQLToDiskDocker(t *testing.T) { runSQLToDiskDocker(t, false) }

// The PowerShell fallback (no Add-Type) must write the same data.
func TestSQLToDiskDockerFallback(t *testing.T) { runSQLToDiskDocker(t, true) }

func runSQLToDiskDocker(t *testing.T, noFast bool) {
	addr, pw := os.Getenv("GOUI_TEST_SQL_ADDR"), os.Getenv("GOUI_TEST_SQL_PW")
	if addr == "" || pw == "" {
		t.Skip("set GOUI_TEST_SQL_ADDR and GOUI_TEST_SQL_PW to run against a SQL Server container")
	}
	if _, err := findPS("", false); err != nil {
		t.Skip(err)
	}
	rows := 120000
	if noFast {
		rows = 20000
	}
	if v := os.Getenv("GOUI_TEST_SQL_ROWS"); v != "" {
		fmt.Sscan(v, &rows)
	}

	share, state, recv := t.TempDir(), t.TempDir(), t.TempDir()
	keys := disktalk.NewKeys([]byte("0123456789abcdef0123456789abcdef"))
	ns := keys.Namespace("test\\user")
	h, err := disktalk.NewHelper(disktalk.Config{Remote: share, StateDir: state, Keys: keys, Namespace: ns,
		Sizing: disktalk.Sizing{Target: time.Second, Min: 64 << 10, Max: 1 << 20}, AckEvery: 50 * time.Millisecond,
		HostMinFree: -1, LocalMin: -1, Free: func(string) (int64, error) { return 1 << 40, nil }})
	if err != nil {
		t.Fatal(err)
	}
	h.Start()
	defer h.Close()
	c, err := disktalk.NewCollector(disktalk.CollectorConfig{Dir: share, RecvDir: recv, Keys: keys, AckEvery: 50 * time.Millisecond, MinFree: -1,
		Free: func(string) (int64, error) { return 1 << 40, nil }})
	if err != nil {
		t.Fatal(err)
	}
	c.Start(50 * time.Millisecond)
	defer c.Close()

	fams, _ := ParseFamilies("sql")
	s, err := New(Config{Families: fams, Dir: t.TempDir(), Redact: false, Audit: "full",
		SQLHosts: map[string]SQLHost{"dock": {Server: addr, Auth: "sql", User: "sa", Password: pw, TrustCert: true}}})
	if err != nil {
		t.Fatal(err)
	}
	s.sqlNoFast = noFast
	s.SetExporter(func(r ExportRequest) (ExportReply, error) {
		tr, err := h.Export(disktalk.Source{Job: r.Job, Family: r.Family, Verb: r.Verb, Format: r.Format, Cols: r.Cols, Class: 1, Feed: r.Feed})
		if err != nil {
			return ExportReply{}, err
		}
		st := h.StatusOf(tr)
		return ExportReply{Rows: st.Rows, Chunks: st.XN, Bytes: st.XT, Format: st.Fmt, Disk: st.Disk}, nil
	})

	// Every value type the reader converts, with awkward text, and NULLs.
	query := fmt.Sprintf(`
WITH n AS (SELECT TOP (%d) ROW_NUMBER() OVER (ORDER BY (SELECT 1)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b)
SELECT i AS id,
  CAST(i AS bigint) * 4294967296 AS big,
  CAST(i AS decimal(18,4)) / 8 AS amt,
  CAST(i AS float) / 3 AS ratio,
  CASE WHEN i %% 7 = 0 THEN NULL ELSE N'caf' + NCHAR(233) + N' "q", line' + CHAR(10) + N'two ' + CAST(i AS nvarchar(20)) END AS txt,
  CAST(i %% 2 AS bit) AS flag,
  DATEADD(second, i, CAST('2026-01-01T00:00:00' AS datetime2(3))) AS ts,
  CAST(HASHBYTES('MD5', CAST(i AS varchar(20))) AS uniqueidentifier) AS g,
  HASHBYTES('MD5', CAST(i AS varchar(20))) AS bin,
  N'日本語-' + CAST(i AS nvarchar(20)) AS uni
FROM n ORDER BY i`, rows)

	arg, _ := json.Marshal(shellreq.SQLReq{Host: "dock", Query: query, Timeout: 90, Opts: shellreq.Opts{To: shellreq.ToDisk}})
	t0 := time.Now()
	out, err := s.SQL(context.Background(), string(arg))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d rows cut in %v, reply %s", rows, time.Since(t0).Round(time.Millisecond), out)

	deadline := time.Now().Add(60 * time.Second)
	var rcv *disktalk.Recv
	for {
		items := c.List()
		if len(items) == 1 && items[0].Done {
			if rcv, err = c.Find(items[0].XID); err != nil {
				t.Fatal(err)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("transfer not complete: %+v", items)
		}
		time.Sleep(50 * time.Millisecond)
	}
	raw, err := os.ReadFile(rcv.Output)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("received %d B gz, %d B plain, sha256 %x", len(raw), len(plain), sha256.Sum256(raw))

	recs, err := csv.NewReader(bytes.NewReader(plain)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != rows+1 {
		t.Fatalf("got %d records, want header + %d rows", len(recs), rows)
	}
	if strings.Join(recs[0], ",") != "id,big,amt,ratio,txt,flag,ts,g,bin,uni" {
		t.Errorf("header = %v", recs[0])
	}
	for _, i := range []int{1, 7, 8, rows / 2, rows} {
		r := recs[i]
		wantTxt := fmt.Sprintf("caf\u00e9 \"q\", line\ntwo %d", i)
		if i%7 == 0 {
			wantTxt = ""
		}
		wantTS := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(i) * time.Second).Format("2006-01-02T15:04:05")
		if r[0] != fmt.Sprint(i) || r[1] != fmt.Sprint(int64(i)*4294967296) || r[4] != wantTxt || r[6] != wantTS || r[9] != fmt.Sprintf("日本語-%d", i) {
			t.Errorf("row %d = %q", i, r)
		}
		if i%2 == 1 && r[5] != "true" && r[5] != "1" && r[5] != "True" {
			t.Errorf("row %d flag = %q", i, r[5])
		}
	}
	// Decimals keep their digits (7/8 has scale 6 in SQL Server).
	if recs[7][2] != "0.875000" {
		t.Errorf("decimal = %q", recs[7][2])
	}

	// The same query, with the job's normal row cap, stops at the cap: the disk
	// form is what removes it.
	arg2, _ := json.Marshal(shellreq.SQLReq{Host: "dock", Query: query, Timeout: 90})
	if out2, err := s.SQL(context.Background(), string(arg2)); err != nil {
		t.Fatal(err)
	} else if !strings.Contains(string(out2), `"more":true`) {
		t.Errorf("the normal form did not report more: %.200s", out2)
	}
}

// A failing query and a cancelled call must end cleanly: an error without the
// server's name or login, no transfer left half-made and "done", and the child
// process gone.
func TestSQLToDiskDockerFailures(t *testing.T) {
	addr, pw := os.Getenv("GOUI_TEST_SQL_ADDR"), os.Getenv("GOUI_TEST_SQL_PW")
	if addr == "" || pw == "" {
		t.Skip("set GOUI_TEST_SQL_ADDR and GOUI_TEST_SQL_PW to run against a SQL Server container")
	}
	if _, err := findPS("", false); err != nil {
		t.Skip(err)
	}
	fams, _ := ParseFamilies("sql")
	s, err := New(Config{Families: fams, Dir: t.TempDir(),
		SQLHosts: map[string]SQLHost{"dock": {Server: addr, Auth: "sql", User: "sa", Password: pw, TrustCert: true}}})
	if err != nil {
		t.Fatal(err)
	}
	var started, failedFeed int
	s.SetExporter(func(r ExportRequest) (ExportReply, error) {
		started++
		n := 0
		err := r.Feed(func([]any) error { n++; return nil }, nil)
		if err != nil {
			failedFeed++
			return ExportReply{}, err
		}
		return ExportReply{Rows: int64(n), Format: r.Format}, nil
	})
	call := func(ctx context.Context, q string) error {
		arg, _ := json.Marshal(shellreq.SQLReq{Host: "dock", Query: q, Timeout: 60, Opts: shellreq.Opts{To: shellreq.ToDisk}})
		_, err := s.SQL(ctx, string(arg))
		return err
	}

	err = call(context.Background(), "SELECT no_such_column FROM sys.objects")
	if err == nil || !strings.Contains(err.Error(), "no_such_column") {
		t.Errorf("a bad query: err = %v", err)
	}
	if err != nil && (strings.Contains(err.Error(), addr) || strings.Contains(err.Error(), "Password")) {
		t.Errorf("the error leaks the server or a secret: %v", err)
	}
	if started != 0 {
		t.Errorf("the export started for a query that failed before its first row")
	}

	// The login is wrong: no export either, and no password in the message.
	s.cfg.SQLHosts["dock"] = SQLHost{Server: addr, Auth: "sql", User: "sa", Password: "wrong-" + pw, TrustCert: true}
	if err = call(context.Background(), "SELECT 1"); err == nil || strings.Contains(err.Error(), pw) {
		t.Errorf("a wrong password: err = %v", err)
	}
	s.cfg.SQLHosts["dock"] = SQLHost{Server: addr, Auth: "sql", User: "sa", Password: pw, TrustCert: true}

	// Cancelled while rows are flowing: returns promptly with the context's error.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	t0 := time.Now()
	err = call(ctx, "SELECT a.object_id, b.object_id, c.object_id FROM sys.all_objects a CROSS JOIN sys.all_objects b CROSS JOIN sys.all_objects c")
	if err == nil || time.Since(t0) > 15*time.Second {
		t.Errorf("a cancelled stream: err = %v after %v", err, time.Since(t0))
	}
	if started != 1 || failedFeed != 1 {
		t.Errorf("the cancelled export: started %d, failed %d (want 1, 1)", started, failedFeed)
	}
	t.Logf("cancelled after %v: %v", time.Since(t0).Round(time.Millisecond), err)
}
