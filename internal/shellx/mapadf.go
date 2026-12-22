package shellx

import (
	"context"
	"strings"
)

// map.adf: the ADF objects as compact node records with a hash each, so the
// host can sync only what changed (the -changed option drops unchanged rows
// between identical calls). Pipeline rows also carry the child pipelines they
// call and the datasets they read and write; the host creates directed
// edges. The raw ADF JSON never crosses the link.
func mapADF(ctx context.Context, c *recipeCall) (*Table, error) {
	lists := []struct {
		kind, path string
		cmd        []string
	}{
		{"pipeline", "/pipelines", []string{"datafactory", "pipeline", "list"}},
		{"dataset", "/datasets", []string{"datafactory", "dataset", "list"}},
		{"linked", "/linkedservices", []string{"datafactory", "linked-service", "list"}},
		{"trigger", "/triggers", []string{"datafactory", "trigger", "list"}},
	}
	t := &Table{Cols: []string{"kind", "name", "node", "hash", "calls", "datasets", "reads", "writes"}, Rows: [][]any{}}
	for _, l := range lists {
		data, err := c.call(ctx, armReq{Method: "GET", Path: c.fpath() + l.path}, append(l.cmd, c.factoryArgs()...)...)
		if err != nil {
			return nil, err
		}
		rows, _, err := azRows(data)
		if err != nil {
			return nil, err
		}
		for _, o := range rows {
			name := str(o.vals["name"])
			if name == "" {
				continue
			}
			var calls, reads, writes []string
			if l.kind == "pipeline" {
				calls, reads, writes = pipelineRefs(o)
			}
			datasets := append([]string(nil), reads...)
			for _, ds := range writes {
				datasets = appendUnique(datasets, ds)
			}
			rec := strings.Join([]string{l.kind, name, strings.Join(calls, ","), strings.Join(reads, ","), strings.Join(writes, ",")}, "|")
			t.Rows = append(t.Rows, []any{
				l.kind, name, "adf:" + c.df + "/" + nodeKind(l.kind) + ":" + name, sha(rec)[:8],
				strings.Join(calls, ","), strings.Join(datasets, ","),
				strings.Join(reads, ","), strings.Join(writes, ","),
			})
		}
	}
	sortTable(t, "name")
	sortTable(t, "kind")
	return t, nil
}

// nodeKind is the short map key prefix of an ADF object kind.
func nodeKind(kind string) string {
	switch kind {
	case "pipeline":
		return "pl"
	case "dataset":
		return "ds"
	case "linked":
		return "ls"
	case "trigger":
		return "tr"
	}
	return kind
}

// pipelineRefs visits activities inside containers as well as top-level ones.
func pipelineRefs(o *obj) (calls, reads, writes []string) {
	acts, _ := firstPath(o, "activities", "properties.activities").([]any)
	var visit func([]any, int)
	visit = func(activities []any, depth int) {
		if depth > maxWhyDepth {
			return
		}
		for _, e := range activities {
			a, ok := e.(*obj)
			if !ok {
				continue
			}
			if str(a.vals["type"]) == "ExecutePipeline" {
				if po := findObj(a, "pipeline", 4); po != nil {
					if n := str(po.vals["referenceName"]); n != "" && !strings.HasPrefix(n, "@") {
						calls = appendUnique(calls, n)
					}
				}
			}
			for _, ref := range []string{"inputs", "outputs"} {
				arr, _ := a.vals[ref].([]any)
				for _, d := range arr {
					if do, ok := d.(*obj); ok {
						if n := str(do.vals["referenceName"]); n != "" && !strings.HasPrefix(n, "@") {
							if ref == "inputs" {
								reads = appendUnique(reads, n)
							} else {
								writes = appendUnique(writes, n)
							}
						}
					}
				}
			}
			props, _ := a.vals["typeProperties"].(*obj)
			if props == nil {
				continue
			}
			for _, key := range []string{"activities", "ifTrueActivities", "ifFalseActivities", "defaultActivities"} {
				nested, _ := props.vals[key].([]any)
				visit(nested, depth+1)
			}
			cases, _ := props.vals["cases"].([]any)
			for _, item := range cases {
				if one, ok := item.(*obj); ok {
					nested, _ := one.vals["activities"].([]any)
					visit(nested, depth+1)
				}
			}
		}
	}
	visit(acts, 0)
	return calls, reads, writes
}

func appendUnique(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}
