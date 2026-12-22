package shellx

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"goui/internal/shellreq"
)

func azToDiskArg(t *testing.T, o shellreq.Opts) string {
	t.Helper()
	o.To = shellreq.ToDisk
	return azArg(t, shellreq.AzReq{Args: []string{"datafactory", "pipeline", "list", "-g", "rg", "--factory-name", "df"}, Opts: o})
}

// az: the whole list goes to the disk, not the first 200 rows of a reply.
func TestAzToDiskSendsEverything(t *testing.T) {
	s, _ := newTestService(t, "az", nil)
	var items []string
	for i := 0; i < 1500; i++ {
		items = append(items, fmt.Sprintf(`{"name":"p%04d","n":%d}`, i, i))
	}
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		return procResult{Stdout: []byte("[" + strings.Join(items, ",") + "]")}, nil
	}
	fe := &fakeExport{}
	s.SetExporter(fe.fn)

	out, err := s.Az(context.Background(), azToDiskArg(t, shellreq.Opts{Cols: []string{"name"}, Fmt: "jsonl"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(fe.rows) != 1500 || len(fe.req.Cols) != 1 || fe.req.Cols[0] != "name" || fe.req.Format != "jsonl" || fe.req.Family != "az" {
		t.Fatalf("export: %d rows, req %+v", len(fe.rows), fe.req)
	}
	if rep := decodeReply(t, out); rep["n"].(float64) != 1 || len(string(out)) > 300 {
		t.Errorf("the reply should be one small row: %s", out)
	}
	// The same call without To stays capped (and says so).
	out, err = s.Az(context.Background(), azArg(t, shellreq.AzReq{Args: []string{"datafactory", "pipeline", "list", "-g", "rg", "--factory-name", "df"}}))
	if err != nil || decodeReply(t, out)["more"] != true {
		t.Errorf("the normal reply is not capped: %v %.120s", err, out)
	}
	// No exporter: refused, and the command is not even started.
	s.export = nil
	if _, err := s.Az(context.Background(), azToDiskArg(t, shellreq.Opts{})); err == nil || !strings.Contains(err.Error(), "disk path is off") {
		t.Errorf("no exporter: %v", err)
	}
}

// adf: every page of a long listing is followed and the whole table is exported.
func TestADFRunsToDisk(t *testing.T) {
	const pages, perPage = 5, 100
	s, recs, _ := armSvc(t, func(w http.ResponseWriter, r *http.Request, rec armRec) {
		page := 0
		if tok, ok := rec.Body["continuationToken"].(string); ok {
			fmt.Sscanf(tok, "t%d", &page)
		}
		var b strings.Builder
		b.WriteString(`{`)
		if page+1 < pages {
			fmt.Fprintf(&b, `"continuationToken":"t%d",`, page+1)
		}
		b.WriteString(`"value":[`)
		for i := 0; i < perPage; i++ {
			if i > 0 {
				b.WriteString(",")
			}
			n := page*perPage + i
			fmt.Fprintf(&b, `{"pipelineName":"load_%d","status":"Succeeded","runStart":"2026-03-10T06:00:00.0000000Z","durationInMs":%d,"runId":"%08x-2222-3333-4444-555555555555","message":""}`, n%7, 1000+n, n)
		}
		b.WriteString(`]}`)
		io.WriteString(w, b.String())
	})
	fe := &fakeExport{}
	s.SetExporter(fe.fn)
	arg, _ := json.Marshal(shellreq.RecipeReq{Name: "adf.runs", Args: []string{"since=6h"}, Opts: shellreq.Opts{To: shellreq.ToDisk}})
	out, err := s.Recipe(context.Background(), string(arg))
	if err != nil {
		t.Fatal(err)
	}
	if len(fe.rows) != pages*perPage || len(*recs) != pages {
		t.Fatalf("exported %d rows over %d REST calls, want %d over %d", len(fe.rows), len(*recs), pages*perPage, pages)
	}
	if len(string(out)) > 300 {
		t.Errorf("the reply should be one small row: %s", out)
	}
	// A write action never goes to the disk.
	arg, _ = json.Marshal(shellreq.RecipeReq{Name: "adf.rerun", Args: []string{"#a1b2c3d4"}, Opts: shellreq.Opts{To: shellreq.ToDisk}})
	if _, err := s.Recipe(context.Background(), string(arg)); err == nil {
		t.Error("a write action accepted to=disk")
	}
}

// What a reply would mask is masked on the disk path too: a card number (a valid
// Luhn test number) in a streamed SQL result and in a table export.
func TestToDiskRedactsLikeAReply(t *testing.T) {
	const card = "4111111111111111"
	stream := "[\"id\",\"note\"]\n[1,\"card " + card + " ok\"]\n[2,\"plain\"]\n#end 2\n"
	fe := &fakeExport{}
	s := streamSvc(t, stream, procResult{}, fe)
	if _, err := s.SQL(context.Background(), sqlToDiskReq("SELECT 1", shellreq.Opts{})); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(fe.rows); strings.Contains(got, card) {
		t.Errorf("a card number reached the disk path: %s", got)
	}
	if got := fmt.Sprint(fe.rows); !strings.Contains(got, "plain") {
		t.Errorf("rows lost: %s", got)
	}
	// Turned off by the operator, the values are exported as they are.
	s.cfg.Redact = false
	fe2 := &fakeExport{}
	s.SetExporter(fe2.fn)
	if _, err := s.SQL(context.Background(), sqlToDiskReq("SELECT 1", shellreq.Opts{})); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fmt.Sprint(fe2.rows), card) {
		t.Errorf("redaction off but the value changed: %v", fe2.rows)
	}
	// -disk-raw: the operator allows unredacted disk exports.
	s.cfg.Redact, s.cfg.DiskRaw = true, true
	fe3 := &fakeExport{}
	s.SetExporter(fe3.fn)
	if _, err := s.SQL(context.Background(), sqlToDiskReq("SELECT 1", shellreq.Opts{})); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fmt.Sprint(fe3.rows), card) {
		t.Errorf("-disk-raw did not turn redaction off: %v", fe3.rows)
	}
	if fe3.req.Redact {
		t.Error("the export still says redacted while -disk-raw is on")
	}
}

// -disk-raw also reaches a table export (az, ps, recipes), and only when the
// operator set it.
func TestDiskRawOnATableExport(t *testing.T) {
	const card = "4111111111111111"
	for _, raw := range []bool{false, true} {
		s, _ := newTestService(t, "az", func(c *Config) { c.Redact, c.DiskRaw = true, raw })
		fe := &fakeExport{}
		s.SetExporter(fe.fn)
		tbl := &Table{Cols: []string{"note"}, Rows: [][]any{{"card " + card}}}
		if _, err := s.exportTable(context.Background(), tbl, "az", "", shellreq.Opts{To: shellreq.ToDisk}, s.diskRedact(s.cfg.Redact), &auditEntry{}, time.Now()); err != nil {
			t.Fatal(err)
		}
		if hasCard := strings.Contains(fmt.Sprint(fe.rows), card); hasCard != raw {
			t.Errorf("raw=%v: the card is present=%v in %v", raw, hasCard, fe.rows)
		}
		if fe.req.Redact != !raw {
			t.Errorf("raw=%v: export says redact=%v", raw, fe.req.Redact)
		}
	}
}
