package shellx

import (
	"context"
	"errors"
	"fmt"
)

// adf.copy: what one copy activity read and wrote, from its activity run's
// input and output. Column names and data values are never sent: mappings are
// only counted, and the resolved source and sink are the short store keys.
func adfCopy(ctx context.Context, c *recipeCall) (*Table, error) {
	run, err := c.showRun(ctx)
	if err != nil {
		return nil, err
	}
	f := newArmWhyFetcher(c, c.p["id"], run)
	from, to, err := f.Run(ctx, c.p["id"])
	if err != nil {
		return nil, err
	}
	acts, err := f.Activities(ctx, c.p["id"], from, to)
	if err != nil {
		return nil, err
	}
	want := c.p["activity"]
	var picked *whyActivity
	var copies []whyActivity
	for i := range acts {
		if acts[i].Type == "Copy" {
			copies = append(copies, acts[i])
		}
	}
	switch {
	case want != "":
		for i := range copies {
			if copies[i].Activity == want {
				picked = &copies[i]
				break
			}
		}
	case len(copies) == 1:
		picked = &copies[0]
	}
	if picked == nil {
		switch {
		case want != "":
			return nil, fmt.Errorf("adf.copy: no Copy activity named %q in that run", shorten(want, 40))
		case len(copies) > 1:
			var names []string
			for _, a := range copies {
				names = append(names, a.Activity)
			}
			return nil, fmt.Errorf("adf.copy: more than one Copy activity (%s): name one", shorten(joinNames(names), 100))
		default:
			return nil, errors.New("adf.copy: that run has no Copy activity")
		}
	}

	t := &Table{Cols: []string{"key", "value"}, Rows: [][]any{}}
	add := func(k string, v any) {
		if v != nil && v != "" {
			t.Rows = append(t.Rows, []any{k, v})
		}
	}
	add("activity", picked.Activity)
	add("type", picked.Type)
	add("status", picked.Status)
	add("start", picked.Start.UTC().Format("2006-01-02T15:04:05Z"))
	add("s", (picked.DurationMS+500)/1000)
	add("code", picked.ErrorCode)
	if picked.ErrorMessage != "" {
		add("err", shorten(RedactTrace(picked.ErrorMessage), 240))
	}

	out := picked.Output
	for _, k := range []string{"dataRead", "dataWritten", "rowsRead", "rowsCopied", "rowsSkipped", "filesRead", "filesWritten"} {
		add(k, getPath(out, k))
	}
	for _, k := range []string{"copyDuration", "throughput", "effectiveIntegrationRuntime", "usedDataIntegrationUnits", "usedParallelCopies", "sourcePeakConnections", "sinkPeakConnections"} {
		add(k, getPath(out, k))
	}
	// executionDetails holds the durations and the integration runtime.
	if details, ok := getPath(out, "executionDetails").([]any); ok && len(details) > 0 {
		if d, ok := details[0].(*obj); ok {
			add("ir", firstString(d, "integrationRuntime", "effectiveIntegrationRuntime.name"))
			if dd, ok := d.vals["detailedDurations"].(*obj); ok {
				add("queue_s", getPath(dd, "queuingDuration"))
				add("ttfb_s", getPath(dd, "timeToFirstByte"))
				add("transfer_s", getPath(dd, "transferDuration"))
			}
		}
	}

	in := picked.Input
	if src := findObj(in, "source", 4); src != nil {
		add("src_type", str(src.vals["type"]))
	}
	if snk := findObj(in, "sink", 4); snk != nil {
		add("sink_type", str(snk.vals["type"]))
	}
	add("pre_copy_script", yesNo(findString(in, "preCopyScript", 3) != ""))
	if n, ok := countMappings(in); ok {
		add("mappings", n)
	}
	inRes, outRes := extractResources(*picked)
	add("from", inRes.display())
	add("to", outRes.display())
	return t, nil
}

// countMappings counts the column mappings an input lists, without their names.
func countMappings(in *obj) (int, bool) {
	for _, k := range []string{"mappings", "columnMappings", "translator"} {
		if v := findObj(in, k, 4); v != nil {
			if arr, ok := v.vals["columnMappings"].([]any); ok {
				return len(arr), true
			}
		}
		if arr, ok := findValue(in, k, 4).([]any); ok {
			return len(arr), true
		}
	}
	return 0, false
}

// findValue finds the first value stored under key, depth-limited.
func findValue(v any, key string, depth int) any {
	if depth < 0 {
		return nil
	}
	switch x := v.(type) {
	case *obj:
		if x == nil {
			return nil
		}
		if val, ok := x.vals[key]; ok {
			return val
		}
		for _, k := range x.keys {
			if val := findValue(x.vals[k], key, depth-1); val != nil {
				return val
			}
		}
	case []any:
		for _, e := range x {
			if val := findValue(e, key, depth-1); val != nil {
				return val
			}
		}
	}
	return nil
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func joinNames(names []string) string {
	s := ""
	for i, n := range names {
		if i > 0 {
			s += ", "
		}
		s += n
	}
	return s
}
