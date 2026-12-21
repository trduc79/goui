package shellx

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func mustTable(t *testing.T, raw string) *Table {
	t.Helper()
	tb, err := tableFromJSON([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return tb
}

func replyJSON(t *testing.T, rep any) string {
	t.Helper()
	b, err := marshalNoEscape(rep)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTableFromJSONKeepsColumnOrder(t *testing.T) {
	// A JMESPath projection lists the columns in the order the caller chose; Go's
	// maps would lose it.
	tb := mustTable(t, `[{"pipeline":"p1","status":"Failed","run":"r1"},{"pipeline":"p2","extra":1,"status":"Succeeded"}]`)
	if got := strings.Join(tb.Cols, ","); got != "pipeline,status,run,extra" {
		t.Errorf("columns = %s", got)
	}
	if tb.Rows[1][2] != nil || tb.Rows[0][3] != nil {
		t.Errorf("a missing key should be null: %v", tb.Rows)
	}
}

func TestTableFromJSONShapes(t *testing.T) {
	// {"value":[...],"continuationToken":null} is unwrapped.
	tb := mustTable(t, `{"value":[{"a":1},{"a":2}],"continuationToken":null}`)
	if len(tb.Rows) != 2 || tb.Cols[0] != "a" {
		t.Errorf("value wrapper not unwrapped: %+v", tb)
	}
	// A single object is key/value rows, nested values as one-line JSON.
	tb = mustTable(t, `{"name":"x","tags":{"a":"b"},"list":[1,2]}`)
	if len(tb.Rows) != 3 || tb.Rows[1][1] != `{"a":"b"}` || tb.Rows[2][1] != `[1,2]` {
		t.Errorf("object rows: %v", tb.Rows)
	}
	// Plain values: one column.
	tb = mustTable(t, `["a","b"]`)
	if tb.Cols[0] != "value" || len(tb.Rows) != 2 {
		t.Errorf("array of strings: %+v", tb)
	}
	// Empty: no columns, no rows, no error.
	for _, raw := range []string{``, `[]`, `  `} {
		tb = mustTable(t, raw)
		if len(tb.Rows) != 0 {
			t.Errorf("%q gave rows", raw)
		}
	}
	if _, err := tableFromJSON([]byte(`not json`)); err == nil {
		t.Error("non-JSON accepted")
	}
	if _, err := tableFromJSON([]byte(`[1] [2]`)); err == nil {
		t.Error("trailing data accepted")
	}
	deep := strings.Repeat("[", 100) + strings.Repeat("]", 100)
	if _, err := tableFromJSON([]byte(deep)); err == nil {
		t.Error("100 levels of nesting accepted")
	}
}

func TestShortenTimesGuidsAndDurations(t *testing.T) {
	store := newCtxStore("")
	tb := mustTable(t, `[
	 {"pipelineName":"ingest_daily","status":"Failed","runStart":"2026-12-19T03:12:44.1234567Z","durationInMs":184200,"runId":"A1B2C3D4-0000-1111-2222-333344445555","message":"Copy failed:\nline two"},
	 {"pipelineName":"load","status":"Succeeded","runStart":"2026-12-19T04:00:01+00:00","durationInMs":1290000,"runId":"b2c3d4e5-0000-1111-2222-333344445555","message":null}]`)
	rep, err := buildTableReply(tb, shapeCfg{ids: store, MaxBytes: 4096})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Y != 2026 || rep.TZ != "Z" {
		t.Errorf("year/tz = %d %q", rep.Y, rep.TZ)
	}
	want := []string{"pipelineName", "status", "runStart", "s", "runId", "message"}
	if strings.Join(rep.Cols, ",") != strings.Join(want, ",") {
		t.Errorf("cols = %v", rep.Cols)
	}
	r0 := rep.Rows[0]
	if r0[2] != "12-19T03:12:44" {
		t.Errorf("time = %v", r0[2])
	}
	if fmt.Sprint(r0[3]) != "184" {
		t.Errorf("seconds = %v", r0[3])
	}
	if r0[4] != "#a1b2c3d4" {
		t.Errorf("short id = %v", r0[4])
	}
	if r0[5] != "Copy failed: line two" {
		t.Errorf("multi-line text = %q", r0[5])
	}
	// The short id works for the next call.
	got, err := store.Resolve([]string{"--run-id", "#a1b2c3d4"})
	if err != nil || got[1] != "a1b2c3d4-0000-1111-2222-333344445555" {
		t.Errorf("resolve = %v, %v", got, err)
	}
}

func TestShortenTimesLeavesMixedResultsAlone(t *testing.T) {
	for name, raw := range map[string]string{
		"two years":  `[{"t":"2026-12-31T23:59:59Z"},{"t":"2027-01-01T00:00:01Z"}]`,
		"other zone": `[{"t":"2026-12-19T03:12:44+07:00"}]`,
	} {
		rep, err := buildTableReply(mustTable(t, raw), shapeCfg{})
		if err != nil {
			t.Fatal(err)
		}
		if rep.Y != 0 || !strings.Contains(fmt.Sprint(rep.Rows[0][0]), "20") || len(fmt.Sprint(rep.Rows[0][0])) < 19 {
			t.Errorf("%s: times were changed: y=%d %v", name, rep.Y, rep.Rows)
		}
	}
}

func TestRawKeepsEverything(t *testing.T) {
	long := strings.Repeat("x", 300)
	raw := fmt.Sprintf(`[{"id":"A1B2C3D4-0000-1111-2222-333344445555","t":"2026-12-19T03:12:44Z","msg":%q,"durationInMs":5000}]`, long)
	rep, err := buildTableReply(mustTable(t, raw), shapeCfg{Raw: true, ids: newCtxStore("")})
	if err != nil {
		t.Fatal(err)
	}
	row := rep.Rows[0]
	if row[0] != "A1B2C3D4-0000-1111-2222-333344445555" || row[1] != "2026-12-19T03:12:44Z" || row[2] != long || rep.Cols[3] != "durationInMs" {
		t.Errorf("raw changed the data: %v %v", rep.Cols, row)
	}
	// -full-ids alone keeps GUIDs but still shortens the rest.
	rep, _ = buildTableReply(mustTable(t, raw), shapeCfg{FullIDs: true, ids: newCtxStore("")})
	if rep.Rows[0][0] != "A1B2C3D4-0000-1111-2222-333344445555" || rep.Y != 2026 {
		t.Errorf("full ids: %v y=%d", rep.Rows[0], rep.Y)
	}
}

func TestARMIDsAndLongText(t *testing.T) {
	arm := "/subscriptions/11111111-2222-3333-4444-555555555555/resourceGroups/rg/providers/Microsoft.DataFactory/factories/adf-prod"
	raw := fmt.Sprintf(`[{"id":%q,"msg":%q}]`, arm, strings.Repeat("é", 200))
	rep, err := buildTableReply(mustTable(t, raw), shapeCfg{Cell: 20})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Rows[0][0] != "adf-prod" {
		t.Errorf("arm id = %v", rep.Rows[0][0])
	}
	msg := rep.Rows[0][1].(string)
	if n := len([]rune(msg)); n != 20 || !strings.HasSuffix(msg, "…") {
		t.Errorf("long text = %q (%d runes)", msg, n)
	}
}

func TestBudgetStopsOnARowBoundary(t *testing.T) {
	var rows []string
	for i := 0; i < 300; i++ {
		rows = append(rows, fmt.Sprintf(`{"name":"pipeline_number_%03d","status":"Succeeded"}`, i))
	}
	raw := "[" + strings.Join(rows, ",") + "]"

	rep, err := buildTableReply(mustTable(t, raw), shapeCfg{MaxBytes: 1000, MaxRows: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if rep.N != 300 || !rep.More || len(rep.Rows) >= 300 || len(rep.Rows) < 10 {
		t.Fatalf("n=%d more=%v rows=%d", rep.N, rep.More, len(rep.Rows))
	}
	if got := len(replyJSON(t, rep)); got > 1100 {
		t.Errorf("reply is %d bytes for a 1000 byte budget", got)
	}
	// The row limit applies too.
	rep, _ = buildTableReply(mustTable(t, raw), shapeCfg{MaxRows: 5, MaxBytes: 100000})
	if len(rep.Rows) != 5 || !rep.More || rep.N != 300 {
		t.Errorf("row limit: rows=%d more=%v n=%d", len(rep.Rows), rep.More, rep.N)
	}
	// Everything fits: no "more".
	rep, _ = buildTableReply(mustTable(t, raw), shapeCfg{MaxRows: 1000, MaxBytes: 100000})
	if rep.More || len(rep.Rows) != 300 {
		t.Errorf("all rows: rows=%d more=%v", len(rep.Rows), rep.More)
	}
	// One row bigger than the budget is still sent (a reply is never empty).
	rep, _ = buildTableReply(mustTable(t, `[{"a":"`+strings.Repeat("x", 5000)+`"}]`), shapeCfg{MaxBytes: 100, Cell: 5000})
	if len(rep.Rows) != 1 {
		t.Errorf("the only row was dropped")
	}
}

func TestProject(t *testing.T) {
	tb := mustTable(t, `[{"Name":"a","status":"Failed","run":"r"}]`)
	rep, err := buildTableReply(tb, shapeCfg{Cols: []string{"run", "name"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(rep.Cols, ",") != "run,Name" || rep.Rows[0][0] != "r" || rep.Rows[0][1] != "a" {
		t.Errorf("projection: %v %v", rep.Cols, rep.Rows)
	}
	_, err = buildTableReply(mustTable(t, `[{"a":1,"b":2}]`), shapeCfg{Cols: []string{"zzz"}})
	if err == nil || !strings.Contains(err.Error(), "have: a, b") {
		t.Errorf("unknown column error = %v", err)
	}
}

func TestTableFromCSV(t *testing.T) {
	tb, err := tableFromCSV([]byte("\ufeff\"Name\",\"Status\"\r\n\"svc one\",\"Running\"\r\n\"has, comma\",\"Stop\"\"ped\"\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(tb.Cols, "|") != "Name|Status" || tb.Rows[1][0] != "has, comma" || tb.Rows[1][1] != `Stop"ped` {
		t.Errorf("csv: %+v", tb)
	}
	if tb, _ = tableFromCSV(nil); len(tb.Rows) != 0 {
		t.Error("empty CSV gave rows")
	}
}

func TestTextReply(t *testing.T) {
	in := "\x1b[32mgreen\x1b[0m  \r\nline two   \r\n\r\n\r\n\r\nline three\r\n"
	rep := buildTextReply(in, shapeCfg{MaxBytes: 1000})
	if rep.Text != "green\nline two\n\nline three" || rep.More || rep.N != 4 {
		t.Errorf("clean text = %q n=%d more=%v", rep.Text, rep.N, rep.More)
	}
	long := strings.Repeat("0123456789\n", 100)
	rep = buildTextReply(long, shapeCfg{MaxBytes: 200})
	if !rep.More || len(rep.Text) > 200 || rep.N != 100 || !strings.HasSuffix(rep.Text, "0123456789") {
		t.Errorf("budget: %d bytes, n=%d, more=%v", len(rep.Text), rep.N, rep.More)
	}
	rep = buildTextReply(strings.Repeat("é", 500), shapeCfg{MaxBytes: 101})
	if !rep.More || !json.Valid([]byte(`"`+rep.Text+`"`)) || len(rep.Text) > 101 {
		t.Errorf("one long line: %d bytes", len(rep.Text))
	}
	if rep := buildTextReply("", shapeCfg{}); rep.Text != "" || rep.N != 0 {
		t.Errorf("empty: %+v", rep)
	}
}

func TestReplyIsNotHTMLEscaped(t *testing.T) {
	rep, _ := buildTableReply(mustTable(t, `[{"q":"a<b & c>d"}]`), shapeCfg{})
	if s := replyJSON(t, rep); !strings.Contains(s, `a<b & c>d`) {
		t.Errorf("escaped: %s", s)
	}
}

func TestRedact(t *testing.T) {
	for in, want := range map[string]string{
		"card 4111 1111 1111 1111 ok":        "card ****1111 ok",
		"4111-1111-1111-1111":                "****1111",
		"4111111111111111":                   "****1111",
		"amex 378282246310005":               "amex ****0005",
		"mail alice.smith@example.com now":   "mail a***@example.com now",
		"two b@x.org and c@y.co.uk":          "two b***@x.org and c***@y.co.uk",
		"not a card 1234567890123456":        "not a card ########", // fails Luhn, but a 16-digit run is masked anyway
		"order 2026-12-19 03:12:44 id 12345": "order 2026-12-19 03:12:44 id 12345",
		"short":                              "short",
	} {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
	}
	tb := mustTable(t, `[{"pan":4111111111111111,"who":"bob@corp.com","n":7}]`)
	rep, _ := buildTableReply(tb, shapeCfg{Redact: true})
	if rep.Rows[0][0] != "****1111" || rep.Rows[0][1] != "b***@corp.com" || fmt.Sprint(rep.Rows[0][2]) != "7" {
		t.Errorf("redacted cells: %v", rep.Rows[0])
	}
	if rep := buildTextReply("pay 4111 1111 1111 1111", shapeCfg{Redact: true}); strings.Contains(rep.Text, "4111 1111") {
		t.Errorf("text not redacted: %q", rep.Text)
	}
}
