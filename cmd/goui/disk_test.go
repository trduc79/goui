package main

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goui/internal/disktalk"
	"goui/internal/rdpbridge"
	"goui/internal/shellx"
)

func TestPlanDiskCalls(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"status"}, `{"op":"status"}`},
		{[]string{"status", "7"}, `{"op":"status","id":7}`},
		{[]string{"export", "#7"}, `{"op":"export","id":7}`},
		{[]string{"resend", "7", "18,20-22"}, `{"op":"resend","id":7,"chunks":"18,20-22"}`},
		{[]string{"cancel", "7"}, `{"op":"cancel","id":7}`},
		{[]string{"ack", "7", "12"}, `{"op":"ack","id":7,"upto":12}`},
		{[]string{"ack", "7", "0"}, `{"op":"ack","id":7}`}, // upto 0 is the JSON default
		{[]string{"probe"}, `{"op":"probe"}`},
	}
	for _, c := range cases {
		call, err := planDiskCall(c.args, shellCLI{})
		if err != nil || call.arg != c.want || call.op != rdpbridge.ExecDisk {
			t.Errorf("%v -> %q %v, want %q", c.args, call.arg, err, c.want)
		}
	}
	call, err := planDiskCall([]string{"export", "7"}, shellCLI{fmtName: "jsonl"})
	if err != nil || call.arg != `{"op":"export","id":7,"fmt":"jsonl"}` {
		t.Errorf("fmt: %q %v", call.arg, err)
	}
	for _, bad := range [][]string{nil, {"bogus"}, {"export"}, {"export", "x"}, {"resend", "7"}, {"ack", "7"}, {"ack", "7", "x"}, {"ack", "7", "-1"}, {"status", "1", "2"}, {"probe", "1"}} {
		if _, err := planDiskCall(bad, shellCLI{}); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	// `job export` goes the same way, through the shell planner.
	call, err = planShellCall("job", []string{"export", "9"}, shellCLI{})
	if err != nil || call.op != rdpbridge.ExecDisk || call.arg != `{"op":"export","id":9}` {
		t.Errorf("job export: %q %v", call.arg, err)
	}
}

// -disk-raw is the operator's flag, and it reaches the shell config.
func TestDiskRawFlag(t *testing.T) {
	var d diskFlags
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	d.register(fs)
	var c shellx.Config
	d.apply(&c)
	if c.DiskRaw {
		t.Error("raw is on by default")
	}
	if err := fs.Parse([]string{"-disk-raw"}); err != nil {
		t.Fatal(err)
	}
	d.apply(&c)
	if !c.DiskRaw {
		t.Error("-disk-raw did not reach the shell config")
	}
}

// diskMetrics is the one place the disk path's state meets the dashboard record.
func TestDiskMetricsWiring(t *testing.T) {
	old := rdpbridge.Stats
	rdpbridge.Stats = rdpbridge.NewMetrics()
	defer func() { rdpbridge.Stats = old }()
	diskMetrics(disktalk.Metrics{State: "slow", KBs: 41, Xfers: 2, Chunks: 7, Bytes: 3 << 20, Stuck: 1, Err: "E"})
	d := rdpbridge.Stats.Snapshot().Disk
	if d == nil || *d != (rdpbridge.DiskInfo{State: "slow", KBs: 41, Xfers: 2, Chunks: 7, Bytes: 3 << 20, Stuck: 1, Err: "E"}) {
		t.Fatalf("disk metrics = %+v", d)
	}
}

// The D3 flags reach the helper config.
func TestDiskStreamsAndYieldFlags(t *testing.T) {
	var d diskFlags
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	d.register(fs)
	if err := fs.Parse([]string{"-disk-streams", "2", "-disk-yield"}); err != nil {
		t.Fatal(err)
	}
	if d.streams != 2 || !d.yield {
		t.Errorf("streams %d, yield %v", d.streams, d.yield)
	}
}

