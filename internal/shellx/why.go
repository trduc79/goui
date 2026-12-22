package shellx

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
)

// adf.why: from a top-level failed run down to the activity that really failed.
//
// ADF nests runs: an Execute Pipeline activity starts a child run, a ForEach
// runs its inner activities, an IfCondition runs one branch. The failed
// activities of the top run are therefore often only containers, and their
// error is "the child failed". The walk follows each container into what it ran,
// never treats a skipped or cancelled activity as a root, groups identical
// ForEach iteration errors, and classifies the leaf with the rules
// (classify.go). Resources are resolved from the activity run's own input and
// output, so dataset parameters are already filled in.
//
// The fetching is behind whyFetcher: the recipe reads through the existing ARM
// fast path (or az), and the tests answer from fixtures.

// maxWhyDepth is how many nested runs the walk follows.
const maxWhyDepth = 8

// whyActivity is one activity run, as the walk needs it.
type whyActivity struct {
	Pipeline      string
	PipelineRunID string
	Activity      string
	Type          string
	Status        string
	RunID         string
	Start         time.Time
	End           time.Time
	DurationMS    int64
	ErrorCode     string
	ErrorMessage  string
	Input         *obj
	Output        *obj
}

// key identifies an activity run inside one pipeline run.
func (a whyActivity) key() string {
	if a.RunID != "" {
		return a.RunID
	}
	return a.Activity + "|" + a.Start.Format(time.RFC3339Nano)
}

// whyFetcher is what the walk needs from ADF.
type whyFetcher interface {
	// Run returns when a pipeline run started and ended (end is zero while it runs).
	Run(ctx context.Context, runID string) (start, end time.Time, err error)
	// Activities returns the activity runs of a pipeline run.
	Activities(ctx context.Context, runID string, from, to time.Time) ([]whyActivity, error)
}

// ChainStep is one level of the failure chain: a container that led somewhere,
// or a leaf with its classification.
type ChainStep struct {
	Pipeline string `json:"p,omitempty"`
	Run      string `json:"run,omitempty"`
	Activity string `json:"act"`
	Type     string `json:"type,omitempty"`
	Start    string `json:"start,omitempty"`
	S        int64  `json:"s,omitempty"`
	Code     string `json:"code,omitempty"`
	Cat      string `json:"cat,omitempty"`
	Rule     string `json:"rule,omitempty"`
	Sig      string `json:"sig,omitempty"`
	N        int    `json:"n,omitempty"` // ForEach: how many iterations failed the same way
	Note     string `json:"note,omitempty"`
	After    string `json:"after,omitempty"` // a Fail activity: what it depended on
	Msg      string `json:"msg,omitempty"`
	In       string `json:"in,omitempty"`
	Out      string `json:"out,omitempty"`
	Follow   string `json:"follow,omitempty"`
	Runbook  string `json:"runbook,omitempty"`
}

// whyWalker walks one failure tree.
type whyWalker struct {
	f       whyFetcher
	set     *RuleSet
	short   func(string) string
	visited map[string]bool
	steps   []ChainStep
	leaves  map[int]whyActivity
}

// newWhyWalker makes a walk. short turns a run GUID into a short id; it may be nil.
func newWhyWalker(f whyFetcher, set *RuleSet, short func(string) string) *whyWalker {
	if set == nil {
		set = DefaultRules()
	}
	if short == nil {
		short = func(s string) string { return s }
	}
	return &whyWalker{f: f, set: set, short: short, visited: map[string]bool{}, leaves: map[int]whyActivity{}}
}

// Walk follows a run and fills the steps.
func (w *whyWalker) Walk(ctx context.Context, runID string) error {
	return w.whyRun(ctx, runID, 0)
}

// Steps returns what the walk found, containers before their leaves.
func (w *whyWalker) Steps() []ChainStep { return w.steps }

func (w *whyWalker) whyRun(ctx context.Context, runID string, depth int) error {
	if depth > maxWhyDepth {
		w.steps = append(w.steps, ChainStep{Activity: "(depth limit)", Note: fmt.Sprintf("stopped after %d levels", maxWhyDepth)})
		return nil
	}
	if runID == "" || w.visited[runID] {
		return nil
	}
	w.visited[runID] = true
	start, end, err := w.f.Run(ctx, runID)
	if err != nil {
		return err
	}
	if end.IsZero() {
		end = start
	}
	acts, err := w.f.Activities(ctx, runID, start, end)
	if err != nil {
		return err
	}
	handled := map[string]bool{}
	for _, a := range failedActs(acts) {
		if handled[a.key()] {
			continue
		}
		if err := w.resolve(ctx, a, acts, depth, handled); err != nil {
			return err
		}
	}
	return nil
}

