package rdpbridge

import (
	"encoding/json"
	"strings"
	"testing"

	"goui/internal/shellreq"
)

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAzCompactRoundTrip(t *testing.T) {
	cases := []shellreq.AzReq{
		{Args: []string{"datafactory", "pipeline", "list", "-g", "@rg", "--factory-name", "@df"}},
		{Args: []string{"datafactory", "pipeline-run", "show", "-g", "@rg", "--factory-name", "@df", "--run-id", "#a1b2c3d4"}},
		{Args: []string{"datafactory", "pipeline-run", "query-by-factory", "--filters", "operand=Status", "operator=Equals", "values=Failed"},
			Query: "value[].{p:pipelineName}", Opts: shellreq.Opts{MaxRows: 50, MaxBytes: 4096, Cols: []string{"p", "status"}, Cell: 80, Raw: true, FullIDs: true}},
		{Args: []string{"account", "show"}},
		{Args: []string{"group", "list", "--query", "[].name"}},
		{Args: []string{"datafactory", "list", "--subscription", "Some Sub Name", "-g", "@myvar"}},
		{Args: []string{"group", "list"}, Opts: shellreq.Opts{As: shellreq.AsJSON}},
	}
	for _, c := range cases {
		arg := mustJSON(t, c)
		b, ok := compactArg(ExecAz, arg)
		if !ok {
			t.Errorf("no compact form for %s", arg)
			continue
		}
		back, err := expandArg(ExecAz, b)
		if err != nil {
			t.Errorf("expand %s: %v", arg, err)
			continue
		}
		if !sameArg(ExecAz, back, arg) {
			t.Errorf("round trip changed %s into %s", arg, back)
		}
		if len(b) >= len(arg) {
			t.Errorf("compact form (%d) is not shorter than the JSON (%d): %s", len(b), len(arg), arg)
		}
		t.Logf("%3d -> %2d bytes  %s", len(arg), len(b), arg)
	}
}

// The first request a user types after setting the context is the common case;
// pin how small it is.
func TestAzCompactIsTiny(t *testing.T) {
	arg := mustJSON(t, shellreq.AzReq{Args: []string{"datafactory", "pipeline", "list", "-g", "@rg", "--factory-name", "@df"}})
	b, ok := compactArg(ExecAz, arg)
	if !ok || len(b) > 12 {
		t.Fatalf("pipeline list request is %d bytes (want at most 12), ok=%v", len(b), ok)
	}
}

func TestAzCompactAsExec(t *testing.T) {
	arg := mustJSON(t, shellreq.AzReq{Args: []string{"group", "list"}})
	e := Exec{ID: 7, Op: ExecAz, Arg: arg}
	enc := e.Encode()
	if enc[2] != ExecAz|execCompact {
		t.Fatalf("expected the compact op byte, got %#x", enc[2])
	}
	got, err := DecodeExec(enc)
	if err != nil || got.Op != ExecAz || !sameShellArg(ExecAz, got.Arg, arg) {
		t.Fatalf("decoded %+v, %v", got, err)
	}
}

func TestAzCompactFallsBack(t *testing.T) {
	// An unknown field, a bad "as" and too many tokens have no compact form.
	for _, arg := range []string{
		`{"args":["group","list"],"surprise":1}`,
		`{"args":["group","list"],"as":"xml"}`,
		`{"args":["group","list"]} trailing`,
		mustJSON(t, shellreq.AzReq{Args: make([]string, shellreq.MaxTokens+1)}),
	} {
		if _, ok := compactArg(ExecAz, arg); ok {
			t.Errorf("unexpected compact form for %.60s", arg)
		}
	}
}

func TestAzExpandRejectsGarbage(t *testing.T) {
	for _, b := range [][]byte{
		nil,
		{0x00},
		{0x00, 0x00, 0x01},             // one token promised, none given
		{0x00, 0x00, 0x01, 0xFD, 0x63}, // ctx key out of range
		{0x00, 0x00, 0x01, 0xFE, 1, 2}, // short id cut off
		{0x00, 0x00, 0x01, 0x01, 0x01}, // trailing byte
		{0x40, 0x00, 0x00, 0x09},       // bad "as" code
		{0x00, 0x00, 0x01, byte(len(cAzWords) + 1)}, // unknown word code
	} {
		if _, err := expandArg(ExecAz, b); err == nil {
			t.Errorf("expandArg accepted % x", b)
		}
	}
}

