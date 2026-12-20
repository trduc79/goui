package shellx

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Everything the helper sends back is a small columnar document, because the
// screen link carries a few hundred bytes a second:
//
//	{"cols":["pipeline","status","start","s","run"],
//	 "rows":[["ingest_daily","Failed","12-19T03:12:44",184,"#a1b2c3d4"]],
//	 "n":50,"more":true,"y":2026,"tz":"Z","ms":2140}
//
// Column names appear once. Times, ids and long text are shortened (unless the
// caller asks for raw), and rows are added only while they fit the byte budget:
// "n" is how many rows there were, "more" says some were left out.

// Table is a result before it is shaped: named columns, one slice per row. A cell
// is a string, a json.Number, a bool or nil.
type Table struct {
	Cols []string
	Rows [][]any
}

// tableReply is the wire form of a table.
type tableReply struct {
	Job  int      `json:"job,omitempty"` // the job that holds the whole result
	Cols []string `json:"cols"`
	Rows [][]any  `json:"rows"`
	N    int      `json:"n"`
	More bool     `json:"more,omitempty"`
	Y    int      `json:"y,omitempty"`  // the year of every shortened time
	TZ   string   `json:"tz,omitempty"` // "Z" when shortened times were UTC
	MS   int64    `json:"ms,omitempty"`
	Same int      `json:"same,omitempty"` // changed mode: rows left out because they did not change
}

// textReply is the wire form of plain text output.
type textReply struct {
	Job  int    `json:"job,omitempty"` // the job that holds the whole result
	Text string `json:"text"`
	N    int    `json:"n"` // lines in the whole output
	More bool   `json:"more,omitempty"`
	MS   int64  `json:"ms,omitempty"`
}

// shapeCfg is what one reply is shaped with.
type shapeCfg struct {
	Raw      bool
	FullIDs  bool
	Cols     []string
	Cell     int
	MaxBytes int
	MaxRows  int
	Redact   bool
	ids      *ctxStore // short ids are registered here; nil keeps ids whole
}

const (
	defaultCell  = 160
	hardMaxBytes = 256 << 10
	hardMaxRows  = 5000
)

// ---- ordered JSON ----

// obj is a JSON object that remembers the order of its keys: the columns of a
// result are in the order the command (or a JMESPath projection) listed them.
type obj struct {
	keys []string
	vals map[string]any
}

func decodeOrdered(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := readValue(dec, 0)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("extra data after the JSON value")
	}
	return v, nil
}

func readValue(dec *json.Decoder, depth int) (any, error) {
	if depth > 64 {
		return nil, errors.New("JSON nested too deeply")
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return tok, nil // string, json.Number, bool or nil
	}
	switch d {
	case '{':
		o := &obj{vals: map[string]any{}}
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, _ := kt.(string)
			v, err := readValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			if _, dup := o.vals[key]; !dup {
				o.keys = append(o.keys, key)
			}
			o.vals[key] = v
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		return o, nil
	case '[':
		arr := []any{}
		for dec.More() {
			v, err := readValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		return arr, nil
	}
	return nil, fmt.Errorf("unexpected %v", d)
}

// marshalNoEscape is json.Marshal without HTML escaping, so "<" and "&" stay one
// byte each on the wire.
func marshalNoEscape(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

// compactJSON renders a nested value as one line of JSON text, for a cell.
func compactJSON(v any) string {
	var b strings.Builder
	var w func(v any)
	w = func(v any) {
		switch x := v.(type) {
		case *obj:
			b.WriteByte('{')
			for i, k := range x.keys {
				if i > 0 {
					b.WriteByte(',')
				}
				kb, _ := marshalNoEscape(k)
				b.Write(kb)
				b.WriteByte(':')
				w(x.vals[k])
			}
			b.WriteByte('}')
		case []any:
			b.WriteByte('[')
			for i, e := range x {
				if i > 0 {
					b.WriteByte(',')
				}
				w(e)
			}
			b.WriteByte(']')
		default:
			sb, _ := marshalNoEscape(x)
			b.Write(sb)
		}
	}
	w(v)
	return b.String()
}

func cellOf(v any) any {
	switch x := v.(type) {
	case *obj, []any:
		return compactJSON(x)
	default:
		return x
	}
}

// ---- tables from command output ----

// tableFromJSON makes a table from the JSON a command printed: an array of
// objects is the usual case (one column per key, in order of first appearance); a
// single object becomes key/value rows; an array of plain values has one column.
func tableFromJSON(data []byte) (*Table, error) {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return &Table{Cols: []string{}, Rows: [][]any{}}, nil
	}
	v, err := decodeOrdered(data)
	if err != nil {
		return nil, fmt.Errorf("the output is not JSON: %v", err)
	}
	// Azure list-by-query calls answer {"value":[...],"continuationToken":null}.
	if o, ok := v.(*obj); ok {
		if arr, ok := o.vals["value"].([]any); ok && len(o.keys) <= 2 {
			onlyKnown := true
			for _, k := range o.keys {
				if k != "value" && k != "continuationToken" && k != "nextLink" {
					onlyKnown = false
				}
			}
			if onlyKnown {
				v = arr
			}
		}
	}
	switch x := v.(type) {
	case []any:
		t := &Table{Cols: []string{}, Rows: [][]any{}}
		index := map[string]int{}
		allObjects := len(x) > 0
		for _, e := range x {
			if _, ok := e.(*obj); !ok {
				allObjects = false
				break
			}
		}
		if !allObjects {
			t.Cols = []string{"value"}
			for _, e := range x {
				t.Rows = append(t.Rows, []any{cellOf(e)})
			}
			if len(x) == 0 {
				t.Cols = []string{}
			}
			return t, nil
		}
		for _, e := range x {
			for _, k := range e.(*obj).keys {
				if _, ok := index[k]; !ok {
					index[k] = len(t.Cols)
					t.Cols = append(t.Cols, k)
				}
			}
		}
		for _, e := range x {
			o := e.(*obj)
			row := make([]any, len(t.Cols))
			for k, i := range index {
				if val, ok := o.vals[k]; ok {
					row[i] = cellOf(val)
				}
			}
			t.Rows = append(t.Rows, row)
		}
		return t, nil
	case *obj:
		t := &Table{Cols: []string{"key", "value"}, Rows: [][]any{}}
		for _, k := range x.keys {
			t.Rows = append(t.Rows, []any{k, cellOf(x.vals[k])})
		}
		return t, nil
	default:
		return &Table{Cols: []string{"value"}, Rows: [][]any{{cellOf(x)}}}, nil
	}
}

// tableFromCSV makes a table from ConvertTo-Csv output.
func tableFromCSV(data []byte) (*Table, error) {
	data = bytes.TrimPrefix(bytes.TrimSpace(data), []byte("\xef\xbb\xbf"))
	if len(data) == 0 {
		return &Table{Cols: []string{}, Rows: [][]any{}}, nil
	}
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	recs, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("the output is not CSV: %v", err)
	}
	t := &Table{Cols: recs[0], Rows: [][]any{}}
	for _, rec := range recs[1:] {
		row := make([]any, len(t.Cols))
		for i := range row {
			if i < len(rec) {
				row[i] = rec[i]
			}
		}
		t.Rows = append(t.Rows, row)
	}
	return t, nil
}

