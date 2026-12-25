package disktalk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"goui/internal/shellreq"
)

// JobData is a finished job's stored result (shellx.JobData has the same shape; the
// glue in cmd/goui converts, so this package does not import shellx).
type JobData struct {
	Family, Verb string
	IsText       bool
	Text         string
	Cols         []string
	Rows         [][]any
	More         bool
}

// JobReader gives the disk path the stored results of jobs.
type JobReader func(id int) (JobData, error)

// Handler is the helper's op 0x2C: status, probe, export, resend, cancel, resume, ack.
func (h *Helper) Handler(jobs JobReader) func(ctx context.Context, arg string) ([]byte, error) {
	return func(ctx context.Context, arg string) ([]byte, error) {
		var req shellreq.DiskReq
		dec := json.NewDecoder(strings.NewReader(arg))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			return nil, fmt.Errorf("disk request: %w", err)
		}
		return h.Do(ctx, req, jobs)
	}
}

// Do runs one disk request.
func (h *Helper) Do(ctx context.Context, req shellreq.DiskReq, jobs JobReader) ([]byte, error) {
	switch req.Op {
	case shellreq.DiskStatus:
		if req.ID == 0 {
			gen, list := h.StatusAll()
			if len(list) > 10 {
				list = list[:10]
			}
			return marshalJSON(struct {
				Status
				X           []Status `json:"x,omitempty"`
				NS          string   `json:"ns,omitempty"`
				RemoteState string   `json:"remote_state,omitempty"`
				RemoteHost  string   `json:"remote_host,omitempty"`
			}{gen, list, h.cfg.Namespace, h.remoteState(), h.cfg.RemoteHost})
		}
		st, ok := h.Get(req.ID)
		if !ok {
			return nil, fmt.Errorf("disk: job %d has no transfer (goui remote job export %d)", req.ID, req.ID)
		}
		return marshalJSON(st)
	case shellreq.DiskProbe:
		lat, err := h.Probe()
		if err != nil {
			return nil, fmt.Errorf("disk probe failed (%s): the drive is %s", ErrCode(err), h.drive.Health.State())
		}
		return marshalJSON(map[string]any{"disk": h.drive.Health.State(), "lat": []int{int(lat.Create.Milliseconds()), int(lat.Write.Milliseconds()), int(lat.Close.Milliseconds())},
			"note": "the host collector notes when it sees the probe file; goui disk ls shows the delay"})
	case shellreq.DiskExport:
		if req.ID < 1 {
			return nil, errors.New("disk export: give the job number (goui remote job export <id>)")
		}
		if jobs == nil {
			return nil, errors.New("disk export: there are no jobs on this helper (start it with -shell)")
		}
		d, err := jobs(req.ID)
		if err != nil {
			return nil, err
		}
		src := Source{Job: req.ID, Family: d.Family, Verb: d.Verb, Cols: d.Cols, Rows: d.Rows, Text: d.Text, Redact: !h.cfg.Raw}
		switch {
		case d.IsText && (req.Fmt == "" || req.Fmt == FmtText):
			src.Format = FmtText
		case d.IsText:
			return nil, errors.New("disk export: this job's result is text; -fmt text is the only form")
		case req.Fmt == FmtText:
			return nil, errors.New("disk export: this job's result is a table; use -fmt csv or jsonl")
		default:
			src.Format = req.Fmt
		}
		t, err := h.Export(src)
		if err != nil {
			return nil, err
		}
		st := h.statusOf(t)
		out := map[string]any{"job": st.Job, "xs": st.XS, "xn": st.XN, "xt": st.XT, "rows": st.Rows, "fmt": st.Fmt, "disk": st.Disk}
		if d.More {
			out["note"] = "the job kept only part of the result (more was true); the export has what was kept"
		}
		return marshalJSON(out)
	case shellreq.DiskResend:
		idx, err := parseRanges(req.Chunks)
		if err != nil {
			return nil, err
		}
		if err := h.Resend(req.ID, idx); err != nil {
			return nil, err
		}
	case shellreq.DiskAck:
		if req.ID < 1 {
			return nil, errors.New("disk ack: give the job number (goui remote disk ack <job> <upto>)")
		}
		if err := h.AckUpto(req.ID, req.Upto); err != nil {
			return nil, err
		}
	case shellreq.DiskPull:
		return h.pull(ctx, req)
	case shellreq.DiskInstall:
		return h.install(req)
	case shellreq.DiskUnzip:
		return h.unzip(req)
	case shellreq.DiskCancel:
		if err := h.Cancel(req.ID); err != nil {
			return nil, err
		}
	case shellreq.DiskResume:
		if err := h.Resume(req.ID); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("disk: unknown operation %q (status, probe, export, resend, cancel, resume, ack)", req.Op)
	}
	st, _ := h.Get(req.ID)
	return marshalJSON(st)
}

func (h *Helper) remoteState() string {
	if h.cfg.RemoteState == nil {
		return ""
	}
	return h.cfg.RemoteState()
}

func marshalJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

// parseRanges reads "18,20-22" into [18 20 21 22] (at most 10000 chunks).
func parseRanges(s string) ([]int, error) {
	if strings.TrimSpace(s) == "" {
		return nil, errors.New("disk resend: give the chunks, for example 18,20-22")
	}
	var out []int
	for _, part := range strings.Split(s, ",") {
		a, b, isRange := strings.Cut(strings.TrimSpace(part), "-")
		from, err := strconv.Atoi(a)
		if err != nil || from < 0 {
			return nil, fmt.Errorf("disk resend: %q is not a chunk number or range", part)
		}
		to := from
		if isRange {
			if to, err = strconv.Atoi(b); err != nil || to < from {
				return nil, fmt.Errorf("disk resend: %q is not a range", part)
			}
		}
		if len(out)+to-from+1 > 10000 {
			return nil, errors.New("disk resend: too many chunks")
		}
		for i := from; i <= to; i++ {
			out = append(out, i)
		}
	}
	return out, nil
}
