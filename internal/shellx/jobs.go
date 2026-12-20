package shellx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"goui/internal/shellreq"
)

// Jobs. A call that takes longer than its wait (default 15 s) goes on in the
// background and the caller gets {"job":7,"state":"run"} instead of a screen link
// that sits blocked; a call whose result did not fit the caller's budget keeps its
// result so the rest can be read without running it again.
//
// Every call of the az, ps, sql and recipe families runs through Jobbed. The work
// runs with a large budget (256 KB, 5000 rows) and its reply is spooled under
// <state>/jobs/<id>/out; what the caller sees is that reply cut to the caller's own
// budget. `job get` filters, sorts, projects and pages the spool. Results beyond the
// large budget are not kept (the reply says "more"): heavy data needs the bulk path.

const (
	jobWait    = "wait"
	jobRun     = "run"
	jobOK      = "ok"
	jobErr     = "err"
	jobCancel  = "cancel"
	jobLost    = "lost"
	maxJobWait = 100 * time.Second
)

type jobMeta struct {
	ID     int       `json:"id"`
	Family string    `json:"family"`
	Verb   string    `json:"verb,omitempty"`
	State  string    `json:"state"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end,omitempty"`
	Rows   int       `json:"rows,omitempty"`
	Bytes  int       `json:"bytes,omitempty"`
	More   bool      `json:"more,omitempty"`
	Text   bool      `json:"text,omitempty"`
	Err    string    `json:"err,omitempty"`
}

type job struct {
	jobMeta
	cancel     context.CancelFunc
	done       chan struct{}
	userCancel bool
}

type jobStore struct {
	mu   sync.Mutex
	dir  string
	jobs map[int]*job
	next int
	sem  chan struct{}
}

func newJobStore(dir string, parallel int) *jobStore {
	if parallel <= 0 {
		parallel = 2
	}
	st := &jobStore{dir: dir, jobs: map[int]*job{}, next: 1, sem: make(chan struct{}, parallel)}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		id, err := strconv.Atoi(e.Name())
		if err != nil || !e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name(), "meta.json"))
		if err != nil {
			continue
		}
		var m jobMeta
		if json.Unmarshal(b, &m) != nil || m.ID != id {
			continue
		}
		if m.State == jobWait || m.State == jobRun {
			m.State, m.End = jobLost, time.Now()
			m.Err = "the helper restarted while this job was running"
		}
		j := &job{jobMeta: m, done: make(chan struct{})}
		close(j.done)
		st.jobs[id] = j
		if id >= st.next {
			st.next = id + 1
		}
	}
	return st
}

func (st *jobStore) path(id int, name string) string {
	return filepath.Join(st.dir, strconv.Itoa(id), name)
}

// saveLocked writes the job's meta file. The caller holds st.mu.
func (st *jobStore) saveLocked(j *job) {
	if err := os.MkdirAll(filepath.Dir(st.path(j.ID, "meta.json")), 0o700); err != nil {
		return
	}
	b, _ := json.Marshal(j.jobMeta)
	_ = os.WriteFile(st.path(j.ID, "meta.json"), b, 0o600)
}

func (st *jobStore) create(family, verb string) *job {
	st.mu.Lock()
	defer st.mu.Unlock()
	for tries := 0; tries < 70000; tries++ {
		if st.next > 65535 {
			st.next = 1
		}
		id := st.next
		st.next++
		if old, busy := st.jobs[id]; busy {
			select {
			case <-old.done:
				st.removeLocked(id) // finished, and its number is wanted again
			default:
				continue
			}
		}
		j := &job{jobMeta: jobMeta{ID: id, Family: family, Verb: verb, State: jobWait, Start: time.Now()}, done: make(chan struct{})}
		st.jobs[id] = j
		st.saveLocked(j)
		return j
	}
	return nil
}

func (st *jobStore) removeLocked(id int) {
	delete(st.jobs, id)
	_ = os.RemoveAll(filepath.Join(st.dir, strconv.Itoa(id)))
}

func (st *jobStore) get(id int) *job {
	st.mu.Lock()
	defer st.mu.Unlock()
	if id == 0 { // the most recent
		for _, j := range st.jobs {
			if id == 0 || j.Start.After(st.jobs[id].Start) {
				id = j.ID
			}
		}
	}
	return st.jobs[id]
}