// failedActs keeps the failed activities, oldest first. Skipped and cancelled
// activities are never roots: they did not fail, something upstream did.
func failedActs(acts []whyActivity) []whyActivity {
	var out []whyActivity
	for _, a := range acts {
		if a.Status == "Failed" {
			out = append(out, a)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Start.Equal(out[j].Start) {
			return out[i].Start.Before(out[j].Start)
		}
		return out[i].Activity < out[j].Activity
	})
	return out
}

// isWhyContainer says whether an activity type runs other activities.
func isWhyContainer(typ string) bool {
	switch typ {
	case "ExecutePipeline", "ForEach", "IfCondition", "Switch", "Until":
		return true
	}
	return false
}

// resolve handles one failed activity: a container is followed into what it
// ran, anything else becomes a leaf.
func (w *whyWalker) resolve(ctx context.Context, a whyActivity, acts []whyActivity, depth int, handled map[string]bool) error {
	handled[a.key()] = true
	switch a.Type {
	case "ExecutePipeline":
		child := firstString(a.Output, "pipelineRunId", "PipelineRunId")
		if child == "" {
			w.leaf(a)
			return nil
		}
		w.steps = append(w.steps, w.step(a))
		if err := w.whyRun(ctx, child, depth+1); err != nil {
			// The child cannot be read: the container's own error is all we have.
			w.steps = w.steps[:len(w.steps)-1]
			w.leaf(a)
		}
		return nil
	case "ForEach":
		kids := childrenIn(a, acts, handled)
		if len(kids) == 0 {
			w.leaf(a)
			return nil
		}
		w.steps = append(w.steps, w.step(a))
		for _, group := range groupIterations(kids) {
			if isWhyContainer(group[0].Type) {
				// Each iteration may have run a different child: walk them all.
				for _, k := range group {
					if err := w.resolve(ctx, k, acts, depth, handled); err != nil {
						return err
					}
				}
				continue
			}
			for _, k := range group {
				handled[k.key()] = true
			}
			before := len(w.steps)
			if err := w.resolve(ctx, group[0], acts, depth, handled); err != nil {
				return err
			}
			if len(group) > 1 {
				for i := len(w.steps) - 1; i >= before; i-- {
					if w.steps[i].Cat != "" {
						w.steps[i].N = len(group)
						w.steps[i].Note = fmt.Sprintf("%d of the iterations failed the same way", len(group))
						break
					}
				}
			}
		}
		return nil
	case "IfCondition", "Switch", "Until":
		kids := childrenIn(a, acts, handled)
		if len(kids) == 0 {
			w.leaf(a)
			return nil
		}
		w.steps = append(w.steps, w.step(a))
		for _, k := range kids {
			if err := w.resolve(ctx, k, acts, depth, handled); err != nil {
				return err
			}
		}
		return nil
	default:
		w.leaf(a)
		if a.Type == "Fail" {
			if dep := latestBefore(a, acts); dep != "" {
				w.steps[len(w.steps)-1].After = dep
			}
		}
		return nil
	}
}

