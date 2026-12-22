package shellx

import (
	"bufio"
	"encoding/csv"
	"io"
	"strings"
	"testing"
)

// csvRecord (with recordReader) must split records exactly as encoding/csv
// does, only with a per-record cap.
func TestCSVRecordSplits(t *testing.T) {
	inputs := []string{
		"a,b\n1,2\n",
		"a,b\r\n1,2\r\n",
		"\"x\r\ny\",2\n3,4\n",        // a field over two lines, CRLF
		"\"x\ny\",2\n",               // and LF
		"\"he said \"\"hi\"\"\",2\n", // doubled quotes
		"\"a\nb\",\"c\nd\"\n",
		"a,b",         // no trailing newline
		"\n\n\na,b\n", // blank lines
		"\"unterminated\n",
		"",
	}
	for _, in := range inputs {
		want, got := csvRecords(t, csv.NewReader(strings.NewReader(in))), csvRecords(t, csv.NewReader(&recordReader{br: bufio.NewReader(strings.NewReader(in)), max: 1 << 20}))
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func csvRecords(t *testing.T, cr *csv.Reader) []string {
	t.Helper()
	cr.FieldsPerRecord = -1
	var out []string
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			return out
		}
		if err != nil {
			return append(out, "ERR")
		}
		out = append(out, strings.Join(rec, "\x00"))
	}
}

// A record over the cap is refused, and the cap counts one record at a time.
func TestCSVRecordCap(t *testing.T) {
	in := "small,record\n" + strings.Repeat("x", 100) + ",b\n"
	got := csvRecords(t, csv.NewReader(&recordReader{br: bufio.NewReader(strings.NewReader(in)), max: 50}))
	if len(got) != 2 || got[1] != "ERR" {
		t.Errorf("a big record was accepted: %q", got)
	}
	got = csvRecords(t, csv.NewReader(&recordReader{br: bufio.NewReader(strings.NewReader(in)), max: 200}))
	if len(got) != 2 {
		t.Errorf("two small records: %q", got)
	}
}