func (st *jobStore) snapshot(j *job) jobMeta {
	st.mu.Lock()
	defer st.mu.Unlock()
	return j.jobMeta
}

func (st *jobStore) setRunning(j *job) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if j.State == jobWait {
		j.State = jobRun
		st.saveLocked(j)
	}
}

// finish records the end of a job and spools its reply.
func (st *jobStore) finish(j *job, reply []byte, err error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	j.End = time.Now()
	switch {
	case j.userCancel:
		j.State, j.Err = jobCancel, "cancelled"
	case err != nil:
		j.State, j.Err = jobErr, shorten(err.Error(), 400)
	default:
		var m struct {
			Text *string `json:"text"`
			N    int     `json:"n"`
			More bool    `json:"more"`
		}
		_ = json.Unmarshal(reply, &m)
		j.Rows, j.More, j.Text, j.Bytes = m.N, m.More, m.Text != nil, len(reply)
		if werr := os.WriteFile(st.path(j.ID, "out"), reply, 0o600); werr != nil {
			j.State, j.Err = jobErr, "could not store the result: "+werr.Error()
		} else {
			j.State = jobOK
		}
	}
	st.saveLocked(j)
	close(j.done)
}

func (st *jobStore) spool(j *job) ([]byte, error) {
	return os.ReadFile(st.path(j.ID, "out"))
}

// gc removes finished jobs older than keep, then the oldest ones while the spool
// is larger than maxBytes.
func (st *jobStore) gc(keep time.Duration, maxBytes int64) {
	st.mu.Lock()
	defer st.mu.Unlock()
	var finished []*job
	var total int64
	for _, j := range st.jobs {
		select {
		case <-j.done:
		default:
			continue
		}
		if keep > 0 && time.Since(j.End) > keep {
			st.removeLocked(j.ID)
			continue
		}
		total += int64(j.Bytes)
		finished = append(finished, j)
	}
	sort.Slice(finished, func(a, b int) bool { return finished[a].End.Before(finished[b].End) })
	for _, j := range finished {
		if maxBytes <= 0 || total <= maxBytes {
			break
		}
		total -= int64(j.Bytes)
		st.removeLocked(j.ID)
	}
}

// ---- the wrapper ----

type handler func(ctx context.Context, arg string) ([]byte, error)

type argSHAKey struct{}

// argSHA is the audit hash of a request: the one of the call as the host sent it,
// even when a job runs it with a changed budget.
func argSHA(ctx context.Context, arg string) string {
	if v, ok := ctx.Value(argSHAKey{}).(string); ok {
		return v
	}
	return sha(arg)
}

// bigArg returns the request with the largest budget and no column projection, and
// the caller's own options. ok is false when the request is not an object.
func bigArg(arg string) (inner string, caller shellreq.Opts, ok bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(arg), &m) != nil || m == nil {
		return "", caller, false
	}
	var c struct{ shellreq.Opts }
	if json.Unmarshal([]byte(arg), &c) != nil {
		return "", caller, false
	}
	m["max_bytes"] = json.RawMessage(strconv.Itoa(hardMaxBytes))
	m["max_rows"] = json.RawMessage(strconv.Itoa(hardMaxRows))
	delete(m, "cols")
	delete(m, "wait")
	b, err := marshalNoEscape(m)
	if err != nil {
		return "", caller, false
	}
	return string(b), c.Opts, true
}

func verbOf(arg string) string {
	var r struct {
		Name string   `json:"name"`
		Host string   `json:"host"`
		Args []string `json:"args"`
	}
	_ = json.Unmarshal([]byte(arg), &r)
	switch {
	case r.Name != "":
		return r.Name
	case len(r.Args) > 0:
		return strings.Join(azPath(r.Args), " ")
	case r.Host != "":
		return "sql " + r.Host
	}
	return ""
}

// jobReply is what the caller gets for a job that is still going.
type jobReply struct {
	Job   int    `json:"job"`
	State string `json:"state"`
	MS    int64  `json:"ms,omitempty"`
	Err   string `json:"err,omitempty"`
}

