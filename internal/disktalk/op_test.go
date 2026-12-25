package disktalk

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goui/internal/shellreq"
)

func TestParseRanges(t *testing.T) {
	got, err := parseRanges("18,20-22")
	if err != nil || len(got) != 4 || got[0] != 18 || got[3] != 22 {
		t.Errorf("%v %v", got, err)
	}
	for _, bad := range []string{"", "x", "3-1", "1-", "-1", "0-99999"} {
		if _, err := parseRanges(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// The operator's -disk-raw is what the transfer and its manifest record for a
// job export.
func TestJobExportRaw(t *testing.T) {
	e := newE2E(t, OSFS{}, func(c *Config) { c.Raw = true })
	e.c.Close() // no collector: the manifest stays on the share to be read
	jobs := func(id int) (JobData, error) {
		return JobData{Family: "sql", Cols: []string{"id"}, Rows: [][]any{{1}}}, nil
	}
	b, _ := json.Marshal(shellreq.DiskReq{Op: shellreq.DiskExport, ID: 5})
	if _, err := e.h.Handler(jobs)(context.Background(), string(b)); err != nil {
		t.Fatal(err)
	}
	tr := e.h.newestOf(5)
	if tr == nil || tr.Redact {
		t.Fatalf("-disk-raw: the export should say redact=false: %+v", tr)
	}
	e.h.Start()
	deadline := time.Now().Add(10 * time.Second)
	for {
		files, _ := filepath.Glob(filepath.Join(e.share, e.ns, "out", "*-man-*.gdk"))
		if len(files) > 0 {
			raw, err := os.ReadFile(files[0])
			if err != nil {
				t.Fatal(err)
			}
			xid, _ := ParseXID(tr.XID)
			if _, pt, err := Open(e.keys.Transfer(xid), raw); err != nil {
				t.Fatal(err)
			} else {
				var man map[string]any
				if err := json.Unmarshal(pt, &man); err != nil {
					t.Fatal(err)
				}
				if man["redact"] != false {
					t.Errorf("the manifest says redact=%v", man["redact"])
				}
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the manifest was never written")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestHandlerExportStatusAndControl(t *testing.T) {
	e := newE2E(t, OSFS{}, func(c *Config) {
		c.RemoteState = func() string { return "locked" }
	})
	jobs := func(id int) (JobData, error) {
		if id == 5 {
			return JobData{Family: "sql", Verb: "sql rpt", Cols: []string{"id", "name", "hash"}, Rows: testRows(500)}, nil
		}
		if id == 6 {
			return JobData{Family: "ps", Text: "a\nb\n", IsText: true}, nil
		}
		return JobData{}, context.DeadlineExceeded
	}
	call := func(r shellreq.DiskReq) (map[string]any, error) {
		b, _ := json.Marshal(r)
		out, err := e.h.Handler(jobs)(context.Background(), string(b))
		if err != nil {
			return nil, err
		}
		var m map[string]any
		if err := json.Unmarshal(out, &m); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
		return m, nil
	}
	if _, err := call(shellreq.DiskReq{Op: shellreq.DiskStatus, ID: 5}); err == nil || !strings.Contains(err.Error(), "no transfer") {
		t.Errorf("status of nothing: %v", err)
	}
	m, err := call(shellreq.DiskReq{Op: shellreq.DiskExport, ID: 5})
	if err != nil || m["xs"] != "send" || m["fmt"] != "csv" || m["rows"].(float64) != 500 {
		t.Fatalf("export: %v %v", m, err)
	}
	if tr := e.h.newestOf(5); tr == nil || !tr.Redact {
		t.Errorf("a job export should say redact=true: %+v", tr)
	}
	if _, err := call(shellreq.DiskReq{Op: shellreq.DiskExport, ID: 6, Fmt: "csv"}); err == nil {
		t.Error("a text job exported as csv")
	}
	if _, err := call(shellreq.DiskReq{Op: shellreq.DiskExport, ID: 5, Fmt: "text"}); err == nil {
		t.Error("a table job exported as text")
	}
	if m, err = call(shellreq.DiskReq{Op: shellreq.DiskExport, ID: 6}); err != nil || m["fmt"] != "text" {
		t.Errorf("text export: %v %v", m, err)
	}
	m, err = call(shellreq.DiskReq{Op: shellreq.DiskStatus})
	if err != nil || m["disk"] == nil || m["remote_state"] != "locked" || len(m["x"].([]any)) != 2 {
		t.Errorf("status all: %v %v", m, err)
	}
	if _, err := call(shellreq.DiskReq{Op: shellreq.DiskResend, ID: 5, Chunks: "0"}); err != nil {
		t.Error(err)
	}
	if _, err := call(shellreq.DiskReq{Op: shellreq.DiskResend, ID: 5, Chunks: "99"}); err == nil {
		t.Error("resend of a missing chunk")
	}
	// Nothing was written to the drive in this test (the sender does not run):
	// an ack may not pretend otherwise.
	if _, err := call(shellreq.DiskReq{Op: shellreq.DiskAck, ID: 5, Upto: 0}); err == nil || !strings.Contains(err.Error(), "not on the drive") {
		t.Errorf("ack of an unwritten chunk: %v", err)
	}
	if _, err := call(shellreq.DiskReq{Op: shellreq.DiskAck, ID: 99, Upto: 0}); err == nil {
		t.Error("ack of a missing transfer")
	}
	if _, err := call(shellreq.DiskReq{Op: shellreq.DiskAck, ID: 5, Upto: -1}); err == nil {
		t.Error("a negative ack accepted")
	}
	if m, err = call(shellreq.DiskReq{Op: shellreq.DiskCancel, ID: 5}); err != nil || m["xs"] != "cancel" {
		t.Errorf("cancel: %v %v", m, err)
	}
	if _, err := call(shellreq.DiskReq{Op: "bogus"}); err == nil {
		t.Error("unknown op accepted")
	}
	// A probe writes a file the collector reads.
	if _, err := call(shellreq.DiskReq{Op: shellreq.DiskProbe}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(e.c.Probes()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the collector never saw the probe")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