// project keeps the named columns, in the order given. Names match without regard
// to case.
func (t *Table) project(want []string) error {
	if len(want) == 0 {
		return nil
	}
	idx := make([]int, 0, len(want))
	for _, w := range want {
		found := -1
		for i, c := range t.Cols {
			if c == w {
				found = i
				break
			}
			if found < 0 && strings.EqualFold(c, w) {
				found = i
			}
		}
		if found < 0 {
			have := t.Cols
			if len(have) > 20 {
				have = append(append([]string(nil), have[:20]...), "...")
			}
			return fmt.Errorf("no column %q (have: %s)", w, strings.Join(have, ", "))
		}
		idx = append(idx, found)
	}
	cols := make([]string, len(idx))
	for i, k := range idx {
		cols[i] = t.Cols[k]
	}
	rows := make([][]any, len(t.Rows))
	for r, row := range t.Rows {
		nr := make([]any, len(idx))
		for i, k := range idx {
			nr[i] = row[k]
		}
		rows[r] = nr
	}
	t.Cols, t.Rows = cols, rows
	return nil
}

// ---- shortening ----

var (
	timeRe = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})T(\d{2}:\d{2}:\d{2})(?:\.\d+)?(Z|[+-]\d{2}:?\d{2})?$`)
	guidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// shortenTimes rewrites ISO times as MM-DDTHH:MM:SS when every time in the result
// is UTC and in the same year, and returns that year and whether any had a "Z".
// A result that does not qualify is left alone.
func (t *Table) shortenTimes() (year int, tz string) {
	type hit struct{ r, c int }
	var hits []hit
	year = -1
	sawZ := false
	for r, row := range t.Rows {
		for c, v := range row {
			s, ok := v.(string)
			if !ok || len(s) < 19 || len(s) > 40 {
				continue
			}
			m := timeRe.FindStringSubmatch(s)
			if m == nil {
				continue
			}
			switch m[5] {
			case "", "Z":
				if m[5] == "Z" {
					sawZ = true
				}
			case "+00:00", "+0000", "-00:00", "-0000":
			default:
				return 0, "" // another time zone: show times as they are
			}
			y, _ := strconv.Atoi(m[1])
			if year >= 0 && y != year {
				return 0, ""
			}
			year = y
			hits = append(hits, hit{r, c})
		}
	}
	if len(hits) == 0 {
		return 0, ""
	}
	for _, h := range hits {
		m := timeRe.FindStringSubmatch(t.Rows[h.r][h.c].(string))
		t.Rows[h.r][h.c] = m[2] + "-" + m[3] + "T" + m[4]
	}
	if sawZ {
		tz = "Z"
	}
	return year, tz
}

// shortenCells shortens whole-cell GUIDs (to #8 hex, registered with ids so the
// host can use them later), ARM resource ids (to their last segment), and long or
// multi-line text. It also turns a durationInMs column into seconds.
func (t *Table) shortenCells(c shapeCfg) {
	cell := c.Cell
	if cell <= 0 {
		cell = defaultCell
	}
	for i, name := range t.Cols {
		if !strings.EqualFold(name, "durationInMs") || t.hasCol("s") {
			continue
		}
		t.Cols[i] = "s"
		for _, row := range t.Rows {
			row[i] = msToSeconds(row[i])
		}
	}
	for _, row := range t.Rows {
		for i, v := range row {
			s, ok := v.(string)
			if !ok {
				continue
			}
			switch {
			case guidRe.MatchString(s):
				if !c.FullIDs && c.ids != nil {
					s = c.ids.Short(s)
				}
			case strings.HasPrefix(s, "/subscriptions/") && strings.Contains(s, "/providers/"):
				s = s[strings.LastIndexByte(s, '/')+1:]
			}
			if strings.ContainsAny(s, "\r\n\t") {
				s = strings.Join(strings.Fields(s), " ")
			}
			if utf8.RuneCountInString(s) > cell {
				s = string([]rune(s)[:cell-1]) + "…"
			}
			row[i] = s
		}
	}
}

func (t *Table) hasCol(name string) bool {
	for _, c := range t.Cols {
		if c == name {
			return true
		}
	}
	return false
}

func msToSeconds(v any) any {
	var f float64
	switch x := v.(type) {
	case json.Number:
		f, _ = x.Float64()
	case string:
		var err error
		if f, err = strconv.ParseFloat(x, 64); err != nil {
			return v
		}
	default:
		return v
	}
	return int64(math.Round(f / 1000))
}

// ---- the reply ----

// buildTableReply projects, redacts, shortens and budgets a table.
func buildTableReply(t *Table, c shapeCfg) (tableReply, error) {
	if err := t.project(c.Cols); err != nil {
		return tableReply{}, err
	}
	if c.Redact {
		for _, row := range t.Rows {
			for i, v := range row {
				row[i] = redactCell(v)
			}
		}
	}
	rep := tableReply{N: len(t.Rows)}
	if !c.Raw {
		rep.Y, rep.TZ = t.shortenTimes()
		t.shortenCells(c) // may rename a column (durationInMs -> s)
	}
	rep.Cols = t.Cols
	maxBytes, maxRows := clampBudget(c.MaxBytes, hardMaxBytes), clampBudget(c.MaxRows, hardMaxRows)
	colsJSON, _ := marshalNoEscape(t.Cols)
	size := len(colsJSON) + 64
	rep.Rows = make([][]any, 0, min(len(t.Rows), maxRows))
	for i, row := range t.Rows {
		rb, err := marshalNoEscape(row)
		if err != nil {
			return tableReply{}, err
		}
		if i > 0 && (i >= maxRows || size+len(rb)+1 > maxBytes) {
			rep.More = true
			break
		}
		size += len(rb) + 1
		rep.Rows = append(rep.Rows, row)
	}
	return rep, nil
}

func clampBudget(v, hard int) int {
	if v <= 0 || v > hard {
		return hard
	}
	return v
}

var (
	ansiRe     = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]")
	clixmlRe   = regexp.MustCompile(`(?m)^#< CLIXML\r?\n`)
	blankRunRe = regexp.MustCompile(`\n{3,}`)
)

// cleanText normalises console text: no ANSI colour, LF line ends, no trailing
// spaces, one blank line at most between paragraphs.
func cleanText(s string) string {
	s = strings.TrimPrefix(s, "\ufeff")
	s = clixmlRe.ReplaceAllString(s, "")
	s = ansiRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	return strings.TrimSpace(blankRunRe.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}

// buildTextReply budgets plain text: whole lines while they fit.
func buildTextReply(s string, c shapeCfg) textReply {
	s = cleanText(s)
	if c.Redact {
		s = Redact(s)
	}
	lines := strings.Split(s, "\n")
	rep := textReply{N: len(lines)}
	if s == "" {
		rep.N = 0
	}
	maxBytes := clampBudget(c.MaxBytes, hardMaxBytes)
	size := 0
	var b strings.Builder
	for i, l := range lines {
		if size+len(l)+1 > maxBytes {
			if i == 0 { // one huge line: cut it
				l = cutRunes(l, maxBytes)
				b.WriteString(l)
			}
			rep.More = true
			break
		}
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(l)
		size += len(l) + 1
	}
	rep.Text = b.String()
	return rep
}

// cutRunes cuts s to at most n bytes without splitting a character.
func cutRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