// Jobbed wraps a family's handler: wait for the answer up to the call's wait, and
// let the work go on as a job when it takes longer.
func (s *Service) Jobbed(family string, h handler) func(context.Context, string) ([]byte, error) {
	return func(ctx context.Context, arg string) ([]byte, error) {
		inner, caller, ok := bigArg(arg)
		if !ok {
			return h(ctx, arg) // not a request: the handler says why
		}
		wait := time.Duration(caller.Wait) * time.Second
		if wait <= 0 {
			wait = s.cfg.JobWait
		}
		wait = min(wait, maxJobWait)
		s.jobs.gc(s.cfg.JobKeep, s.cfg.JobMaxBytes)
		j := s.jobs.create(family, verbOf(arg))
		if j == nil {
			return nil, errors.New("too many jobs: drop some (goui remote job list)")
		}
		jctx, cancel := context.WithTimeout(context.WithValue(context.WithValue(context.Background(), argSHAKey{}, sha(arg)), jobIDKey{}, j.ID), s.cfg.JobTimeout)
		s.jobs.mu.Lock()
		j.cancel = cancel
		s.jobs.mu.Unlock()
		go s.runJob(jctx, cancel, j, h, inner)
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-j.done:
		case <-t.C:
			return marshalNoEscape(jobReply{Job: j.ID, State: s.jobs.snapshot(j).State, MS: time.Since(j.Start).Milliseconds()})
		case <-ctx.Done():
			return nil, ctx.Err() // the job goes on and can be fetched
		}
		m := s.jobs.snapshot(j)
		if m.State != jobOK {
			s.jobs.mu.Lock()
			s.jobs.removeLocked(j.ID)
			s.jobs.mu.Unlock()
			return nil, errors.New(m.Err)
		}
		return s.replyFromJob(j, jobQuery{Opts: caller}, true)
	}
}

func (s *Service) runJob(ctx context.Context, cancel context.CancelFunc, j *job, h handler, arg string) {
	defer cancel()
	select {
	case s.jobs.sem <- struct{}{}:
		defer func() { <-s.jobs.sem }()
	case <-ctx.Done():
		s.jobs.finish(j, nil, ctx.Err())
		return
	}
	s.jobs.setRunning(j)
	b, err := h(ctx, arg)
	if err != nil && ctx.Err() == context.DeadlineExceeded {
		err = fmt.Errorf("the job ran longer than %v and was stopped (-shell-job-timeout)", s.cfg.JobTimeout)
	}
	s.jobs.finish(j, b, err)
}

// ---- reshaping a spooled reply ----

type jobQuery struct {
	Opts  shellreq.Opts
	Where []string
	Sort  string
	From  int
	Sum   string
}

// replyFromJob cuts a finished job's spool to the query. With inline set (the
// call finished within its wait) the job is dropped again unless something was
// left out, and then the reply carries the job id.
func (s *Service) replyFromJob(j *job, q jobQuery, inline bool) ([]byte, error) {
	spool, err := s.jobs.spool(j)
	if err != nil {
		return nil, fmt.Errorf("job %d: the stored result is gone", j.ID)
	}
	rep, more, err := s.reshape(spool, q)
	if err != nil {
		return nil, err
	}
	keep := !inline || more
	if inline && !keep {
		s.jobs.mu.Lock()
		s.jobs.removeLocked(j.ID)
		s.jobs.mu.Unlock()
	}
	switch r := rep.(type) {
	case tableReply:
		if keep {
			r.Job = j.ID
		}
		r.MS = time.Since(j.Start).Milliseconds()
		return marshalNoEscape(r)
	case textReply:
		if keep {
			r.Job = j.ID
		}
		r.MS = time.Since(j.Start).Milliseconds()
		return marshalNoEscape(r)
	}
	return marshalNoEscape(rep)
}