// job wait tells a running job from a result, and reads a transfer's state.
func TestJobWaitReplies(t *testing.T) {
	for _, tc := range []struct {
		in      string
		running bool
	}{
		{`{"job":7,"state":"run"}`, true},
		{`{"job":7,"state":"wait","ms":10}`, true},
		{`{"cols":["state"],"rows":[["run"]]}`, false}, // a result with a state column
		{`{"text":"done"}`, false},
	} {
		got, err := jobStillRunning([]byte(tc.in))
		if err != nil || got != tc.running {
			t.Errorf("%s -> %v %v, want %v", tc.in, got, err, tc.running)
		}
	}
	if _, err := jobStillRunning([]byte("nope")); err == nil {
		t.Error("bad JSON accepted")
	}
	if _, err := jobStillRunning([]byte(`{"job":7,"state":"dropped"}`)); err == nil {
		t.Error("an unknown state was accepted")
	}
	if xs, e, err := transferState([]byte(`{"job":7,"xs":"send","xc":2,"err":"x"}`)); err != nil || xs != "send" || e != "x" {
		t.Errorf("transfer state %q %q %v", xs, e, err)
	}
	if _, _, err := transferState([]byte(`{"job":7}`)); err == nil {
		t.Error("a disk reply without xs was accepted")
	}
}

