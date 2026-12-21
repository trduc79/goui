package shellx

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"goui/internal/shellreq"
)

// The disk form of a ps script (Opts.To = "disk"): the output is streamed into
// the cutter as PowerShell prints it, instead of being captured and cut after.
//   - as=table: ConvertTo-Csv writes the header and one record per object, so
//     each record is a row (the values are text, as in a CSV reply). -cols and
//     -fmt (csv or jsonl) apply as they would to a reply.
//   - as=text: the formatted text, line by line (Out-String -Stream).
//   - as=json: not streamed; the objects are captured and exported as a table.
// The script runs with the same prelude, parameters, CLM setting and limits.
//
// The generated script ends with a random end marker. If it is missing (the
// script threw, the process died, or the script called exit), the feed fails and
// the transfer is marked failed, so a partial result never looks complete.

// errPSStreamEnded is returned by the feed when the script stopped without its
// end marker.
var errPSStreamEnded = errors.New("the script output ended before its end marker (it failed or called exit)")

// buildPSStream wraps the script for the streaming form. The marker is printed
// after everything else, on its own line.
func buildPSStream(script, as, marker string, clm bool) string {
	var b strings.Builder
	b.WriteString(psPrelude)
	if clm {
		b.WriteString("$ExecutionContext.SessionState.LanguageMode='ConstrainedLanguage'\r\n")
	}
	if as == shellreq.AsText {
		b.WriteString("& {\r\n" + script + "\r\n} | Out-String -Stream -Width 240\r\n")
	} else {
		// No @(): it would collect the whole result before the first line reaches
		// the cutter.
		b.WriteString("& {\r\n" + script + "\r\n} | ConvertTo-Csv -NoTypeInformation\r\n")
	}
	b.WriteString("[Console]::Out.WriteLine('" + marker + "')\r\n")
	return b.String()
}

func newMarker() string {
	var r [8]byte
	if _, err := rand.Read(r[:]); err != nil {
		return fmt.Sprintf("#goui-end-%d", time.Now().UnixNano())
	}
	return "#goui-end-" + hex.EncodeToString(r[:])
}

// psToDisk streams the script's output into the disk path and returns the small
// one-row reply about the transfer.
func (s *Service) psToDisk(ctx context.Context, req shellreq.PSReq, as, exe string, env []string, ent *auditEntry, t0 time.Time) ([]byte, error) {
	if s.export == nil {
		return nil, errors.New("ps: the disk path is off on this helper (start it with -disk; see docs/disk.md)")
	}
	switch {
	case as == shellreq.AsText && req.Fmt != "" && req.Fmt != "text":
		return nil, fmt.Errorf("ps: text output to the disk is text; -fmt %q does not apply", req.Fmt)
	case as != shellreq.AsText && req.Fmt != "" && req.Fmt != "csv" && req.Fmt != "jsonl":
		return nil, fmt.Errorf("ps: -fmt for a table sent to the disk is csv or jsonl, not %q", req.Fmt)
	}
	marker := newMarker()
	content := buildPSStream(req.Script, as, marker, s.cfg.PSCLM)
	dir := s.tmpDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, "ps-*.ps1")
	if err != nil {
		return nil, err
	}
	path := f.Name()
	defer os.Remove(path)
	_, werr := f.WriteString("\ufeff" + content)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return nil, werr
	}
	var rep ExportReply
	var expErr error
	res, err := runProcStream(ctx, procSpec{
		Exe: exe, Env: env, Scrub: scrubEnv, Dir: dir, MaxStderr: 8 << 10,
		Args: []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-OutputFormat", "Text", "-File", path},
	}, func(r io.Reader) error { return s.feedPS(ctx, r, req, as, marker, &rep, &expErr) })
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("ps did not finish: %w", ctx.Err())
		}
		if errors.Is(err, errPSStreamEnded) && strings.TrimSpace(res.Stderr) != "" {
			return nil, fmt.Errorf("ps failed: %s", psErrorText(res))
		}
		return nil, fmt.Errorf("ps: %w", err)
	}
	if res.Exit != 0 {
		if expErr == nil {
			// The output ended at its marker, so the transfer was already
			// started; say so instead of a plain failure a caller would retry.
			return nil, fmt.Errorf("ps failed (exit %d) after its output was complete; the transfer was started: %s", res.Exit, psErrorText(res))
		}
		return nil, fmt.Errorf("ps failed (exit %d): %s", res.Exit, psErrorText(res))
	}
	if expErr != nil {
		return nil, fmt.Errorf("ps export: %w", expErr)
	}
	return s.diskReply(rep, req.Opts, ent, t0)
}