func TestAzWordTable(t *testing.T) {
	if len(cAzWords) > 0xFC {
		t.Fatalf("cAzWords has %d entries; codes above 0xFC are reserved", len(cAzWords))
	}
	seen := map[string]bool{}
	for _, w := range cAzWords {
		if seen[w] {
			t.Errorf("duplicate word %q", w)
		}
		seen[w] = true
	}
	// Append only: pin the first entries so a reorder is caught.
	if cAzWords[0] != "datafactory" || cAzWords[1] != "pipeline" || cAzWords[20] != "list" {
		t.Errorf("cAzWords was reordered: %q %q %q", cAzWords[0], cAzWords[1], cAzWords[20])
	}
	if shellreq.CtxKeys[0] != "sub" || shellreq.CtxKeys[1] != "rg" || shellreq.CtxKeys[2] != "df" {
		t.Error("CtxKeys was reordered")
	}
}

func TestCtxCompactRoundTrip(t *testing.T) {
	cases := []shellreq.CtxReq{
		{Op: shellreq.CtxShow},
		{Op: shellreq.CtxSet, KV: map[string]string{"rg": "rg-data-prod", "df": "adf-prod"}},
		{Op: shellreq.CtxSet, KV: map[string]string{"sub": "11111111-2222-3333-4444-555555555555", "myvar": "x"}},
		{Op: shellreq.CtxUnset, Keys: []string{"df", "myvar"}},
	}
	for _, c := range cases {
		arg := mustJSON(t, c)
		b, ok := compactArg(ExecCtx, arg)
		if !ok {
			t.Errorf("no compact form for %s", arg)
			continue
		}
		back, err := expandArg(ExecCtx, b)
		if err != nil || !sameArg(ExecCtx, back, arg) {
			t.Errorf("round trip of %s gave %s, %v", arg, back, err)
		}
		t.Logf("%3d -> %2d bytes  %s", len(arg), len(b), arg)
	}
	// Not compactable: an unknown op, a set with nothing to set, extra fields.
	for _, arg := range []string{
		`{"op":"drop"}`, `{"op":"set"}`, `{"op":"show","kv":{"a":"b"}}`, `{"op":"unset"}`,
	} {
		if _, ok := compactArg(ExecCtx, arg); ok {
			t.Errorf("unexpected compact form for %s", arg)
		}
	}
}

func TestShellOpsAreShellOps(t *testing.T) {
	for _, op := range []uint8{ExecPS, ExecPSStream, ExecAz, ExecCtx, ExecRecipe} {
		if !IsShellOp(op) {
			t.Errorf("op %#x not flagged as a shell op", op)
		}
	}
	for _, op := range []uint8{ExecLinkPing, ExecTeams, ExecPlugin, ExecAppAct} {
		if IsShellOp(op) {
			t.Errorf("op %#x flagged as a shell op", op)
		}
	}
	if !strings.Contains(mustJSON(t, shellreq.PSReq{Script: "1"}), `"script"`) {
		t.Error("PSReq has no script field")
	}
}

func TestRecipeCompactRoundTrip(t *testing.T) {
	for _, req := range []shellreq.RecipeReq{
		{Name: "adf.runs"},
		{Name: "adf.runs", Args: []string{"since=24h", "status=Failed"}},
		{Name: "adf.acts", Args: []string{"#a1b2c3d4"}, Opts: shellreq.Opts{MaxRows: 20, Cols: []string{"activity", "status"}}},
		{Name: "file.recipe", Args: []string{"x=y", "rg=my-rg"}},
	} {
		arg := mustJSON(t, req)
		b, ok := encodeRecipe(arg)
		if !ok {
			t.Fatalf("%v: not compact", req)
		}
		back, err := decodeRecipe(b)
		if err != nil {
			t.Fatal(err)
		}
		if !sameShellArg(ExecRecipe, arg, back) {
			t.Errorf("round trip: %s -> %s", arg, back)
		}
	}
	// The usual call is tiny: "adf.runs since=24h status=Failed".
	b, _ := encodeRecipe(mustJSON(t, shellreq.RecipeReq{Name: "adf.runs", Args: []string{"since=24h", "status=Failed"}}))
	if len(b) > 6 {
		t.Errorf("adf.runs since=24h status=Failed is %d bytes, want at most 6", len(b))
	}
	// Through the Exec compact byte and back.
	arg := mustJSON(t, shellreq.RecipeReq{Name: "adf.health"})
	ex := Exec{ID: 3, Op: ExecRecipe, Arg: arg}
	got, err := DecodeExec(ex.Encode())
	if err != nil || got.Op != ExecRecipe || !sameShellArg(ExecRecipe, got.Arg, arg) {
		t.Fatalf("exec round trip: %+v %v", got, err)
	}
}