// The namespace folder of an upload is found on the share, and more than one
// needs a name.
func TestFindNamespace(t *testing.T) {
	dir := t.TempDir()
	if _, err := findNamespace(dir, ""); err == nil {
		t.Error("no namespace accepted")
	}
	if err := os.MkdirAll(filepath.Join(dir, "aabbccdd", "out"), 0o700); err != nil {
		t.Fatal(err)
	}
	ns, err := findNamespace(dir, "")
	if err != nil || ns != "aabbccdd" {
		t.Errorf("%q %v", ns, err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "11223344", "out"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := findNamespace(dir, ""); err == nil {
		t.Error("two namespaces without -ns accepted")
	}
	if ns, err := findNamespace(dir, "11223344"); err != nil || ns != "11223344" {
		t.Errorf("%q %v", ns, err)
	}
	if ns, err := findNamespace(dir, "ffffffff"); err != nil || ns != "ffffffff" {
		t.Errorf("a named namespace: %q %v", ns, err)
	}
	if _, err := findNamespace(dir, "not-hex"); err == nil {
		t.Error("a bad -ns accepted")
	}
}

// Installing a plugin keeps the old exe and only touches the configured path.
func TestInstallUploadPlugin(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "edgeai.exe")
	if err := os.WriteFile(exe, []byte("old"), 0o700); err != nil {
		t.Fatal(err)
	}
	old, had := pluginExe["edge"]
	pluginExe["edge"] = exe
	defer func() {
		if had {
			pluginExe["edge"] = old
		} else {
			delete(pluginExe, "edge")
		}
	}()
	src := filepath.Join(dir, "new.exe")
	if err := os.WriteFile(src, []byte("new"), 0o700); err != nil {
		t.Fatal(err)
	}
	msg, err := installUpload("plugin:edge", src)
	if err != nil || !strings.Contains(msg, "edge") {
		t.Fatalf("%q %v", msg, err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "new" {
		t.Errorf("exe = %q", b)
	}
	if olds, _ := filepath.Glob(exe + ".*.old"); len(olds) != 1 {
		t.Errorf("the old exe is gone: %v", olds)
	} else if b, _ := os.ReadFile(olds[0]); string(b) != "old" {
		t.Errorf("the old exe = %q", b)
	}
	if _, err := installUpload("plugin:nope", src); err == nil {
		t.Error("an unknown plugin was accepted")
	}
	if _, err := installUpload("other", src); err == nil {
		t.Error("an unknown target was accepted")
	}
}

// A queued request names its family, which maps to the same opcode the link uses.
func TestShellOpCode(t *testing.T) {
	for name, want := range map[string]uint8{"sql": rdpbridge.ExecSQL, "az": rdpbridge.ExecAz, "ps": rdpbridge.ExecPS,
		"recipe": rdpbridge.ExecRecipe, "job": rdpbridge.ExecJob, "ctx": rdpbridge.ExecCtx, "disk": rdpbridge.ExecDisk} {
		if got, err := shellOpCode(name); err != nil || got != want {
			t.Errorf("%s -> %#x %v, want %#x", name, got, err, want)
		}
	}
	if _, err := shellOpCode("bogus"); err == nil {
		t.Error("an unknown family was accepted")
	}
}

// A queued request's answer is read from the share, once.
func TestReadQueuedResponse(t *testing.T) {
	keys := disktalk.NewKeys([]byte("0123456789abcdef0123456789abcdef"))
	dir, ns := t.TempDir(), "aabbccdd"
	seq := uint64(7)
	write := func(seq uint64, rid string, ok bool, data []byte, errText string) string {
		t.Helper()
		folder := filepath.Join(dir, ns, "out", disktalk.ResponseDir)
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(map[string]any{"v": 1, "seq": seq, "rid": rid, "ok": ok, "data": data, "err": errText})
		file, err := disktalk.Seal(keys.Queue(ns), disktalk.Header{Kind: disktalk.KindRequest, XID: [8]byte{byte(seq)}, Index: uint32(seq), Attempt: 3}, body)
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(folder, disktalk.ResponseName(seq))
		if err := os.WriteFile(p, file, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := write(seq, "rid-a", true, []byte("hello"), "")
	out, err := readQueuedResponse(dir, ns, keys, seq, "rid-a", time.Second)
	if err != nil || string(out) != "hello" {
		t.Errorf("%q %v", out, err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Error("the answer was not removed after it was read")
	}
	write(seq+1, "rid-b", false, nil, "the query failed")
	if _, err := readQueuedResponse(dir, ns, keys, seq+1, "rid-b", time.Second); err == nil || !strings.Contains(err.Error(), "the query failed") {
		t.Errorf("an error answer: %v", err)
	}
	// A stale answer (same sequence number, another request id) is not printed.
	write(seq+2, "old", true, []byte("stale"), "")
	if _, err := readQueuedResponse(dir, ns, keys, seq+2, "new", 0); err == nil || !strings.Contains(err.Error(), "no answer") {
		t.Errorf("a stale answer: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ns, "out", disktalk.ResponseDir, disktalk.ResponseName(seq+2))); err != nil {
		t.Error("the stale answer was removed")
	}
	if _, err := readQueuedResponse(dir, ns, keys, seq+3, "rid-d", 0); err == nil || !strings.Contains(err.Error(), "no answer") {
		t.Errorf("a missing answer: %v", err)
	}
}

// A "@<uid>" script or query is replaced by the staged upload; anything else
// is left alone.
func TestResolveUploadRef(t *testing.T) {
	root := t.TempDir()
	uid := "0102030405060708"
	dir := filepath.Join(root, uid)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	script := []byte("Get-Date")
	sum := sha256.Sum256(script)
	if err := os.WriteFile(filepath.Join(dir, "s.ps1"), script, 0o600); err != nil {
		t.Fatal(err)
	}
	meta, _ := json.Marshal(map[string]any{"name": "s.ps1", "sha256": hex.EncodeToString(sum[:]), "bytes": len(script)})
	if err := os.WriteFile(filepath.Join(dir, "upload.json"), meta, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := resolveUploadRef(root, rdpbridge.ExecPS, `{"file_ref":"0102","raw":false}`)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil || m["script"] != "Get-Date" {
		t.Errorf("script = %v (%v)", m["script"], err)
	}
	if _, still := m["file_ref"]; still {
		t.Error("file_ref was not cleared")
	}
	// A script that looks like a reference but is not marked as one stays.
	if out, err := resolveUploadRef(root, rdpbridge.ExecPS, `{"script":"@0102"}`); err != nil || !strings.Contains(out, "@0102") {
		t.Errorf("a plain script changed: %s %v", out, err)
	}
	if _, err := resolveUploadRef(root, rdpbridge.ExecPS, `{"file_ref":"ffff"}`); err == nil {
		t.Error("an unknown upload was accepted")
	}
	// The stream form resolves too.
	if out, err := resolveUploadRef(root, rdpbridge.ExecPSStream, `{"file_ref":"0102"}`); err != nil || !strings.Contains(out, "Get-Date") {
		t.Errorf("stream: %s %v", out, err)
	}
}

// -f @<hex> goes as a reference (and the SQL guard does not refuse it first);
// -f @name still reads the file here.
func TestPlanUploadFile(t *testing.T) {
	dir := t.TempDir()
	local := filepath.Join(dir, "@myfile.ps1")
	if err := os.WriteFile(local, []byte(`"hi from the file"`), 0o600); err != nil {
		t.Fatal(err)
	}
	call, err := planShellCall("ps", nil, shellCLI{file: local})
	if err != nil || !strings.Contains(call.arg, "hi from the file") {
		t.Errorf("a host file named @myfile.ps1: %s %v", call.arg, err)
	}
	call, err = planShellCall("ps", nil, shellCLI{file: "@0102"})
	if err != nil || !strings.Contains(call.arg, `"file_ref":"0102"`) {
		t.Errorf("an upload reference: %s %v", call.arg, err)
	}
	// The SQL guard would refuse "@0102" as a query, but a reference skips it.
	call, err = planShellCall("sql", nil, shellCLI{file: "@0102"})
	if err != nil || !strings.Contains(call.arg, `"file_ref":"0102"`) {
		t.Errorf("sql upload reference: %s %v", call.arg, err)
	}
}

func TestSizeFlag(t *testing.T) {
	for in, want := range map[string]int64{"256KB": 256 << 10, "16MB": 16 << 20, "2gb": 2 << 30, "32KB/s": 32 << 10, "100": 100} {
		var s sizeFlag
		if err := s.Set(in); err != nil || s.v != want {
			t.Errorf("%s -> %d %v", in, s.v, err)
		}
	}
	var s sizeFlag
	if s.Set("abc") == nil || s.Set("-1") == nil {
		t.Error("bad size accepted")
	}
	if (sizeFlag{}).or(5) != 5 || (sizeFlag{v: 3}).or(5) != 3 {
		t.Error("or")
	}
}

func TestCopyResultAndSyncedFolders(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "r.csv.gz")
	f, _ := os.Create(src)
	zw := gzip.NewWriter(f)
	zw.Write([]byte("a,b\n1,2\n"))
	zw.Close()
	f.Close()
	plain := filepath.Join(dir, "out", "r.csv")
	if err := copyResult(src, plain, false); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(plain); string(b) != "a,b\n1,2\n" {
		t.Errorf("decompressed copy = %q", b)
	}
	keep := filepath.Join(dir, "out", "r.csv.gz")
	if err := copyResult(src, keep, false); err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(src)
	if b, _ := os.ReadFile(keep); string(a) != string(b) {
		t.Error(".gz target must be a plain copy")
	}
	if err := copyResult(src, plain, false); err == nil {
		t.Error("an existing file was overwritten")
	}
	if !inSyncedFolder(`C:\Users\x\OneDrive - Corp\data.csv`) || inSyncedFolder(`C:\data\x.csv`) {
		t.Error("inSyncedFolder")
	}
}

// Rule R5 of docs/plan-disktalk.md: nothing but internal/disktalk touches the
// redirected drive. The only other place the word may appear is the help text of the
// -disk flag.
func TestNothingOutsideDisktalkTouchesTheRedirectedDrive(t *testing.T) {
	allowed := map[string]bool{filepath.Join("cmd", "goui", "disk.go"): true, filepath.Join("cmd", "goui", "disk_test.go"): true}
	root := filepath.Join("..", "..")
	for _, d := range []string{"cmd", "internal"} {
		_ = filepath.Walk(filepath.Join(root, d), func(p string, fi os.FileInfo, err error) error {
			if err != nil || fi.IsDir() || !strings.HasSuffix(p, ".go") {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			if strings.HasPrefix(rel, filepath.Join("internal", "disktalk")) || allowed[rel] {
				return nil
			}
			b, _ := os.ReadFile(p)
			if strings.Contains(strings.ToLower(string(b)), "tsclient") {
				t.Errorf("%s mentions tsclient", rel)
			}
			return nil
		})
	}
}

// "-to disk" rides in the request options of sql, az and the recipes, and a bad
// destination is refused before anything is typed.
func TestPlanToDisk(t *testing.T) {
	for _, tc := range []struct {
		sub  string
		args []string
	}{
		{"sql", []string{"SELECT 1"}},
		{"az", []string{"group", "list"}},
		{"adf", []string{"runs"}},
	} {
		call, err := planShellCall(tc.sub, tc.args, shellCLI{to: "disk", fmtName: "jsonl"})
		if err != nil {
			t.Fatalf("%s: %v", tc.sub, err)
		}
		if !strings.Contains(call.arg, `"to":"disk"`) || !strings.Contains(call.arg, `"fmt":"jsonl"`) {
			t.Errorf("%s: the request does not carry the disk options: %s", tc.sub, call.arg)
		}
		if _, err := planShellCall(tc.sub, tc.args, shellCLI{to: "usb"}); err == nil {
			t.Errorf("%s: -to usb accepted", tc.sub)
		}
	}
	// -fmt without -to is a job/disk export option, not a request option.
	call, err := planShellCall("sql", []string{"SELECT 1"}, shellCLI{fmtName: "jsonl"})
	if err != nil || strings.Contains(call.arg, `"fmt"`) {
		t.Errorf("fmt leaked into a normal query: %v %s", err, call.arg)
	}
}