// reshape reads a spooled reply and returns it cut to the query, and whether the
// result has rows the reply leaves out.
func (s *Service) reshape(spool []byte, q jobQuery) (any, bool, error) {
	dec := json.NewDecoder(bytes.NewReader(spool))
	dec.UseNumber()
	var in struct {
		Text *string  `json:"text"`
		Cols []string `json:"cols"`
		Rows [][]any  `json:"rows"`
		N    int      `json:"n"`
		More bool     `json:"more"`
		Y    int      `json:"y"`
		TZ   string   `json:"tz"`
	}
	if err := dec.Decode(&in); err != nil {
		return nil, false, errors.New("the stored result is not readable")
	}
	cfg := s.shape(q.Opts, false)
	cfg.Raw, cfg.ids = true, nil // shortened when the job ran
	if in.Text != nil {
		if len(q.Where) > 0 || q.Sort != "" || q.Sum != "" {
			return nil, false, errors.New("this job's result is text, not a table: only from, max-bytes and max-rows apply")
		}
		text := *in.Text
		if q.From > 0 {
			lines := strings.Split(text, "\n")
			if q.From >= len(lines) {
				text = ""
			} else {
				text = strings.Join(lines[q.From:], "\n")
			}
		}
		rep := buildTextReply(text, cfg)
		rep.N = in.N
		rep.More = rep.More || in.More
		return rep, rep.More, nil
	}
	t := &Table{Cols: in.Cols, Rows: in.Rows}
	if len(t.Rows) == 0 {
		t.Rows = [][]any{}
	}
	if err := filterRows(t, q.Where); err != nil {
		return nil, false, err
	}
	if q.Sort != "" {
		if err := sortCells(t, q.Sort); err != nil {
			return nil, false, err
		}
	}
	if q.Sum != "" {
		sum, n, err := sumColumn(t, q.Sum)
		if err != nil {
			return nil, false, err
		}
		out := tableReply{Cols: []string{"sum_" + q.Sum, "n"}, Rows: [][]any{{sum, n}}, N: 1}
		out.More = false
		return out, false, nil
	}
	if q.From > 0 {
		t.Rows = t.Rows[min(q.From, len(t.Rows)):]
	}
	rep, err := buildTableReply(t, cfg)
	if err != nil {
		return nil, false, err
	}
	rep.Y, rep.TZ = in.Y, in.TZ
	rep.More = rep.More || in.More
	return rep, rep.More, nil
}

func colIndex(t *Table, name string) (int, error) {
	for i, c := range t.Cols {
		if c == name {
			return i, nil
		}
	}
	return -1, fmt.Errorf("no column %q (columns: %s)", shorten(name, 30), strings.Join(t.Cols, ", "))
}

// filterRows keeps the rows that satisfy every condition.
func filterRows(t *Table, where []string) error {
	type cond struct {
		col int
		op  string
		val string
		num float64
	}
	var conds []cond
	for _, w := range where {
		i := strings.IndexAny(w, "=~<>!")
		if i <= 0 {
			return fmt.Errorf("-where %q: write column=value, column!=value, column~text, column>n or column<n", shorten(w, 40))
		}
		op := string(w[i])
		if op == "!" {
			if i+1 >= len(w) || w[i+1] != '=' {
				return fmt.Errorf("-where %q: write column!=value", shorten(w, 40))
			}
			op = "!="
		}
		col, err := colIndex(t, w[:i])
		if err != nil {
			return err
		}
		c := cond{col: col, op: op, val: w[i+len(op):]}
		if op == "<" || op == ">" {
			f, err := strconv.ParseFloat(c.val, 64)
			if err != nil {
				return fmt.Errorf("-where %q: %q is not a number", shorten(w, 40), c.val)
			}
			c.num = f
		}
		conds = append(conds, c)
	}
	if len(conds) == 0 {
		return nil
	}
	kept := t.Rows[:0:0]
rows:
	for _, r := range t.Rows {
		for _, c := range conds {
			if c.col >= len(r) {
				continue rows
			}
			text := cellText(r[c.col])
			ok := false
			switch c.op {
			case "=":
				ok = strings.EqualFold(text, c.val)
			case "!=":
				ok = !strings.EqualFold(text, c.val)
			case "~":
				ok = strings.Contains(strings.ToLower(text), strings.ToLower(c.val))
			case "<", ">":
				f, err := strconv.ParseFloat(text, 64)
				ok = err == nil && ((c.op == "<" && f < c.num) || (c.op == ">" && f > c.num))
			}
			if !ok {
				continue rows
			}
		}
		kept = append(kept, r)
	}
	t.Rows = kept
	return nil
}