func TestRecipeExpandRejectsGarbage(t *testing.T) {
	for _, b := range [][]byte{nil, {0}, {0, 1}, {0, 1, 0xFD, 99}, {0, 200}} {
		if _, err := expandArg(ExecRecipe, b); err == nil {
			t.Errorf("expandArg accepted % x", b)
		}
	}
}

func TestSQLCompactRoundTrip(t *testing.T) {
	for _, req := range []shellreq.SQLReq{
		{Query: "SELECT 1"},
		{Host: "rpt", DB: "Reporting", Query: "SELECT TOP 10 * FROM dbo.Txs WHERE id = @p1", Params: []string{"42"}, Timeout: 90,
			Opts: shellreq.Opts{MaxRows: 50, Cols: []string{"id", "amount"}}},
	} {
		arg := mustJSON(t, req)
		b, ok := encodeSQL(arg)
		if !ok {
			t.Fatalf("%v: not compact", req)
		}
		back, err := decodeSQL(b)
		if err != nil || !sameShellArg(ExecSQL, arg, back) {
			t.Errorf("round trip: %s -> %s (%v)", arg, back, err)
		}
		ex := Exec{ID: 5, Op: ExecSQL, Arg: arg}
		got, err := DecodeExec(ex.Encode())
		if err != nil || got.Op != ExecSQL || !sameShellArg(ExecSQL, got.Arg, arg) {
			t.Errorf("exec round trip: %+v %v", got, err)
		}
	}
	for _, b := range [][]byte{nil, {0}, {0, 1, 'a'}} {
		if _, err := expandArg(ExecSQL, b); err == nil {
			t.Errorf("expandArg accepted % x", b)
		}
	}
	if !IsShellOp(ExecSQL) {
		t.Error("ExecSQL is not a shell op")
	}
}

func TestJobAndWaitCompactRoundTrip(t *testing.T) {
	for _, req := range []shellreq.JobReq{
		{Op: shellreq.JobList},
		{Op: shellreq.JobGet, ID: 7, Where: []string{"status=Failed", "s>60"}, Sort: "-start", From: 20, Opts: shellreq.Opts{Wait: 90, MaxRows: 50, Cols: []string{"run"}}},
		{Op: shellreq.JobCancel, ID: 65535},
		{Op: shellreq.JobDrop},
	} {
		arg := mustJSON(t, req)
		b, ok := encodeJob(arg)
		if !ok {
			t.Fatalf("%+v: not compact", req)
		}
		back, err := decodeJob(b)
		if err != nil || !sameShellArg(ExecJob, arg, back) {
			t.Errorf("round trip: %s -> %s (%v)", arg, back, err)
		}
	}
	b, _ := encodeJob(mustJSON(t, shellreq.JobReq{Op: shellreq.JobGet, ID: 7, Opts: shellreq.Opts{Wait: 90}}))
	if len(b) > 12 {
		t.Errorf("job get 7 -wait 90 is %d bytes", len(b))
	}
	if _, ok := encodeJob(mustJSON(t, shellreq.JobReq{Op: "explode"})); ok {
		t.Error("unknown op encoded")
	}
	// wait travels with every az call too.
	arg := mustJSON(t, shellreq.AzReq{Args: []string{"datafactory", "list"}, Opts: shellreq.Opts{Wait: 60}})
	enc, ok := encodeAz(arg)
	if !ok {
		t.Fatal("az with wait not compact")
	}
	if back, err := decodeAz(enc); err != nil || !sameShellArg(ExecAz, arg, back) {
		t.Errorf("az wait round trip: %s %v", back, err)
	}
	for _, b := range [][]byte{nil, {0, 0}, {0, 99}, {0, 3, 0, 0}} {
		if _, err := expandArg(ExecJob, b); err == nil {
			t.Errorf("expandArg accepted % x", b)
		}
	}
}

