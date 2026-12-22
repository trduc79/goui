//go:build windows

package shellx

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goui/internal/shellreq"
)

func psArg(t *testing.T, r shellreq.PSReq) string {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func needPowerShell(t *testing.T) {
	t.Helper()
	if _, err := findPS("", false); err != nil {
		t.Skip("powershell.exe not available (set GOUI_PS_EXE to a working PowerShell)")
	}
}

// psExe is the PowerShell under test: GOUI_PS_EXE when set, else the default.
// Tests must never call "powershell.exe" directly, or they ignore the setting.
func psExe(t *testing.T) string {
	t.Helper()
	needPowerShell(t)
	exe, err := findPS("", false)
	if err != nil {
		t.Skip(err)
	}
	return exe
}

func TestPSTextTableJSON(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", nil)
	ctx := context.Background()

	out, err := s.PS(ctx, psArg(t, shellreq.PSReq{Script: `Write-Output "héllo wörld"; Write-Output 2`}))
	if err != nil {
		t.Fatal(err)
	}
	rep := decodeReply(t, out)
	if rep["text"] != "héllo wörld\n2" {
		t.Errorf("text = %q (%s)", rep["text"], out)
	}

	out, err = s.PS(ctx, psArg(t, shellreq.PSReq{Script: `1..3 | ForEach-Object { [pscustomobject]@{ n = $_; sq = $_ * $_; name = "item, $_" } }`, Opts: shellreq.Opts{As: shellreq.AsTable}}))
	if err != nil {
		t.Fatal(err)
	}
	rep = decodeReply(t, out)
	rows := rep["rows"].([]any)
	if strings.Join(toStrings(rep["cols"]), ",") != "n,sq,name" || len(rows) != 3 || rows[2].([]any)[2] != "item, 3" {
		t.Errorf("table = %s", out)
	}

	// JSON mode: always an array, even for one object or none.
	out, err = s.PS(ctx, psArg(t, shellreq.PSReq{Script: `[pscustomobject]@{ a = 1; b = "x" }`, Opts: shellreq.Opts{As: shellreq.AsJSON}}))
	if err != nil {
		t.Fatal(err)
	}
	rep = decodeReply(t, out)
	if strings.Join(toStrings(rep["cols"]), ",") != "a,b" || len(rep["rows"].([]any)) != 1 {
		t.Errorf("json one object = %s", out)
	}
	out, err = s.PS(ctx, psArg(t, shellreq.PSReq{Script: `@()`, Opts: shellreq.Opts{As: shellreq.AsJSON}}))
	if err != nil || decodeReply(t, out)["n"].(float64) != 0 {
		t.Errorf("json no objects = %s, %v", out, err)
	}
}

func toStrings(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

// Parameters are data: a value full of PowerShell syntax must stay text.
func TestPSParamsAreNotCode(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", nil)
	hostile := `'; Write-Output pwned; $(Write-Output pwned2) #"`
	out, err := s.PS(context.Background(), psArg(t, shellreq.PSReq{
		Script: `$P.name; $P.other.Length`, Params: map[string]string{"name": hostile, "other": "12345"}}))
	if err != nil {
		t.Fatal(err)
	}
	if text := decodeReply(t, out)["text"].(string); text != hostile+"\n5" {
		t.Errorf("output = %q", text)
	}
	if _, err := s.PS(context.Background(), psArg(t, shellreq.PSReq{Script: `1`, Params: map[string]string{"Bad Name": "x"}})); err == nil {
		t.Error("a bad parameter name was accepted")
	}
}

func TestPSErrors(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", nil)
	ctx := context.Background()
	_, err := s.PS(ctx, psArg(t, shellreq.PSReq{Script: `throw "boom from script"`}))
	if err == nil || !strings.Contains(err.Error(), "boom from script") || !strings.Contains(err.Error(), "exit 1") {
		t.Errorf("throw = %v", err)
	}
	if err != nil && strings.Contains(err.Error(), "At ") {
		t.Errorf("position lines leaked into the error: %v", err)
	}
	_, err = s.PS(ctx, psArg(t, shellreq.PSReq{Script: `exit 7`}))
	if err == nil || !strings.Contains(err.Error(), "exit 7") {
		t.Errorf("exit 7 = %v", err)
	}
	_, err = s.PS(ctx, psArg(t, shellreq.PSReq{Script: `Get-NoSuchCommandAnywhere`}))
	if err == nil || !strings.Contains(err.Error(), "Get-NoSuchCommandAnywhere") {
		t.Errorf("unknown command = %v", err)
	}
	for name, req := range map[string]shellreq.PSReq{
		"empty":   {Script: "  \n "},
		"bad as":  {Script: "1", Opts: shellreq.Opts{As: "xml"}},
		"too big": {Script: strings.Repeat("a", shellreq.MaxScript+1)},
	} {
		if _, err := s.PS(ctx, psArg(t, req)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestPSRedactsOutput(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", nil)
	out, err := s.PS(context.Background(), psArg(t, shellreq.PSReq{Script: `"card 4111 1111 1111 1111 mail jo@example.com"`}))
	if err != nil {
		t.Fatal(err)
	}
	if text := decodeReply(t, out)["text"].(string); text != "card ****1111 mail j***@example.com" {
		t.Errorf("text = %q", text)
	}
	off, _ := newTestService(t, "ps", func(c *Config) { c.Redact = false })
	out, _ = off.PS(context.Background(), psArg(t, shellreq.PSReq{Script: `"4111 1111 1111 1111"`}))
	if !strings.Contains(string(out), "4111 1111 1111 1111") {
		t.Errorf("redact off still masked: %s", out)
	}
}

// -disk-raw reaches a ps table export.
func TestPSDiskRaw(t *testing.T) {
	needPowerShell(t)
	const card = "4111111111111111"
	for _, raw := range []bool{false, true} {
		s, _ := newTestService(t, "ps", func(c *Config) { c.Redact, c.DiskRaw = true, raw })
		fe := &fakeExport{}
		s.SetExporter(fe.fn)
		arg := psArg(t, shellreq.PSReq{Script: `[pscustomobject]@{ note = "card ` + card + `" }`,
			Opts: shellreq.Opts{To: shellreq.ToDisk, As: shellreq.AsTable}})
		if _, err := s.PS(context.Background(), arg); err != nil {
			t.Fatal(err)
		}
		hasCard := false
		for _, row := range fe.rows {
			for _, v := range row {
				if strings.Contains(fmt.Sprint(v), card) {
					hasCard = true
				}
			}
		}
		if hasCard != raw {
			t.Errorf("raw=%v: card present=%v in %v", raw, hasCard, fe.rows)
		}
	}
}

// -to disk streams the script's output: a table as CSV records, text as lines,
// and the capture limit no longer applies.
func TestPSStreamsToDisk(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", func(c *Config) { c.CaptureMax = 512 })
	fe := &fakeExport{}
	s.SetExporter(fe.fn)
	arg := psArg(t, shellreq.PSReq{Script: `1..200 | ForEach-Object { [pscustomobject]@{ n = $_ } }`,
		Opts: shellreq.Opts{To: shellreq.ToDisk, As: shellreq.AsTable}})
	if _, err := s.PS(context.Background(), arg); err != nil {
		t.Fatal(err)
	}
	if len(fe.rows) != 200 || fe.req.Format != "csv" || len(fe.req.Cols) != 1 || fe.req.Cols[0] != "n" {
		t.Fatalf("%d rows, req %+v", len(fe.rows), fe.req)
	}
	if fe.rows[199][0] != "200" {
		t.Errorf("last row = %v", fe.rows[199])
	}
}

func TestPSTextToDisk(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", nil)
	fe := &fakeExport{}
	s.SetExporter(fe.fn)
	arg := psArg(t, shellreq.PSReq{Script: `"line one"; "line two"`,
		Opts: shellreq.Opts{To: shellreq.ToDisk, As: shellreq.AsText}})
	if _, err := s.PS(context.Background(), arg); err != nil {
		t.Fatal(err)
	}
	if fe.req.Format != "text" || strings.Join(fe.lines, "|") != "line one|line two" {
		t.Fatalf("lines %q, req %+v", fe.lines, fe.req)
	}
}

// A script that fails after some output must fail the transfer, not finish it.
func TestPSStreamFailureIsNotComplete(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", nil)
	fe := &fakeExport{}
	s.SetExporter(fe.fn)
	arg := psArg(t, shellreq.PSReq{Script: `[pscustomobject]@{ n = 1 }; throw "boom"`,
		Opts: shellreq.Opts{To: shellreq.ToDisk, As: shellreq.AsTable}})
	if _, err := s.PS(context.Background(), arg); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	if fe.feedErr == nil {
		t.Error("the feed saw a complete result: the transfer would look complete")
	}
	// A script that dies before its first output fails the same way.
	fe = &fakeExport{}
	s.SetExporter(fe.fn)
	arg = psArg(t, shellreq.PSReq{Script: `throw "early"`, Opts: shellreq.Opts{To: shellreq.ToDisk, As: shellreq.AsTable}})
	if _, err := s.PS(context.Background(), arg); err == nil {
		t.Fatal("an early failure was accepted")
	}
	if fe.req.Feed != nil {
		t.Error("an export was started for a script that failed before its output")
	}
	// exit skips the end marker, so it counts as a failure (documented).
	fe = &fakeExport{}
	s.SetExporter(fe.fn)
	arg = psArg(t, shellreq.PSReq{Script: `"line one"; exit 0`, Opts: shellreq.Opts{To: shellreq.ToDisk, As: shellreq.AsText}})
	if _, err := s.PS(context.Background(), arg); err == nil {
		t.Error("exit was accepted")
	}
	if fe.feedErr == nil {
		t.Error("exit looked like a complete result")
	}
}

// An empty result is a valid empty transfer, and -cols matches like a reply
// (case-insensitively, keeping the table's spelling).
func TestPSStreamEmptyAndCols(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", nil)
	fe := &fakeExport{}
	s.SetExporter(fe.fn)
	arg := psArg(t, shellreq.PSReq{Script: `@()`, Opts: shellreq.Opts{To: shellreq.ToDisk, As: shellreq.AsTable}})
	if _, err := s.PS(context.Background(), arg); err != nil {
		t.Fatal(err)
	}
	if fe.req.Feed == nil || fe.feedErr != nil || len(fe.rows) != 0 {
		t.Errorf("empty result: export %+v, feed %v, %d rows", fe.req.Format, fe.feedErr, len(fe.rows))
	}
	// A column asked of an empty result is still an error.
	arg = psArg(t, shellreq.PSReq{Script: `@()`, Opts: shellreq.Opts{To: shellreq.ToDisk, As: shellreq.AsTable, Cols: []string{"nope"}}})
	if _, err := s.PS(context.Background(), arg); err == nil || !strings.Contains(err.Error(), "printed nothing") {
		t.Errorf("cols on an empty result: %v", err)
	}
	// The spelling of a matched column is the table's.
	fe = &fakeExport{}
	s.SetExporter(fe.fn)
	arg = psArg(t, shellreq.PSReq{Script: `[pscustomobject]@{ Name = "x"; Id = 1 }`,
		Opts: shellreq.Opts{To: shellreq.ToDisk, As: shellreq.AsTable, Cols: []string{"name"}}})
	if _, err := s.PS(context.Background(), arg); err != nil {
		t.Fatal(err)
	}
	if len(fe.req.Cols) != 1 || fe.req.Cols[0] != "Name" || len(fe.rows) != 1 || fe.rows[0][0] != "x" {
		t.Errorf("cols %v, rows %v", fe.req.Cols, fe.rows)
	}
}

// -cols and -fmt apply to a streamed ps table.
func TestPSStreamColsAndJSONL(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", nil)
	fe := &fakeExport{}
	s.SetExporter(fe.fn)
	arg := psArg(t, shellreq.PSReq{Script: `[pscustomobject]@{ a = 1; b = 2 }`,
		Opts: shellreq.Opts{To: shellreq.ToDisk, As: shellreq.AsTable, Cols: []string{"b"}, Fmt: "jsonl"}})
	if _, err := s.PS(context.Background(), arg); err != nil {
		t.Fatal(err)
	}
	if fe.req.Format != "jsonl" || len(fe.req.Cols) != 1 || fe.req.Cols[0] != "b" {
		t.Errorf("request %+v", fe.req)
	}
	if len(fe.rows) != 1 || len(fe.rows[0]) != 1 || fe.rows[0][0] != "2" {
		t.Errorf("rows %v", fe.rows)
	}
	// An unknown column is refused.
	arg = psArg(t, shellreq.PSReq{Script: `[pscustomobject]@{ a = 1 }`,
		Opts: shellreq.Opts{To: shellreq.ToDisk, As: shellreq.AsTable, Cols: []string{"nope"}}})
	if _, err := s.PS(context.Background(), arg); err == nil || !strings.Contains(err.Error(), "no column") {
		t.Errorf("unknown column: %v", err)
	}
}

func TestPSTTL(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", func(c *Config) { c.PSTTL = time.Hour })
	if _, err := s.PS(context.Background(), psArg(t, shellreq.PSReq{Script: `1`})); err != nil {
		t.Fatal(err)
	}
	s.start = time.Now().Add(-2 * time.Hour)
	_, err := s.PS(context.Background(), psArg(t, shellreq.PSReq{Script: `1`}))
	if err == nil || !strings.Contains(err.Error(), "switched itself off") {
		t.Errorf("after the TTL: %v", err)
	}
}

func TestPSConstrainedLanguage(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", func(c *Config) { c.PSCLM = true })
	out, err := s.PS(context.Background(), psArg(t, shellreq.PSReq{Script: `$ExecutionContext.SessionState.LanguageMode`}))
	if err != nil || decodeReply(t, out)["text"] != "ConstrainedLanguage" {
		t.Errorf("language mode = %s, %v", out, err)
	}
}

func TestPSBudgetAndTruncation(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", nil)
	out, err := s.PS(context.Background(), psArg(t, shellreq.PSReq{Script: `1..500 | ForEach-Object { "line number $_" }`, Opts: shellreq.Opts{MaxBytes: 300}}))
	if err != nil {
		t.Fatal(err)
	}
	rep := decodeReply(t, out)
	if rep["more"] != true || rep["n"].(float64) != 500 || len(rep["text"].(string)) > 300 {
		t.Errorf("budget: more=%v n=%v len=%d", rep["more"], rep["n"], len(rep["text"].(string)))
	}
	small, _ := newTestService(t, "ps", func(c *Config) { c.CaptureMax = 1024 })
	_, err = small.PS(context.Background(), psArg(t, shellreq.PSReq{Script: `1..2000 | ForEach-Object { [pscustomobject]@{ a = $_ } }`, Opts: shellreq.Opts{As: shellreq.AsTable}}))
	if err == nil || !strings.Contains(err.Error(), "printed more than") {
		t.Errorf("capture limit on a table: %v", err)
	}
}

// The whole process tree must die when the call is cancelled: powershell.exe
// starts children, and az starts a Python process.
func TestProcessTreeIsKilled(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	countPings := func() string {
		out, _ := exec.Command(psExe(t), "-NoProfile", "-Command",
			`(Get-CimInstance Win32_Process -Filter "Name='PING.EXE'" | Where-Object { $_.CommandLine -match '-n 60 127.0.0.1' } | Measure-Object).Count`).Output()
		return strings.TrimSpace(string(out))
	}
	// Run the call in the background and cancel it ourselves once the child is
	// visible: a slow machine must not race a fixed deadline.
	callDone := make(chan error, 1)
	go func() {
		// The child is a ping with a recognisable arguments list, started from the script.
		_, err := s.PS(ctx, psArg(t, shellreq.PSReq{Script: `Start-Process -FilePath ping.exe -ArgumentList '-n','60','127.0.0.1' -WindowStyle Hidden -PassThru | Out-Null; Start-Sleep -Seconds 60`}))
		callDone <- err
	}()
	seen := ""
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
		if n := countPings(); n != "0" && n != "" {
			seen = n
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if seen == "" {
		cancel()
		<-callDone
		t.Fatalf("the child ping never appeared, so the kill below would prove nothing")
	}
	tc := time.Now()
	cancel()
	select {
	case err := <-callDone:
		if err == nil || !strings.Contains(err.Error(), "did not finish") {
			t.Fatalf("cancel = %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the call did not stop after cancel")
	}
	if d := time.Since(tc); d > 20*time.Second {
		t.Errorf("the call took %v to stop after cancel", d)
	}
	// Any ping started by this test must be gone; the kill can take a moment.
	gone := false
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
		if n := countPings(); n == "0" {
			gone = true
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if !gone {
		t.Error("ping process(es) from the cancelled script are still running")
		if exe, ferr := findPS("", false); ferr == nil {
			_ = exec.Command(exe, "-NoProfile", "-Command",
				`Get-CimInstance Win32_Process -Filter "Name='PING.EXE'" | Where-Object { $_.CommandLine -match '-n 60 127.0.0.1' } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force }`).Run()
		}
	}
}
func TestPSTempFilesAreRemoved(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", nil)
	if _, err := s.PS(context.Background(), psArg(t, shellreq.PSReq{Script: `1`})); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(s.tmpDir())
	if len(entries) != 0 {
		t.Errorf("%d temp script(s) left behind", len(entries))
	}
}

func TestEncodeCommandRoundTrip(t *testing.T) {
	exe := psExe(t)
	script := `Write-Output "ünï ✓"`
	out, err := exec.Command(exe, "-NoProfile", "-NonInteractive", "-EncodedCommand", encodeCommand("[Console]::OutputEncoding=[Text.Encoding]::UTF8;"+script)).Output()
	if err != nil || strings.TrimSpace(string(out)) != "ünï ✓" {
		t.Errorf("encoded command: %q, %v", out, err)
	}
}

func TestFindPS(t *testing.T) {
	needPowerShell(t)
	p, err := findPS("", false)
	if err != nil || p == "" {
		t.Fatalf("findPS = %q, %v", p, err)
	}
	if os.Getenv("GOUI_PS_EXE") == "" && !strings.HasSuffix(strings.ToLower(p), "powershell.exe") {
		t.Errorf("default findPS = %q", p)
	}
	if _, err := findPS(`C:\no\such\powershell.exe`, false); err == nil {
		t.Error("a missing explicit path was accepted")
	}
}

func TestFindPSEnvOverride(t *testing.T) {
	needPowerShell(t)
	real, err := findPS("", false)
	if err != nil {
		t.Skipf("no PowerShell to point at: %v", err)
	}
	t.Setenv("GOUI_PS_EXE", real)
	if p, err := findPS("", false); err != nil || p != real {
		t.Fatalf("env override = %q, %v; want %q", p, err, real)
	}
	// An explicit argument still wins over the environment.
	if p, err := findPS(real, false); err != nil || p != real {
		t.Fatalf("explicit = %q, %v", p, err)
	}
	// A bad env path is an error, not a silent fallback.
	t.Setenv("GOUI_PS_EXE", `C:\no\such\powershell.exe`)
	if _, err := findPS("", false); err == nil {
		t.Error("a missing env path was accepted")
	}
}

func TestLocateAzFindsPythonLayout(t *testing.T) {
	dir := t.TempDir()
	if err := writeFile(dir+`\wbin\az.cmd`, "@echo off"); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(dir+`\python.exe`, "x"); err != nil {
		t.Fatal(err)
	}
	tool, err := locateAz(dir + `\wbin\az.cmd`)
	if err != nil || tool.viaCmd || !strings.HasSuffix(tool.exe, "python.exe") || strings.Join(tool.pre, " ") != "-IBm azure.cli" {
		t.Errorf("tool = %+v, %v", tool, err)
	}
	// Without the Python next to it, az.cmd is started through cmd.exe.
	if err := os.Remove(dir + `\python.exe`); err != nil {
		t.Fatal(err)
	}
	tool, err = locateAz(dir + `\wbin\az.cmd`)
	if err != nil || !tool.viaCmd {
		t.Errorf("fallback tool = %+v, %v", tool, err)
	}
	if _, err := locateAz(dir + `\nothing.cmd`); err == nil {
		t.Error("a missing -az-exe was accepted")
	}
}

func TestPSStreamStdin(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	in := make(chan string, 3)
	in <- "alpha"
	in <- "beta"
	// The channel stays open: PSStream must still return when the script exits.
	out, err := s.PSStream(ctx, psArg(t, shellreq.PSReq{
		Script: `$a=[Console]::In.ReadLine(); $b=[Console]::In.ReadLine(); Write-Output "$a|$b"`,
	}), in)
	close(in)
	if err != nil {
		t.Fatal(err)
	}
	rep := decodeReply(t, out)
	if rep["text"] != "alpha|beta" {
		t.Errorf("text = %q (%s)", rep["text"], out)
	}
	// The audit entry summarizes the streamed stdin.
	b, err := os.ReadFile(filepath.Join(s.cfg.Dir, "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("alpha\r\nbeta\r\n"))
	for _, want := range []string{`"stdin_lines":2`, `"stdin_sha256":"` + hex.EncodeToString(sum[:]) + `"`, `"verb":"script-stdin"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("audit %s lacks %s", b, want)
		}
	}
}

func TestPSStreamScriptIgnoresStdin(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	in := make(chan string) // never fed, never closed
	out, err := s.PSStream(ctx, psArg(t, shellreq.PSReq{Script: `Write-Output "no input"`}), in)
	if err != nil {
		t.Fatal(err)
	}
	rep := decodeReply(t, out)
	if rep["text"] != "no input" {
		t.Errorf("text = %q", rep["text"])
	}
}

func TestPSStreamCancelWhileBlocked(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", nil)
	ctx, cancel := context.WithCancel(context.Background())
	in := make(chan string) // never fed
	done := make(chan error, 1)
	go func() {
		_, err := s.PSStream(ctx, psArg(t, shellreq.PSReq{Script: `[Console]::In.ReadLine() | Out-Null`}), in)
		done <- err
	}()
	time.Sleep(300 * time.Millisecond) // the script is blocked in ReadLine
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected cancellation error")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("PSStream did not return after cancel")
	}
}

func TestPSStreamEmptyStdin(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", nil)
	in := make(chan string)
	close(in)
	out, err := s.PSStream(context.Background(), psArg(t, shellreq.PSReq{
		Script: `$l=[Console]::In.ReadLine(); if ($null -eq $l) { "eof" } else { "got:$l" }`,
	}), in)
	if err != nil {
		t.Fatal(err)
	}
	rep := decodeReply(t, out)
	if rep["text"] != "eof" {
		t.Errorf("text = %q (%s)", rep["text"], out)
	}
}

func TestPSStreamUnreadStdinReturns(t *testing.T) {
	needPowerShell(t)
	s, _ := newTestService(t, "ps", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	in := make(chan string, 8)
	for i := 0; i < 8; i++ {
		in <- strings.Repeat("x", 32<<10) // big lines the script never reads
	}
	out, err := s.PSStream(ctx, psArg(t, shellreq.PSReq{Script: `Write-Output "no input"`}), in)
	if err != nil {
		t.Fatal(err)
	}
	rep := decodeReply(t, out)
	if rep["text"] != "no input" {
		t.Errorf("text = %q", rep["text"])
	}
}
