package shellx

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The host side of the columnar reply: parse it, put back what the helper left
// out to save bytes (the year of shortened times), and print a table, CSV or text.

// View is a parsed shell reply.
type View struct {
	IsText bool
	Text   string
	Cols   []string
	Rows   [][]string // cells already as display text
	N      int        // rows (or lines) in the whole result
	Same   int        // changed mode: rows that did not change and were left out
	More   bool       // the helper left some out
	MS     int64      // how long the helper took
	Job    int        // the helper keeps the whole result as this job
	State  string     // with no rows: the job is still going (wait, run)
}

var shortTimeRe = regexp.MustCompile(`^\d{2}-\d{2}T\d{2}:\d{2}:\d{2}$`)

// ParseReply reads a reply document from the helper.
func ParseReply(data []byte) (*View, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var m struct {
		Job   int      `json:"job"`
		State string   `json:"state"`
		Text  *string  `json:"text"`
		Cols  []string `json:"cols"`
		Rows  [][]any  `json:"rows"`
		N     int      `json:"n"`
		More  bool     `json:"more"`
		Same  int      `json:"same"`
		Y     int      `json:"y"`
		TZ    string   `json:"tz"`
		MS    int64    `json:"ms"`
	}
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("the helper's reply is not a shell reply: %v", err)
	}
	v := &View{N: m.N, More: m.More, MS: m.MS, Job: m.Job, Same: m.Same}
	if m.Job > 0 && m.State != "" && m.Text == nil && m.Cols == nil {
		v.State = m.State
		return v, nil
	}
	if m.Text != nil {
		v.IsText, v.Text = true, *m.Text
		return v, nil
	}
	if m.Cols == nil {
		return nil, errors.New("the helper's reply has neither text nor columns")
	}
	v.Cols = m.Cols
	for _, row := range m.Rows {
		cells := make([]string, len(m.Cols))
		for i := range cells {
			if i >= len(row) {
				break
			}
			cells[i] = cellText(row[i])
			if m.Y > 0 && shortTimeRe.MatchString(cells[i]) {
				cells[i] = fmt.Sprintf("%04d-%s%s", m.Y, cells[i], m.TZ)
			}
		}
		v.Rows = append(v.Rows, cells)
	}
	return v, nil
}

func cellText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	}
	return fmt.Sprint(v)
}

// WriteTable prints an aligned text table (or the text of a text reply).
func (v *View) WriteTable(w io.Writer) error {
	if v.State != "" {
		_, err := fmt.Fprintf(w, "job %d is %s on the helper\n", v.Job, v.State)
		return err
	}
	if v.IsText {
		_, err := fmt.Fprintln(w, v.Text)
		return err
	}
	if len(v.Cols) == 0 {
		_, err := fmt.Fprintln(w, "(no rows)")
		return err
	}
	width := make([]int, len(v.Cols))
	oneLine := func(s string) string {
		return strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace(s)
	}
	for i, c := range v.Cols {
		width[i] = utf8.RuneCountInString(c)
	}
	for _, r := range v.Rows {
		for i, c := range r {
			r[i] = oneLine(c)
			if n := utf8.RuneCountInString(r[i]); n > width[i] {
				width[i] = n
			}
		}
	}
	line := func(cells []string) error {
		var b strings.Builder
		for i, c := range cells {
			b.WriteString(c)
			if i < len(cells)-1 {
				b.WriteString(strings.Repeat(" ", width[i]-utf8.RuneCountInString(c)+2))
			}
		}
		_, err := fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
		return err
	}
	if err := line(v.Cols); err != nil {
		return err
	}
	rule := make([]string, len(v.Cols))
	for i := range rule {
		rule[i] = strings.Repeat("-", width[i])
	}
	if err := line(rule); err != nil {
		return err
	}
	if len(v.Rows) == 0 {
		_, err := fmt.Fprintln(w, "(no rows)")
		return err
	}
	for _, r := range v.Rows {
		if err := line(r); err != nil {
			return err
		}
	}
	return nil
}

// WriteCSV prints the result as CSV (text replies are one line per row).
func (v *View) WriteCSV(w io.Writer) error {
	cw := csv.NewWriter(w)
	if v.IsText {
		for _, l := range strings.Split(v.Text, "\n") {
			if err := cw.Write([]string{l}); err != nil {
				return err
			}
		}
		cw.Flush()
		return cw.Error()
	}
	if err := cw.Write(v.Cols); err != nil {
		return err
	}
	for _, r := range v.Rows {
		if err := cw.Write(r); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// Summary is the one line printed after the result (on stderr): what was left
// out, and how to get it.
func (v *View) Summary() string {
	took := ""
	if v.MS > 0 {
		took = fmt.Sprintf(", %.1fs on the helper", float64(v.MS)/1000)
	}
	job := ""
	if v.Job > 0 {
		job = fmt.Sprintf(" [job %d]", v.Job)
	}
	switch {
	case v.State != "":
		return fmt.Sprintf("-- job %d is %s: wait for it with  goui remote job get %d -wait 90  (job list, job cancel %d)", v.Job, v.State, v.Job, v.Job)
	case v.More && v.Job > 0 && !v.IsText:
		return fmt.Sprintf("-- %d of %d rows%s: the rest is kept on the helper; read it with  goui remote job get %d -from %d  (also -where col=val|col~text|col>n, -sort col, -cols, -sum col)%s", len(v.Rows), v.N, job, v.Job, len(v.Rows), took)
	case v.IsText && v.More && v.Job > 0:
		return fmt.Sprintf("-- output cut: %d lines in all%s: goui remote job get %d -from <line> shows more%s", v.N, job, v.Job, took)
	case v.IsText && v.More:
		return fmt.Sprintf("-- output cut: %d lines in all (raise -max-bytes, or have the script select less)%s", v.N, took)
	case v.IsText:
		return strings.TrimPrefix(took, ", ")
	case v.More:
		return fmt.Sprintf("-- %d of %d rows (more were left out: raise -max-rows / -max-bytes, pick -cols, or filter with --query)%s", len(v.Rows), v.N, took)
	}
	if v.Same > 0 {
		return fmt.Sprintf("-- %d changed or new rows, %d unchanged%s%s", len(v.Rows), v.Same, job, took)
	}
	return fmt.Sprintf("-- %d rows%s%s", len(v.Rows), job, took)
}