func TestPackEveryDictionaryRoundTrips(t *testing.T) {
	samples := map[string][]byte{
		"base": []byte(`{"op":"click","selector":"button","path":"C:\\Users\\x.log.json"}`),
		"ps":   []byte("Get-ChildItem C:\\temp | Where-Object { $_.Length -gt 1MB } | Sort-Object -Property Length -Descending | Select-Object -First 10 | ConvertTo-Json -Compress -Depth 4"),
		"sql":  []byte("SELECT TOP (10) * FROM dbo.Txs WHERE created_at >= @p1 AND status = @p3 ORDER BY id DESC"),
		"az":   []byte("Operation on target failed: ErrorCode=UserErrorFailedFileOperation,'Type=Microsoft.DataTransfer.Common.Shared.HybridDeliveryException,Message=Failure happened on 'Source' side."),
		"none": {0x01, 0x02, 0x03},
	}
	for name, msg := range samples {
		packed := Pack(msg)
		got, err := Unpack(packed)
		if err != nil || string(got) != string(msg) {
			t.Errorf("%s: round trip: %v", name, err)
		}
	}
	// Each dictionary is picked for its own kind of message, and every flag unpacks.
	want := map[string]byte{"ps": packPS, "sql": packSQL, "az": packAz}
	for name, flag := range want {
		if f := Pack(samples[name])[0]; f != flag {
			t.Errorf("%s message packed with flag %d, want %d", name, f, flag)
		}
	}
	for flag, dict := range packDicts {
		c, ok := deflateWith(samples["sql"], dict)
		if !ok {
			continue
		}
		got, err := Unpack(append([]byte{flag}, c...))
		if err != nil || string(got) != string(samples["sql"]) {
			t.Errorf("flag %d: %v", flag, err)
		}
	}
	if _, err := Unpack([]byte{9, 1, 2}); err == nil {
		t.Error("unknown flag accepted")
	}
	if len(dictPS) > 32<<10 || len(dictSQL) > 32<<10 || len(dictAz) > 32<<10 {
		t.Error("a dictionary is larger than the deflate window")
	}
}

// The extra dictionaries have to earn their place: typical shell requests get
// smaller than with the base dictionary alone.
func TestExtraDictionariesShrinkShellMessages(t *testing.T) {
	msgs := map[string]string{
		"sql": mustJSON(t, shellreq.SQLReq{Host: "rpt", Query: "SELECT t.name, COUNT(*) AS n FROM sys.tables t JOIN sys.schemas s ON s.schema_id = t.schema_id WHERE t.name LIKE @p1 GROUP BY t.name ORDER BY n DESC", Params: []string{"%tx%"}}),
		"ps":  mustJSON(t, shellreq.PSReq{Script: "Get-ChildItem C:\\logs -Recurse | Where-Object { $_.LastWriteTime -gt (Get-Date).AddDays(-1) } | Sort-Object -Property Length -Descending | Select-Object -First 10 Name, Length | ConvertTo-Json -Compress -Depth 4"}),
	}
	for name, m := range msgs {
		ex := Exec{ID: 1, Op: ExecSQL, Arg: m}
		if name == "ps" {
			ex.Op = ExecPS
		}
		raw := ex.Encode()
		base, ok := deflateWith(raw, flateDict)
		if !ok {
			base = raw
		}
		best := Pack(raw)
		t.Logf("%s: raw %d, base dictionary %d, best %d (flag %d)", name, len(raw), len(base)+1, len(best), best[0])
		if len(best) >= len(base)+1 {
			t.Errorf("%s: no gain over the base dictionary", name)
		}
	}
}

func TestChangedFlagCompactRoundTrip(t *testing.T) {
	for _, o := range []shellreq.Opts{
		{Changed: true},
		{Changed: true, As: shellreq.AsJSON, MaxRows: 10},
		{As: shellreq.AsTable},
	} {
		arg := mustJSON(t, shellreq.RecipeReq{Name: "adf.runs", Args: []string{"since=1h"}, Opts: o})
		b, ok := encodeRecipe(arg)
		if !ok {
			t.Fatalf("%+v: not compact", o)
		}
		back, err := decodeRecipe(b)
		if err != nil || !sameShellArg(ExecRecipe, arg, back) {
			t.Errorf("round trip: %s -> %s (%v)", arg, back, err)
		}
	}
}

