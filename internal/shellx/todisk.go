package shellx

import (
	"context"
	"fmt"
	"time"

	"goui/internal/shellreq"
)

// diskRedact reports whether a disk export redacts: the caller's wish, unless
// the operator started the helper with -disk-raw.
func (s *Service) diskRedact(want bool) bool {
	return want && !s.cfg.DiskRaw
}

// diskFormat checks Opts.To and Opts.Fmt for a table result and returns the format.
func diskFormat(o shellreq.Opts) (string, error) {
	if o.To != shellreq.ToDisk {
		return "", fmt.Errorf("to must be %q, not %q", shellreq.ToDisk, shorten(o.To, 12))
	}
	switch o.Fmt {
	case "", "csv":
		return "csv", nil
	case "jsonl":
		return "jsonl", nil
	}
	return "", fmt.Errorf("fmt must be csv or jsonl for a table, not %q", shorten(o.Fmt, 12))
}

// exportTable sends a whole table, as the command produced it, to the disk path:
// no reply row limit and no byte budget, only the disk path's own limits. The
// values are redacted exactly as a reply would redact them, unless the operator
// started the helper with -disk-raw. The reply is one small row about the
// transfer.
func (s *Service) exportTable(ctx context.Context, t *Table, family, verb string, o shellreq.Opts, redact bool, ent *auditEntry, t0 time.Time) ([]byte, error) {
	if s.export == nil {
		return nil, fmt.Errorf("%s: the disk path is off on this helper (start it with -disk; see docs/disk.md)", family)
	}
	format, err := diskFormat(o)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", family, err)
	}
	if err := t.project(o.Cols); err != nil {
		return nil, err
	}
	if redact {
		for _, row := range t.Rows {
			for i, v := range row {
				row[i] = redactCell(v)
			}
		}
	}
	rep, err := s.export(ExportRequest{Job: jobIDOf(ctx), Family: family, Verb: verb, Format: format, Cols: t.Cols, Redact: redact,
		Feed: func(row func([]any) error, _ func(string) error) error {
			for _, r := range t.Rows {
				if err := row(r); err != nil {
					return err
				}
			}
			return nil
		}})
	if err != nil {
		return nil, fmt.Errorf("%s export: %w", family, err)
	}
	return s.diskReply(rep, o, ent, t0)
}

// diskReply is the one-row table a command answers with when its result went to
// the disk path.
func (s *Service) diskReply(rep ExportReply, o shellreq.Opts, ent *auditEntry, t0 time.Time) ([]byte, error) {
	t := &Table{Cols: []string{"rows", "chunks", "bytes", "fmt", "disk"},
		Rows: [][]any{{rep.Rows, int64(rep.Chunks), rep.Bytes, rep.Format, rep.Disk}}}
	out, err := buildTableReply(t, s.shape(shellreq.Opts{}, false))
	if err != nil {
		return nil, err
	}
	out.MS = time.Since(t0).Milliseconds()
	ent.Rows = int(rep.Rows)
	ent.Detail = fmt.Sprintf("to=disk fmt=%s chunks=%d gz=%d", rep.Format, rep.Chunks, rep.Bytes)
	b, err := marshalNoEscape(out)
	ent.Bytes = len(b)
	return b, err
}
