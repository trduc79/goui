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
//     each record is a row (the values are text, as in a CSV reply).
//   - as=text: the formatted text, line by line (Out-String -Stream).
//   - as=json: not streamed; the objects are captured and exported as a table.
// The script runs with the same prelude, parameters, CLM setting and limits.
//
// The generated script ends with a random end marker. If it is missing (the
// script threw, or the process died), the feed fails and the transfer is marked
// failed, so a partial result never looks complete.

// errPSStreamEnded is returned by the feed when the script stopped without its
// end marker.
var errPSStreamEnded = errors.New("the script output ended before its end marker")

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
		b.WriteString("@(& {\r\n" + script + "\r\n}) | ConvertTo-Csv -NoTypeInformation\r\n")
	}
	b.WriteString("[Console]::Out.WriteLine('" + marker + "')\r\n")
	return b.String()
}

func newMarker() string {
	var r [8]byte
	_, _ = rand.Read(r[:])
	return "#goui-end-" + hex.EncodeToString(r[:])
}

// psToDisk streams the script's output into the disk path and returns the small
// one-row reply about the transfer.
func (s *Service) psToDisk(ctx context.Context, req shellreq.PSReq, as, exe string, env []string, ent *auditEntry, t0 time.Time) ([]byte, error) {
	if s.export == nil {
		return nil, errors.New("ps: the disk path is off on this helper (start it with -disk; see docs/disk.md)")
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
	}, func(r io.Reader) error { return s.feedPS(ctx, r, as, marker, &rep, &expErr) })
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
		return nil, fmt.Errorf("ps failed (exit %d): %s", res.Exit, psErrorText(res))
	}
	if expErr != nil {
		return nil, fmt.Errorf("ps export: %w", expErr)
	}
	return s.diskReply(rep, req.Opts, ent, t0)
}

// feedPS reads the streamed output and hands it to the cutter: CSV records as
// rows, plain lines as text, up to the end marker.
func (s *Service) feedPS(ctx context.Context, r io.Reader, as, marker string, rep *ExportReply, expErr *error) error {
	br := bufio.NewReaderSize(r, 256<<10)
	redact := s.diskRedact(s.cfg.Redact)
	if as == shellreq.AsText {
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
	cr := csv.NewReader(br)
	cr.FieldsPerRecord = -1
	header, herr := cr.Read()
	if herr != nil && herr != io.EOF {
		return herr
	}
	empty := herr == io.EOF || (len(header) == 1 && header[0] == marker)
	if empty {
		header = nil
	}
	*rep, *expErr = s.export(ExportRequest{
		Job: jobIDOf(ctx), Family: "ps", Format: "csv", Cols: header, Redact: redact,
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
