package rdpbridge

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestCompactRoundTrip(t *testing.T) {
	h := Hello{Host: "RDP-HOST-01", User: "edwin", Caps: 0b1011, Ver: 1}
	gotH, err := DecodeHello(h.Encode())
	if err != nil || gotH != h {
		t.Fatalf("hello: %+v err=%v", gotH, err)
	}

	e := Exec{ID: 42, Op: ExecReadFile, Arg: `C:\logs\deploy.log`}
	gotE, err := DecodeExec(e.Encode())
	if err != nil || gotE != e {
		t.Fatalf("exec: %+v err=%v", gotE, err)
	}

	r := Result{ID: 42, OK: true, Data: []byte("line1\nline2\n")}
	gotR, err := DecodeResult(r.Encode())
	if err != nil || gotR.ID != r.ID || gotR.OK != r.OK || !bytes.Equal(gotR.Data, r.Data) {
		t.Fatalf("result: %+v err=%v", gotR, err)
	}
}

func TestPackUnpack(t *testing.T) {
	for _, msg := range [][]byte{
		Exec{ID: 1, Op: ExecReadFile, Arg: `C:\logs\deploy.log`}.Encode(),
		Result{ID: 1, OK: true, Data: bytes.Repeat([]byte("status ok; "), 40)}.Encode(),
		{}, // empty
	} {
		got, err := Unpack(Pack(msg))
		if err != nil {
			t.Fatalf("unpack: %v", err)
		}
		if !bytes.Equal(got, msg) {
			t.Fatalf("roundtrip mismatch for %d bytes", len(msg))
		}
	}
}

// TestCompactIsSmallerThanJSON documents the whole point: the compact+packed
// wire form of a realistic command is a fraction of the equivalent JSON.
func TestCompactIsSmallerThanJSON(t *testing.T) {
	e := Exec{ID: 42, Op: ExecReadFile, Arg: `C:\logs\deploy.log`}

	jsonForm, _ := json.Marshal(map[string]any{
		"v": 1, "sid": "a1b2c3d4", "seq": 42, "type": "exec",
		"body": map[string]any{"id": 42, "op": "read_file", "path": e.Arg},
	})

	compact := e.Encode()
	packed := Pack(compact)

	t.Logf("json=%dB compact=%dB packed=%dB", len(jsonForm), len(compact), len(packed))
	if len(compact) >= len(jsonForm) {
		t.Fatalf("compact (%d) not smaller than json (%d)", len(compact), len(jsonForm))
	}
	// A repetitive, larger result should actually benefit from compression.
	big := Result{ID: 42, OK: true, Data: bytes.Repeat([]byte("ok "), 100)}.Encode()
	if len(Pack(big)) >= len(big) {
		t.Fatalf("expected compression to shrink repetitive payload: %d -> %d", len(big), len(Pack(big)))
	}
}

func TestDecodeTruncated(t *testing.T) {
	if _, err := DecodeExec([]byte{OpExec, 0x80}); err == nil {
		t.Fatal("expected truncated error on short varint")
	}
	if _, err := Unpack(nil); err == nil {
		t.Fatal("expected error unpacking empty")
	}
}