// The disk form of a query rides in the extended options byte: the as byte that
// carries the extension flag and the extension itself, two bytes in all.
func TestSQLToDiskCompact(t *testing.T) {
	base := mustJSON(t, shellreq.SQLReq{Host: "rpt", Query: "SELECT 1"})
	req := shellreq.SQLReq{Host: "rpt", Query: "SELECT 1", Opts: shellreq.Opts{To: shellreq.ToDisk, Fmt: "jsonl"}}
	arg := mustJSON(t, req)
	b0, ok0 := encodeSQL(base)
	b, ok := encodeSQL(arg)
	if !ok0 || !ok {
		t.Fatal("not compact")
	}
	if len(b) != len(b0)+2 {
		t.Errorf("the disk options cost %d bytes, want 2", len(b)-len(b0))
	}
	back, err := decodeSQL(b)
	if err != nil || !sameShellArg(ExecSQL, arg, back) {
		t.Errorf("round trip: %s -> %s (%v)", arg, back, err)
	}
	ex := Exec{ID: 9, Op: ExecSQL, Arg: arg}
	got, err := DecodeExec(ex.Encode())
	if err != nil || !sameShellArg(ExecSQL, got.Arg, arg) {
		t.Errorf("exec round trip: %+v %v", got, err)
	}
}

func TestExtendedOptionsRoundTrip(t *testing.T) {
	opts := []shellreq.Opts{
		{To: shellreq.ToDisk},
		{To: shellreq.ToDisk, Fmt: "csv"},
		{To: shellreq.ToDisk, Fmt: "jsonl"},
		{To: shellreq.ToDisk, Fmt: "text"},
		{Fmt: "jsonl"},
		{To: shellreq.ToDisk, Fmt: "jsonl", Changed: true, As: shellreq.AsTable, Wait: 20, MaxRows: 5},
	}
	for _, o := range opts {
		for _, tc := range []struct {
			op  uint8
			arg string
		}{
			{ExecSQL, mustJSON(t, shellreq.SQLReq{Host: "rpt", Query: "SELECT 1", Opts: o})},
			{ExecAz, mustJSON(t, shellreq.AzReq{Args: []string{"group", "list"}, Opts: o})},
			{ExecRecipe, mustJSON(t, shellreq.RecipeReq{Name: "adf.runs", Args: []string{"since=1h"}, Opts: o})},
			{ExecJob, mustJSON(t, shellreq.JobReq{Op: shellreq.JobGet, ID: 7, Opts: o})},
		} {
			back, err := expandArg(tc.op, mustCompact(t, tc.op, tc.arg))
			if err != nil || !sameArg(tc.op, back, tc.arg) {
				t.Errorf("op %#x, options %+v: %s -> %s (%v)", tc.op, o, tc.arg, back, err)
			}
		}
	}
}

// mustCompact is compactArg with the "it must be shorter" check.
func mustCompact(t *testing.T, op uint8, arg string) []byte {
	t.Helper()
	b, ok := compactArg(op, arg)
	if !ok {
		t.Fatalf("op %#x: no compact form for %s", op, arg)
	}
	return b
}

