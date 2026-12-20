package rdpbridge

import (
	"math/rand"
	"strings"
	"testing"
)

func roundTrip(t *testing.T, e Exec) (wire int) {
	t.Helper()
	msg := e.Encode()
	got, err := DecodeExec(msg)
	if err != nil {
		t.Fatalf("decode %+v: %v", e, err)
	}
	if got.ID != e.ID || got.Op != e.Op || !(got.Arg == e.Arg || sameArg(e.Op, got.Arg, e.Arg)) {
		t.Fatalf("round trip changed the command:\n sent %+v\n got  %+v", e, got)
	}
	return len(Pack(msg))
}

// Every command the host sends comes back the same, and the known ones are small.
func TestCompactExecRoundTripAndSize(t *testing.T) {
	cases := []struct {
		name string
		e    Exec
		max  int // largest packed size we accept
	}{
		{"click", Exec{ID: 7, Op: ExecAppAct, Arg: `{"app":"teams","action":"click","name":"Chat","type":"Button","nth":0,"value":""}`}, 20},
		{"click key order", Exec{ID: 7, Op: ExecAppAct, Arg: `{"action":"click","app":"teams","name":"Calendar","nth":1,"type":"Button","value":""}`}, 24},
		{"type text", Exec{ID: 9, Op: ExecAppAct, Arg: `{"app":"slack","action":"text","name":"","type":"","nth":0,"value":"hello there"}`}, 30},
		{"teams status", Exec{ID: 1, Op: ExecTeams, Arg: `{"args":["status"]}`}, 8},
		{"teams read", Exec{ID: 2, Op: ExecTeams, Arg: `{"args":["read","-limit","5"]}`}, 14},
		{"teams search", Exec{ID: 3, Op: ExecTeams, Arg: `{"args":["search","-query","the","-limit","5"]}`}, 22},
		{"teams scroll", Exec{ID: 4, Op: ExecTeams, Arg: `{"args":["scroll","-direction","up","-steps","1"]}`}, 24},
		{"snapshot", Exec{ID: 5, Op: ExecAppSnapshot, Arg: "slack 60"}, 10},
		{"snapshot no max", Exec{ID: 5, Op: ExecAppSnapshot, Arg: "onenote"}, 8},
		{"ping", Exec{ID: 6, Op: ExecLinkPing}, 6},
	}
	for _, c := range cases {
		n := roundTrip(t, c.e)
		old := len(Pack(Exec{ID: c.e.ID, Op: c.e.Op, Arg: c.e.Arg}.encodePlain()))
		t.Logf("%-16s %3d bytes (was %3d)", c.name, n, old)
		if n > c.max {
			t.Errorf("%s: %d bytes, want at most %d", c.name, n, c.max)
		}
	}
}

// Commands outside the tables still work, just without the short form.
func TestCompactExecFallsBack(t *testing.T) {
	cases := []Exec{
		{ID: 1, Op: ExecAppAct, Arg: `{"app":"newapp","action":"flip","name":"x","type":"Weird","nth":2,"value":"v"}`}, // unknown names: escaped, still exact
		{ID: 2, Op: ExecAppAct, Arg: `{"app":"teams","action":"click","extra":1}`},                                  // unknown field: plain JSON
		{ID: 3, Op: ExecAppAct, Arg: `not json`},
		{ID: 4, Op: ExecTeams, Arg: `{"args":["read","-limit"]}`},                // flag without a value
		{ID: 5, Op: ExecTeams, Arg: `{"args":["read","--limit","5"]}`},           // double dash
		{ID: 6, Op: ExecAppSnapshot, Arg: "teams notanumber"},
		{ID: 7, Op: ExecReadFile, Arg: `C:\Users\x\file.txt`},
		{ID: 8, Op: ExecAppAct, Arg: `{"app":"teams","action":"click","name":"Zürich 日本語 \"quoted\"","type":"Button","nth":0,"value":""}`},
	}
	for _, e := range cases {
		roundTrip(t, e)
	}
}

// The old plain form still decodes, so a message from a build without the
// compact form is not misread.
func TestPlainExecStillDecodes(t *testing.T) {
	e := Exec{ID: 11, Op: ExecAppAct, Arg: `{"app":"teams"}`}
	got, err := DecodeExec(e.encodePlain())
	if err != nil || got != e {
		t.Fatalf("plain exec = %+v, %v", got, err)
	}
}

// Garbage after the compact flag is an error, never a panic or a wrong command.
func TestCompactExecRejectsGarbage(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	for i := 0; i < 5000; i++ {
		n := rng.Intn(24)
		body := make([]byte, n)
		rng.Read(body)
		op := []uint8{ExecAppAct, ExecTeams, ExecAppSnapshot, ExecLinkPing, 0x55}[rng.Intn(5)]
		msg := append([]byte{OpExec, 1, op | execCompact}, body...)
		if e, err := DecodeExec(msg); err == nil && strings.TrimSpace(e.Arg) == "" && op != ExecLinkPing && op != 0x55 {
			t.Fatalf("empty command accepted from garbage %x", msg)
		}
	}
}

// encodePlain is the original, uncompressed-args form, for comparing sizes.
func (m Exec) encodePlain() []byte {
	b := []byte{OpExec}
	b = append(b, byte(m.ID)) // test ids are small
	b = append(b, m.Op)
	return appendStr(b, m.Arg)
}