// childrenIn returns the not yet handled activities that ran inside a
// container's window, oldest first.
func childrenIn(a whyActivity, acts []whyActivity, handled map[string]bool) []whyActivity {
	var out []whyActivity
	for _, k := range acts {
		if k.key() == a.key() || handled[k.key()] {
			continue
		}
		if k.Start.Before(a.Start) {
			continue
		}
		if !a.End.IsZero() && !k.Start.After(a.End) {
			out = append(out, k)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out
}

// groupIterations groups failed ForEach iterations whose errors are the same, so
// "3 of 120 failed" is one line. The first of each group is the representative.
func groupIterations(kids []whyActivity) [][]whyActivity {
	var groups [][]whyActivity
	index := map[string]int{}
	for _, k := range kids {
		key := k.Activity + "|" + k.ErrorCode + "|" + NormalizeMessage(k.ErrorMessage)
		if i, ok := index[key]; ok {
			groups[i] = append(groups[i], k)
			continue
		}
		index[key] = len(groups)
		groups = append(groups, []whyActivity{k})
	}
	return groups
}

// latestBefore names the activity that ended last before a Fail started: usually
// the Lookup check whose result made the Fail run.
func latestBefore(f whyActivity, acts []whyActivity) string {
	var best whyActivity
	found := false
	for _, k := range acts {
		if k.key() == f.key() || k.End.IsZero() || k.End.After(f.Start) {
			continue
		}
		if !found || k.End.After(best.End) {
			best, found = k, true
		}
	}
	if !found {
		return ""
	}
	return best.Activity + " (" + best.Status + ")"
}

func (w *whyWalker) step(a whyActivity) ChainStep {
	st := ChainStep{
		Pipeline: a.Pipeline,
		Activity: a.Activity,
		Type:     a.Type,
		S:        (a.DurationMS + 500) / 1000,
		Code:     a.ErrorCode,
	}
	if !a.Start.IsZero() {
		st.Start = a.Start.UTC().Format("2006-01-02T15:04:05Z")
	}
	if a.PipelineRunID != "" {
		st.Run = w.short(a.PipelineRunID)
	}
	return st
}

// leaf classifies a failed activity and adds it as the end of the chain.
func (w *whyWalker) leaf(a whyActivity) {
	msg := RedactTrace(a.ErrorMessage)
	cls := Classify(w.set, FailureInput{
		Pipeline: a.Pipeline, Activity: a.Activity, ActivityType: a.Type,
		ErrorCode: a.ErrorCode, Message: msg,
	})
	st := w.step(a)
	st.Cat, st.Rule, st.Sig, st.Msg = cls.Category, cls.Rule, cls.Sig, shorten(msg, 240)
	st.Follow = strings.Join(cls.Followups, ",")
	st.Runbook = cls.Runbook
	in, out := extractResources(a)
	st.In, st.Out = in.display(), out.display()
	w.leaves[len(w.steps)] = a
	w.steps = append(w.steps, st)
}

// ---- resource extraction ----
//
// ADF activity run input and output are nested JSON whose exact shape depends on
// the activity and its linked service. The extractor looks for the well-known
// keys and builds one short line; it never sends a whole object.

// whyRes is the source or destination of one activity.
type whyRes struct {
	DS     string // dataset reference name
	LS     string // linked service reference name
	Store  string // resolved store, e.g. sql:dw/dbo.Orders, blob:raw/orders/, api:host/path
	fields map[string]string
}

func fieldsSet(r *whyRes, k, v string) {
	if r.fields == nil {
		r.fields = map[string]string{}
	}
	r.fields[k] = v
}

func (r *whyRes) display() string {
	if r == nil {
		return ""
	}
	var parts []string
	if r.DS != "" {
		parts = append(parts, r.DS)
	}
	if r.LS != "" {
		parts = append(parts, "via "+r.LS)
	}
	if r.Store != "" {
		parts = append(parts, r.Store)
	}
	return shorten(strings.Join(parts, " "), 120)
}

func extractResources(a whyActivity) (in, out *whyRes) {
	// For a Copy activity both the source and the sink are in the run's input;
	// other activities put them in the output.
	root := a.Input
	if root == nil {
		root = a.Output
	}
	in = resFrom(root, "source")
	out = resFrom(root, "sink")
	if a.Output != nil && a.Output != root {
		if in.LS == "" && in.Store == "" {
			in.LS, in.Store = resFrom(a.Output, "source").LS, resFrom(a.Output, "source").Store
		}
		if out.LS == "" && out.Store == "" {
			out.LS, out.Store = resFrom(a.Output, "sink").LS, resFrom(a.Output, "sink").Store
		}
	}
	return in, out
}

func resFrom(root *obj, role string) *whyRes {
	r := &whyRes{}
	if root == nil {
		return r
	}
	o := findObj(root, role, 5)
	scope := root
	if o != nil {
		scope = o
	}
	if ds := findObj(scope, "dataset", 4); ds != nil {
		r.DS = str(ds.vals["referenceName"])
	}
	if ls := findObj(scope, "linkedServiceName", 4); ls != nil {
		r.LS = str(ls.vals["referenceName"])
	}
	for _, k := range []string{"tableName", "table", "schema", "schemaName", "container", "folderPath",
		"fileName", "url", "baseUrl", "relativeUrl", "path", "notebookPath", "jobId", "query", "sqlReaderQuery"} {
		if v := findString(scope, k, 3); v != "" {
			fieldsSet(r, k, v)
		}
	}
	r.Store = storeOf(r.fields, r.LS)
	return r
}

// storeOf turns the fields it found into one store key, best signal first.
func storeOf(f map[string]string, ls string) string {
	table := f["tableName"]
	if table == "" {
		table = f["table"]
	}
	if table != "" {
		if sch := f["schema"]; sch != "" && !strings.Contains(table, ".") {
			table = sch + "." + table
		} else if f["schemaName"] != "" && !strings.Contains(table, ".") {
			table = f["schemaName"] + "." + table
		}
		alias := ls
		if alias == "" {
			alias = "?"
		}
		return "sql:" + alias + "/" + table
	}
	if c := f["container"]; c != "" || f["folderPath"] != "" || f["fileName"] != "" {
		p := strings.Trim(f["container"]+"/"+f["folderPath"]+"/"+f["fileName"], "/")
		return "blob:" + strings.ReplaceAll(p, "//", "/")
	}
	u := f["url"]
	if u == "" {
		u = f["baseUrl"]
		if u != "" && f["relativeUrl"] != "" {
			u = strings.TrimRight(u, "/") + "/" + strings.TrimLeft(f["relativeUrl"], "/")
		}
	}
	if u != "" {
		return "api:" + hostPath(u)
	}
	if p := f["notebookPath"]; p != "" {
		return "dbx:" + strings.TrimLeft(p, "/")
	}
	if j := f["jobId"]; j != "" {
		return "dbx:job " + j
	}
	if q := f["query"]; q != "" {
		return "sql-query:" + shorten(strings.Join(strings.Fields(Redact(q)), " "), 60)
	}
	if q := f["sqlReaderQuery"]; q != "" {
		return "sql-query:" + shorten(strings.Join(strings.Fields(Redact(q)), " "), 60)
	}
	if f["path"] != "" {
		return "path:" + f["path"]
	}
	return ""
}

// hostPath keeps the host and path of a URL, never its query string.
func hostPath(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return shorten(raw, 80)
	}
	return u.Host + strings.TrimRight(u.Path, "/")
}

// findObj finds the first object stored under key, depth-limited.
func findObj(v any, key string, depth int) *obj {
	if depth < 0 {
		return nil
	}
	switch x := v.(type) {
	case *obj:
		if x == nil {
			return nil
		}
		if o, ok := x.vals[key].(*obj); ok {
			return o
		}
		for _, k := range x.keys {
			if o := findObj(x.vals[k], key, depth-1); o != nil {
				return o
			}
		}
	case []any:
		for _, e := range x {
			if o := findObj(e, key, depth-1); o != nil {
				return o
			}
		}
	}
	return nil
}

// findString finds the first non-empty string stored under key, depth-limited.
func findString(v any, key string, depth int) string {
	if depth < 0 {
		return ""
	}
	switch x := v.(type) {
	case *obj:
		if x == nil {
			return ""
		}
		if s := str(x.vals[key]); s != "" {
			return s
		}
		for _, k := range x.keys {
			if s := findString(x.vals[k], key, depth-1); s != "" {
				return s
			}
		}
	case []any:
		for _, e := range x {
			if s := findString(e, key, depth-1); s != "" {
				return s
			}
		}
	}
	return ""
}

// firstString returns the first non-empty string at one of the paths.
func firstString(v *obj, paths ...string) string {
	if v == nil {
		return ""
	}
	for _, p := range paths {
		if s := str(getPath(v, p)); s != "" {
			return s
		}
	}
	return ""
}

// whyTable renders the chain as the recipe's columns.
func whyTable(steps []ChainStep) *Table {
	t := &Table{
		Cols: []string{"pipeline", "activity", "type", "start", "s", "code", "cat", "rule", "sig", "n", "msg", "in", "out", "follow", "runbook"},
		Rows: make([][]any, 0, len(steps)),
	}
	for _, st := range steps {
		var n, s any
		if st.N > 0 {
			n = int64(st.N)
		}
		if st.S > 0 {
			s = st.S
		}
		act := st.Activity
		if st.Note != "" {
			act += " (" + st.Note + ")"
		}
		if st.After != "" {
			act += " after " + st.After
		}
		t.Rows = append(t.Rows, []any{
			st.Pipeline, act, st.Type, st.Start, s, st.Code, st.Cat, st.Rule, st.Sig, n,
			st.Msg, st.In, st.Out, st.Follow, st.Runbook,
		})
	}
	return t
}

// ---- the recipe ----

// armWhyFetcher reads a failure tree through the recipe's ARM/az path.
type armWhyFetcher struct {
	c     *recipeCall
	times map[string][2]time.Time
}

func newArmWhyFetcher(c *recipeCall, topID string, top *obj) *armWhyFetcher {
	f := &armWhyFetcher{c: c, times: map[string][2]time.Time{}}
	if top != nil {
		f.times[topID] = runTimes(top, c.now)
	}
	return f
}

// runTimes reads a pipeline run's window; an unfinished run ends now.
func runTimes(run *obj, now time.Time) [2]time.Time {
	var out [2]time.Time
	if t, ok := parseAzTime(str(getPath(run, "runStart"))); ok {
		out[0] = t
	}
	if t, ok := parseAzTime(str(getPath(run, "runEnd"))); ok {
		out[1] = t
	}
	if out[0].IsZero() {
		out[0] = now.Add(-24 * time.Hour)
	}
	if out[1].IsZero() || out[1].Before(out[0]) {
		out[1] = now
	}
	return out
}

func (f *armWhyFetcher) Run(ctx context.Context, runID string) (time.Time, time.Time, error) {
	if t, ok := f.times[runID]; ok {
		return t[0], t[1], nil
	}
	data, err := f.c.call(ctx, armReq{Method: "GET", Path: f.c.fpath() + "/pipelineruns/" + url.PathEscape(runID)},
		append([]string{"datafactory", "pipeline-run", "show", "--run-id", runID}, f.c.factoryArgs()...)...)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	rows, _, err := azRows(data)
	if err != nil || len(rows) == 0 {
		return time.Time{}, time.Time{}, fmt.Errorf("no such pipeline run %s", shorten(runID, 40))
	}
	t := runTimes(rows[0], f.c.now)
	f.times[runID] = t
	return t[0], t[1], nil
}

func (f *armWhyFetcher) Activities(ctx context.Context, runID string, from, to time.Time) ([]whyActivity, error) {
	const layout = "2006-01-02T15:04:05Z"
	after, before := from.Add(-time.Hour).UTC().Format(layout), to.Add(time.Hour).UTC().Format(layout)
	data, err := f.c.call(ctx, armReq{Method: "POST", Path: f.c.fpath() + "/pipelineruns/" + url.PathEscape(runID) + "/queryActivityruns",
		Body: map[string]any{"lastUpdatedAfter": after, "lastUpdatedBefore": before}},
		append([]string{"datafactory", "activity-run", "query-by-pipeline-run", "--run-id", runID},
			append(f.c.factoryArgs(), "--last-updated-after", after, "--last-updated-before", before)...)...)
	if err != nil {
		return nil, err
	}
	rows, _, err := azRows(data)
	if err != nil {
		return nil, err
	}
	out := make([]whyActivity, 0, len(rows))
	for _, o := range rows {
		a := whyActivity{
			Pipeline:      str(o.vals["pipelineName"]),
			PipelineRunID: firstString(o, "pipelineRunId", "pipelineRunID"),
			Activity:      str(o.vals["activityName"]),
			Type:          str(o.vals["activityType"]),
			Status:        str(o.vals["status"]),
			RunID:         str(o.vals["activityRunId"]),
			ErrorCode:     str(getPath(o, "error.errorCode")),
			ErrorMessage:  str(getPath(o, "error.message")),
		}
		if t, ok := parseAzTime(str(o.vals["activityRunStart"])); ok {
			a.Start = t
		}
		if t, ok := parseAzTime(str(o.vals["activityRunEnd"])); ok {
			a.End = t
		}
		if n, ok := o.vals["durationInMs"].(interface{ Int64() (int64, error) }); ok {
			a.DurationMS, _ = n.Int64()
		}
		a.Input, _ = o.vals["input"].(*obj)
		a.Output, _ = o.vals["output"].(*obj)
		out = append(out, a)
	}
	return out, nil
}

// adfWhy is the adf.why recipe: the failure chain of one run, leaf first in the
// last row.
func adfWhy(ctx context.Context, c *recipeCall) (*Table, error) {
	run, err := c.showRun(ctx)
	if err != nil {
		return nil, err
	}
	f := newArmWhyFetcher(c, c.p["id"], run)
	w := newWhyWalker(f, DefaultRules(), c.s.ctx.Short)
	if err := w.Walk(ctx, c.p["id"]); err != nil {
		return nil, err
	}
	if len(w.steps) == 0 {
		return &Table{Cols: []string{"pipeline", "activity", "type", "start", "s", "code", "cat", "rule", "sig", "n", "msg", "in", "out", "follow", "runbook"},
			Rows: [][]any{{str(getPath(run, "pipelineName")), "(no failed activity)", nil, nil, nil, nil, nil, nil, nil, nil,
				"the run failed but none of its activities did: read the run's own message", nil, nil, nil, nil}}}, nil
	}
	return whyTable(w.steps), nil
}