// sortCells orders by a column: numbers numerically, everything else as text; a
// leading "-" reverses. Empty cells go last.
func sortCells(t *Table, spec string) error {
	desc := strings.HasPrefix(spec, "-")
	col, err := colIndex(t, strings.TrimPrefix(spec, "-"))
	if err != nil {
		return err
	}
	sort.SliceStable(t.Rows, func(a, b int) bool {
		x, y := cellAt(t.Rows[a], col), cellAt(t.Rows[b], col)
		if (x == "") != (y == "") {
			return x != ""
		}
		fx, ex := strconv.ParseFloat(x, 64)
		fy, ey := strconv.ParseFloat(y, 64)
		var less, equal bool
		if ex == nil && ey == nil {
			less, equal = fx < fy, fx == fy
		} else {
			less, equal = x < y, x == y
		}
		if equal {
			return false
		}
		return less != desc
	})
	return nil
}

func cellAt(r []any, i int) string {
	if i >= len(r) {
		return ""
	}
	return cellText(r[i])
}

func sumColumn(t *Table, name string) (any, int, error) {
	col, err := colIndex(t, name)
	if err != nil {
		return nil, 0, err
	}
	var sum float64
	n := 0
	for _, r := range t.Rows {
		if f, err := strconv.ParseFloat(cellAt(r, col), 64); err == nil {
			sum += f
			n++
		}
	}
	if n == 0 {
		return nil, 0, fmt.Errorf("column %q has no numbers", name)
	}
	if sum == float64(int64(sum)) {
		return int64(sum), n, nil
	}
	return sum, n, nil
}

// ---- the job operation ----

// Job lists, reads, cancels and drops jobs.
func (s *Service) Job(ctx context.Context, arg string) ([]byte, error) {
	t0 := time.Now()
	ent := auditEntry{Op: "job", Family: "job", ArgsSHA: sha(arg)}
	var req shellreq.JobReq
	var out []byte
	err := strictDecode(arg, &req)
	if err != nil {
		err = fmt.Errorf("job request: %w", err)
	} else {
		ent.Verb = req.Op
		out, err = s.job(ctx, req)
	}
	ent.MS = time.Since(t0).Milliseconds()
	if err != nil {
		ent.Err = shorten(err.Error(), 200)
	}
	s.audit.write(ent)
	return out, err
}