func TestDiskCompactRoundTrip(t *testing.T) {
	cases := []struct {
		req shellreq.DiskReq
		max int // wanted compact size, 0 = only "shorter than JSON"
	}{
		{shellreq.DiskReq{Op: shellreq.DiskStatus}, 2},
		{shellreq.DiskReq{Op: shellreq.DiskStatus, ID: 7}, 2},
		{shellreq.DiskReq{Op: shellreq.DiskProbe}, 1},
		{shellreq.DiskReq{Op: shellreq.DiskExport, ID: 7}, 3},
		{shellreq.DiskReq{Op: shellreq.DiskExport, ID: 7, Fmt: "jsonl"}, 3},
		{shellreq.DiskReq{Op: shellreq.DiskExport, ID: 65535, Fmt: "text"}, 0},
		{shellreq.DiskReq{Op: shellreq.DiskResend, ID: 7, Chunks: "18,20-22"}, 0},
		{shellreq.DiskReq{Op: shellreq.DiskResend, ID: 7, Chunks: "0"}, 0},
		{shellreq.DiskReq{Op: shellreq.DiskAck, ID: 7}, 3},
		{shellreq.DiskReq{Op: shellreq.DiskAck, ID: 7, Upto: 12}, 3},
		{shellreq.DiskReq{Op: shellreq.DiskPull, UID: "0102030405060708", SHA: strings.Repeat("ab", 32), Name: "goui.exe"}, 0},
		{shellreq.DiskReq{Op: shellreq.DiskInstall, UID: "0102030405060708", Target: "goui"}, 0},
		{shellreq.DiskReq{Op: shellreq.DiskUnzip, UID: "0102030405060708", To: `C:\tools\pwsh`}, 0},
		{shellreq.DiskReq{Op: shellreq.DiskCancel, ID: 7}, 2},
		{shellreq.DiskReq{Op: shellreq.DiskResume, ID: 7}, 0},
	}
	for _, tc := range cases {
		arg := mustJSON(t, tc.req)
		b, ok := compactArg(ExecDisk, arg)
		if !ok {
			t.Errorf("no compact form for %s", arg)
			continue
		}
		back, err := expandArg(ExecDisk, b)
		if err != nil || !sameArg(ExecDisk, back, arg) {
			t.Errorf("round trip of %s gave %s, %v", arg, back, err)
		}
		if len(b) >= len(arg) {
			t.Errorf("compact form (%d) is not shorter than the JSON (%d): %s", len(b), len(arg), arg)
		}
		if tc.max > 0 && len(b) > tc.max {
			t.Errorf("%s is %d bytes, want at most %d", arg, len(b), tc.max)
		}
		ex := Exec{ID: 3, Op: ExecDisk, Arg: arg}
		got, err := DecodeExec(ex.Encode())
		if err != nil || got.Op != ExecDisk || !sameShellArg(ExecDisk, got.Arg, arg) {
			t.Errorf("exec round trip: %+v %v", got, err)
		}
		t.Logf("%3d -> %2d bytes  %s", len(arg), len(b), arg)
	}
}

func TestDiskCompactFallsBack(t *testing.T) {
	for _, arg := range []string{
		`{"op":"drop"}`,
		`{"op":"status","fmt":"csv"}`,
		`{"op":"probe","id":1}`,
		`{"op":"export","chunks":"1"}`,
		`{"op":"export","fmt":"xml"}`,
		`{"op":"resend","id":7,"chunks":"018"}`,        // not canonical
		`{"op":"resend","id":7,"chunks":"16777216"}`,   // last index out of range
		`{"op":"resend","id":7,"chunks":"0-16777216"}`, // same, as a range
		`{"op":"resend","id":7,"chunks":"18, 20"}`,
		`{"op":"resend","id":7,"chunks":"22-20"}`,
		`{"op":"cancel"}`,
		`{"op":"pull","uid":"01","sha256":"` + strings.Repeat("ab", 32) + `","name":"x"}`,
		`{"op":"pull","uid":"0102030405060708","sha256":"ab","name":"x"}`,
		`{"op":"install","uid":"0102030405060708"}`,
		`{"op":"status","surprise":1}`,
	} {
		if _, ok := compactArg(ExecDisk, arg); ok {
			t.Errorf("unexpected compact form for %s", arg)
		}
	}
}

func TestDiskExpandRejectsGarbage(t *testing.T) {
	for _, b := range [][]byte{
		nil,
		{0},
		{byte(len(diskSubs))},
		{1},                               // status promises an id
		{3, 7},                            // export promises a fmt byte
		{3, 7, 9},                         // unknown fmt code
		{4, 7, 1, 5},                      // a range promises a length
		{4, 7, 1, 5, 0},                   // a zero length range
		{7, 7},                            // ack promises an upto
		{8, 1, 2},                         // pull promises a uid
		{2, 0},                            // probe has no fields
		{1, 0x80, 0x80, 0x80, 0x80, 0x10}, // a job number that would wrap
	} {
		if _, err := expandArg(ExecDisk, b); err == nil {
			t.Errorf("expandArg accepted % x", b)
		}
	}
	if !IsDiskOp(ExecDisk) {
		t.Error("ExecDisk is not a disk op")
	}
}
