package shellx

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// adf.deps: why did a dependency check stop this pipeline?
//
// Static (from the pipeline definition): the check activities (names such as
// chk_*, Check*Dependency*, plus Validation, Until and Fail), what they read (the
// Lookup query's tables, the GetMetadata dataset and fields, the stored
// procedure), their dependsOn order, and an Execute Pipeline with
// waitOnCompletion.
//
// Dynamic (when a run id is given): the Lookup output that made the condition
// false (row count and the first row's column names; values only when they look
// like a status or a date), and the Fail message.
//
// Mapping the checked thing to the upstream pipeline and its status today is the
// Map's job (Phase R3), not this recipe's.

var (
	checkNameRe = regexp.MustCompile(`(?i)^(chk|check|dep|dependency|wait)`)
	fromJoinRe  = regexp.MustCompile(`(?i)\b(?:from|join)\s+((?:\[[^\]]+\]|[A-Za-z0-9_#@$])+(?:\.(?:\[[^\]]+\]|[A-Za-z0-9_#@$])+)*)`)
	statusValRe = regexp.MustCompile(`(?i)^(ok|success|succeeded|failed|error|ready|done|running|pending|not[-_ ]?ready|complete|completed|true|false)$`)
	dateValRe   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}`)
)

// showPipeline reads one pipeline definition through the ARM fast path (or az).
func (c *recipeCall) showPipeline(ctx context.Context, name string) (*obj, error) {
	data, err := c.call(ctx, armReq{Method: "GET", Path: c.fpath() + "/pipelines/" + url.PathEscape(name)},
		append([]string{"datafactory", "pipeline", "show", "--name", name}, c.factoryArgs()...)...)
	if err != nil {
		return nil, err
	}
	rows, _, err := azRows(data)
	if err != nil || len(rows) == 0 {
		return nil, errors.New("adf.pipeline: no such pipeline")
	}
	return rows[0], nil
}

func adfDeps(ctx context.Context, c *recipeCall) (*Table, error) {
	def, err := c.showPipeline(ctx, c.p["pipeline"])
	if err != nil {
		return nil, err
	}
	acts, _ := firstPath(def, "activities", "properties.activities").([]any)

	// The run's activity results, by name, when a run was given.
	runAct := map[string]whyActivity{}
	if id := c.p["run"]; id != "" {
		if strings.HasPrefix(id, "#") {
			full, err := c.s.ctx.expandID(id)
			if err != nil {
				return nil, err
			}
			id = full
		}
		f := newArmWhyFetcher(c, id, nil)
		from, to, err := f.Run(ctx, id)
		if err != nil {
			return nil, err
		}
		ras, err := f.Activities(ctx, id, from, to)
		if err != nil {
			return nil, err
		}
		for _, a := range ras {
			if _, dup := runAct[a.Activity]; !dup {
				runAct[a.Activity] = a
			}
		}
	}

	t := &Table{Cols: []string{"activity", "type", "check", "after", "reads", "status", "detail"}, Rows: [][]any{}}
	for _, v := range acts {
		a, ok := v.(*obj)
		if !ok {
			continue
		}
		name, typ := str(a.vals["name"]), str(a.vals["type"])
		after := dependsOnNames(a)
		check := checkNameRe.MatchString(name) || typ == "Validation" || typ == "Until" || typ == "Fail"
		reads, waits := depReads(a)
		ra, hasRun := runAct[name]
		if !check && waits == "" && (!hasRun || ra.Status != "Failed") {
			continue
		}
		status, detail := "", ""
		if hasRun {
			status = ra.Status
			detail = depRunDetail(typ, ra)
		}
		if waits != "" {
			detail = strings.TrimSpace("waits " + waits + "; " + detail)
		}
		t.Rows = append(t.Rows, []any{name, typ, yesNo(check), strings.Join(after, ","), reads, status, detail})
	}
	sortTable(t, "activity")
	return t, nil
}

func dependsOnNames(a *obj) []string {
	var out []string
	arr, _ := a.vals["dependsOn"].([]any)
	for _, d := range arr {
		if o, ok := d.(*obj); ok {
			if n := str(o.vals["activity"]); n != "" {
				out = append(out, n)
			}
		}
	}
	return out
}

// depReads says what a check activity reads, and what it waits for.
func depReads(a *obj) (reads, waits string) {
	var parts []string
	switch str(a.vals["type"]) {
	case "Lookup":
		for _, k := range []string{"sqlReaderQuery", "query"} {
			if q := findString(a, k, 3); q != "" {
				parts = append(parts, "query "+tablesIn(q))
				break
			}
		}
		parts = append(parts, datasetRefs(a)...)
	case "GetMetadata":
		parts = append(parts, datasetRefs(a)...)
		if fl, ok := findValue(a, "fieldList", 3).([]any); ok {
			var fields []string
			for _, f := range fl {
				if s, ok := f.(string); ok {
					fields = append(fields, s)
				}
			}
			if len(fields) > 0 {
				parts = append(parts, "fields "+strings.Join(fields, ","))
			}
		}
	case "StoredProcedure":
		if p := findString(a, "storedProcedureName", 3); p != "" {
			parts = append(parts, "proc "+p)
		}
		if ps := findObj(a, "storedProcedureParameters", 3); ps != nil {
			parts = append(parts, "params "+strings.Join(ps.keys, ","))
		}
	case "ExecutePipeline":
		if po := findObj(a, "pipeline", 4); po != nil {
			parts = append(parts, "child "+str(po.vals["referenceName"]))
		}
		if b, ok := findValue(a, "waitOnCompletion", 3).(bool); ok && b {
			waits = "for the child to finish"
		}
	case "Validation", "Until":
		parts = append(parts, datasetRefs(a)...)
	}
	return shorten(Redact(strings.Join(parts, "; ")), 90), waits
}

func datasetRefs(a *obj) []string {
	var out []string
	arr, _ := a.vals["inputs"].([]any)
	for _, e := range arr {
		if o, ok := e.(*obj); ok {
			if n := str(o.vals["referenceName"]); n != "" {
				out = append(out, "ds "+n)
			}
		}
	}
	return out
}

// tablesIn lists the tables a SQL text reads, after FROM and JOIN.
func tablesIn(q string) string {
	var out []string
	seen := map[string]bool{}
	for _, m := range fromJoinRe.FindAllStringSubmatch(q, -1) {
		n := strings.TrimSpace(m[1])
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return "(no table read)"
	}
	return shorten(strings.Join(out, ","), 60)
}

// depRunDetail is what the run adds: the Lookup row, the Fail message, the child run.
func depRunDetail(typ string, ra whyActivity) string {
	switch typ {
	case "Lookup":
		return lookupDetail(ra.Output)
	case "ExecutePipeline":
		if id := firstString(ra.Output, "pipelineRunId"); id != "" {
			return "child " + shorten(id, 40)
		}
	case "Fail", "Validation", "Until":
		if ra.ErrorMessage != "" {
			return "msg " + shorten(RedactTrace(ra.ErrorMessage), 120)
		}
	}
	if ra.ErrorMessage != "" {
		return "msg " + shorten(RedactTrace(ra.ErrorMessage), 120)
	}
	return ""
}

// lookupDetail summarizes a Lookup output without sending data values: the row
// count, the first row's column names, and a value only when it is a status or
// a date.
func lookupDetail(o *obj) string {
	if o == nil {
		return ""
	}
	var parts []string
	count := ""
	for _, k := range []string{"count", "rowsRead"} {
		if v := o.vals[k]; v != nil {
			count = fmt.Sprint(v)
			break
		}
	}
	var first *obj
	if arr, ok := o.vals["result"].([]any); ok {
		if count == "" {
			count = fmt.Sprint(len(arr))
		}
		if len(arr) > 0 {
			first, _ = arr[0].(*obj)
		}
	}
	if first == nil {
		first = findObj(o, "firstRow", 3)
	}
	if count != "" {
		parts = append(parts, "rows "+count)
	}
	if first != nil {
		cols := first.keys
		if len(cols) > 8 {
			cols = append(append([]string(nil), cols[:8]...), "…")
		}
		parts = append(parts, "cols "+strings.Join(cols, ","))
		var vals []string
		for _, k := range first.keys {
			v := str(first.vals[k])
			if v != "" && (statusValRe.MatchString(v) || dateValRe.MatchString(v)) {
				vals = append(vals, k+"="+shorten(v, 24))
			}
			if len(vals) == 3 {
				break
			}
		}
		if len(vals) > 0 {
			parts = append(parts, strings.Join(vals, " "))
		}
	}
	return shorten(strings.Join(parts, "; "), 160)
}