func (s *Service) job(ctx context.Context, req shellreq.JobReq) ([]byte, error) {
	cfg := s.shape(req.Opts, false)
	cfg.Raw = true
	if req.Op == shellreq.JobList {
		return s.jobList(cfg)
	}
	switch req.Op {
	case shellreq.JobStatus, shellreq.JobGet, shellreq.JobCancel, shellreq.JobDrop:
	default:
		return nil, fmt.Errorf("job: unknown operation %q (list, status, get, cancel, drop)", req.Op)
	}
	j := s.jobs.get(req.ID)
	if j == nil {
		return nil, fmt.Errorf("job %d: no such job (goui remote job list)", req.ID)
	}
	switch req.Op {
	case shellreq.JobStatus:
		return s.jobStatus(j, cfg)
	case shellreq.JobCancel, shellreq.JobDrop:
		s.jobs.mu.Lock()
		running := j.State == jobWait || j.State == jobRun
		if running {
			j.userCancel = true
			if j.cancel != nil {
				j.cancel()
			}
		}
		s.jobs.mu.Unlock()
		if running {
			select {
			case <-j.done:
			case <-time.After(5 * time.Second):
			case <-ctx.Done():
			}
		}
		if req.Op == shellreq.JobDrop {
			s.jobs.mu.Lock()
			s.jobs.removeLocked(j.ID)
			s.jobs.mu.Unlock()
			return marshalNoEscape(jobReply{Job: j.ID, State: "dropped"})
		}
		return s.jobStatus(j, cfg)
	}
	// get
	if w := time.Duration(req.Wait) * time.Second; w > 0 {
		t := time.NewTimer(min(w, maxJobWait))
		defer t.Stop()
		select {
		case <-j.done:
		case <-t.C:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	m := s.jobs.snapshot(j)
	switch m.State {
	case jobWait, jobRun:
		return marshalNoEscape(jobReply{Job: j.ID, State: m.State, MS: time.Since(m.Start).Milliseconds()})
	case jobOK:
	default:
		return nil, fmt.Errorf("job %d %s: %s", j.ID, m.State, m.Err)
	}
	q := jobQuery{Opts: req.Opts, Where: req.Where, Sort: req.Sort, From: req.From, Sum: req.Sum}
	return s.replyFromJob(j, q, false)
}

func (s *Service) jobList(cfg shapeCfg) ([]byte, error) {
	s.jobs.mu.Lock()
	var all []jobMeta
	for _, j := range s.jobs.jobs {
		all = append(all, j.jobMeta)
	}
	s.jobs.mu.Unlock()
	sort.Slice(all, func(a, b int) bool { return all[a].Start.After(all[b].Start) })
	if len(all) > 20 {
		all = all[:20]
	}
	t := &Table{Cols: []string{"id", "state", "verb", "age", "n", "more"}, Rows: [][]any{}}
	for _, m := range all {
		more := any(nil)
		if m.More {
			more = true
		}
		t.Rows = append(t.Rows, []any{int64(m.ID), m.State, strings.TrimSpace(m.Family + " " + m.Verb), int64(time.Since(m.Start).Seconds()), int64(m.Rows), more})
	}
	rep, err := buildTableReply(t, cfg)
	if err != nil {
		return nil, err
	}
	return marshalNoEscape(rep)
}

func (s *Service) jobStatus(j *job, cfg shapeCfg) ([]byte, error) {
	m := s.jobs.snapshot(j)
	end := m.End
	if end.IsZero() {
		end = time.Now()
	}
	t := &Table{Cols: []string{"key", "value"}, Rows: [][]any{
		{"id", int64(m.ID)}, {"state", m.State}, {"family", m.Family}, {"verb", m.Verb},
		{"s", int64(end.Sub(m.Start).Seconds())}, {"n", int64(m.Rows)}, {"bytes", int64(m.Bytes)},
	}}
	if m.More {
		t.Rows = append(t.Rows, []any{"more", true})
	}
	if m.Err != "" {
		t.Rows = append(t.Rows, []any{"err", m.Err})
	}
	rep, err := buildTableReply(t, cfg)
	if err != nil {
		return nil, err
	}
	return marshalNoEscape(rep)
}

// JobData is what the disk path reads from a finished job: the stored result, whole.
type JobData struct {
	Family, Verb string
	IsText       bool
	Text         string
	Cols         []string
	Rows         [][]any
	More         bool // the result had more than the job kept
}

// JobSource returns the stored result of a finished job for export. The values are
// as the job shaped them (times and ids may be short forms): the export path of a
// finished job carries what the job kept, not a fresh full-size query.
func (s *Service) JobSource(id int) (JobData, error) {
	j := s.jobs.get(id)
	if j == nil {
		return JobData{}, fmt.Errorf("job %d: no such job (goui remote job list)", id)
	}
	s.jobs.mu.Lock()
	state := j.State
	s.jobs.mu.Unlock()
	if state != jobOK {
		return JobData{}, fmt.Errorf("job %d is %s: only a finished job can be exported", id, state)
	}
	spool, err := s.jobs.spool(j)
	if err != nil {
		return JobData{}, fmt.Errorf("job %d: the stored result is gone", id)
	}
	dec := json.NewDecoder(bytes.NewReader(spool))
	dec.UseNumber()
	var in struct {
		Text *string  `json:"text"`
		Cols []string `json:"cols"`
		Rows [][]any  `json:"rows"`
		More bool     `json:"more"`
	}
	if err := dec.Decode(&in); err != nil {
		return JobData{}, errors.New("the stored result is not readable")
	}
	d := JobData{Family: j.Family, Verb: j.Verb, Cols: in.Cols, Rows: in.Rows, More: in.More}
	if in.Text != nil {
		d.IsText, d.Text = true, *in.Text
	}
	return d, nil
}