// feedPS reads the streamed output and hands it to the cutter: CSV records as
// rows, plain lines as text, up to the end marker.
func (s *Service) feedPS(ctx context.Context, r io.Reader, req shellreq.PSReq, as, marker string, rep *ExportReply, expErr *error) error {
	br := bufio.NewReaderSize(r, 256<<10)
	redact := s.diskRedact(s.cfg.Redact)
	if as == shellreq.AsText {
		first := true
		*rep, *expErr = s.export(ExportRequest{
			Job: jobIDOf(ctx), Family: "ps", Format: "text", Redact: redact,
			Feed: func(_ func([]any) error, line func(string) error) error {
				for {
					l, err := readLine(br)
					if err == io.EOF {
						return errPSStreamEnded
					}
					if err != nil {
						return err
					}
					if first {
						l, first = strings.TrimPrefix(l, "\ufeff"), false
					}
					if l == marker {
						return nil
					}
					if redact {
						l = Redact(l)
					}
					if err := line(l); err != nil {
						return err
					}
				}
			},
		})
		return *expErr
	}

	cr := csv.NewReader(&recordReader{br: br, max: 32 << 20})
	cr.FieldsPerRecord = -1
	header, herr := cr.Read()
	if herr == io.EOF {
		// No header and no marker: the script died before printing anything.
		return errPSStreamEnded
	}
	if herr != nil {
		return herr
	}
	if len(header) > 0 {
		header[0] = strings.TrimPrefix(header[0], "\ufeff")
	}
	empty := len(header) == 1 && header[0] == marker
	var project []int
	if empty {
		if len(req.Cols) > 0 {
			return fmt.Errorf("no column %q: the script printed nothing", req.Cols[0])
		}
		header = nil
	} else if len(req.Cols) > 0 {
		project = make([]int, len(req.Cols))
		cols := make([]string, len(req.Cols))
		for i, name := range req.Cols {
			project[i] = -1
			// Column names match like a reply's: case-insensitively, and the
			// table's spelling is what is kept.
			for j, h := range header {
				if strings.EqualFold(h, name) {
					project[i], cols[i] = j, h
					break
				}
			}
			if project[i] < 0 {
				return fmt.Errorf("no column %q (it has %s)", name, shorten(strings.Join(header, ", "), 120))
			}
		}
		header = cols
	}
	format := "csv"
	if req.Fmt == "jsonl" {
		format = "jsonl"
	}
	*rep, *expErr = s.export(ExportRequest{
		Job: jobIDOf(ctx), Family: "ps", Format: format, Cols: header, Redact: redact,
		Feed: func(row func([]any) error, _ func(string) error) error {
			if empty {
				return nil // the script printed nothing
			}
			for {
				rec, err := cr.Read()
				if err == io.EOF {
					return errPSStreamEnded
				}
				if err != nil {
					return err
				}
				if len(rec) == 1 && rec[0] == marker {
					return nil
				}
				if project != nil {
					out := make([]string, len(project))
					for i, j := range project {
						if j < len(rec) {
							out[i] = rec[j]
						}
					}
					rec = out
				}
				vals := make([]any, len(rec))
				for i, v := range rec {
					if redact {
						v = Redact(v)
					}
					vals[i] = v
				}
				if err := row(vals); err != nil {
					return err
				}
			}
		},
	})
	return *expErr
}

// recordReader hands encoding/csv one record at a time, so a record larger than
// max is refused before the parser buffers it in memory.
type recordReader struct {
	br  *bufio.Reader
	max int
	cur []byte
	err error
}

func (r *recordReader) Read(p []byte) (int, error) {
	if len(r.cur) == 0 && r.err == nil {
		rec, err := csvRecord(r.br, r.max)
		if err != nil {
			r.err = err
		} else {
			r.cur = rec
		}
	}
	if len(r.cur) == 0 {
		return 0, r.err
	}
	n := copy(p, r.cur)
	r.cur = r.cur[n:]
	return n, nil
}

// csvRecord reads one CSV record (which may span lines inside quotes). A quote
// toggles "inside a quoted field"; doubled quotes toggle twice.
func csvRecord(br *bufio.Reader, max int) ([]byte, error) {
	var sb strings.Builder
	quoted := false
	for {
		line, err := readLine(br)
		if err != nil && err != io.EOF {
			return nil, err
		}
		if err == io.EOF && sb.Len() == 0 {
			return nil, io.EOF
		}
		sb.WriteString(line)
		sb.WriteByte('\n')
		for i := 0; i < len(line); i++ {
			if line[i] == '"' {
				quoted = !quoted
			}
		}
		if sb.Len() > max {
			return nil, fmt.Errorf("a CSV row is larger than %d MB", max>>20)
		}
		if !quoted || err == io.EOF {
			return []byte(sb.String()), nil
		}
	}
}
