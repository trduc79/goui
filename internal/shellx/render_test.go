package shellx

import (
	"bytes"
	"strings"
	"testing"
)

func TestRenderTable(t *testing.T) {
	reply := `{"cols":["pipeline","status","start","s","run"],"rows":[["ingest_daily","Failed","12-19T03:12:44",184,"#a1b2c3d4"],["load","Succeeded","12-19T04:00:01",1290,null]],"n":2,"y":2026,"tz":"Z","ms":2140}`
	v, err := ParseReply([]byte(reply))
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := v.WriteTable(&b); err != nil {
		t.Fatal(err)
	}
	want := "pipeline      status     start                 s     run\n" +
		"------------  ---------  --------------------  ----  ---------\n" +
		"ingest_daily  Failed     2026-12-19T03:12:44Z  184   #a1b2c3d4\n" +
		"load          Succeeded  2026-12-19T04:00:01Z  1290\n"
	if b.String() != want {
		t.Errorf("table:\n%s\nwant:\n%s", b.String(), want)
	}
	if got := v.Summary(); got != "-- 2 rows, 2.1s on the helper" {
		t.Errorf("summary = %q", got)
	}
}

func TestRenderCSVAndText(t *testing.T) {
	v, err := ParseReply([]byte(`{"cols":["a","b"],"rows":[["x, y","say \"hi\""],["1",true]],"n":2}`))
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := v.WriteCSV(&b); err != nil {
		t.Fatal(err)
	}
	if b.String() != "a,b\n\"x, y\",\"say \"\"hi\"\"\"\n1,true\n" {
		t.Errorf("csv = %q", b.String())
	}
	tv, err := ParseReply([]byte(`{"text":"line one\nline two","n":2}`))
	if err != nil {
		t.Fatal(err)
	}
	b.Reset()
	_ = tv.WriteTable(&b)
	if b.String() != "line one\nline two\n" {
		t.Errorf("text = %q", b.String())
	}
}

func TestRenderMoreAndEmpty(t *testing.T) {
	v, _ := ParseReply([]byte(`{"cols":["a"],"rows":[["1"],["2"]],"n":50,"more":true,"ms":900}`))
	if s := v.Summary(); !strings.Contains(s, "2 of 50 rows") || !strings.Contains(s, "-max-rows") {
		t.Errorf("summary = %q", s)
	}
	empty, _ := ParseReply([]byte(`{"cols":[],"rows":[],"n":0}`))
	var b bytes.Buffer
	_ = empty.WriteTable(&b)
	if b.String() != "(no rows)\n" {
		t.Errorf("empty = %q", b.String())
	}
	cut, _ := ParseReply([]byte(`{"text":"x","n":900,"more":true}`))
	if s := cut.Summary(); !strings.Contains(s, "900 lines") {
		t.Errorf("text summary = %q", s)
	}
}

func TestRenderMultilineCellsStayOnOneLine(t *testing.T) {
	v, _ := ParseReply([]byte(`{"cols":["m"],"rows":[["a\nb\tc"]],"n":1}`))
	var b bytes.Buffer
	_ = v.WriteTable(&b)
	if strings.Count(b.String(), "\n") != 3 || !strings.Contains(b.String(), "a b c") {
		t.Errorf("table = %q", b.String())
	}
}

func TestParseReplyRejectsOtherDocuments(t *testing.T) {
	for _, bad := range []string{`{}`, `[1]`, `pong`, `{"rows":[]}`} {
		if _, err := ParseReply([]byte(bad)); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// What the helper builds, the host must be able to print: a round trip through the
// real shaping code.
func TestHelperReplyRendersOnTheHost(t *testing.T) {
	store := newCtxStore("")
	tb := mustTable(t, `[{"pipelineName":"p","runStart":"2026-12-19T03:12:44Z","durationInMs":184200,"runId":"A1B2C3D4-0000-1111-2222-333344445555"}]`)
	rep, err := buildTableReply(tb, shapeCfg{ids: store})
	if err != nil {
		t.Fatal(err)
	}
	v, err := ParseReply([]byte(replyJSON(t, rep)))
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	_ = v.WriteTable(&b)
	out := b.String()
	for _, want := range []string{"2026-12-19T03:12:44Z", "184", "#a1b2c3d4", "pipelineName"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}
