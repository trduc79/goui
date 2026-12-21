package shellx

import (
	"context"
	"strings"
)

// map.adf: the ADF objects as compact node records with a hash each, so the
// host can sync only what changed (the -changed option drops unchanged rows
// between identical calls). Pipeline rows also carry the child pipelines they
// call and the datasets they touch; the host turns those into calls and
// reads/writes edges. The raw ADF JSON never crosses the link.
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
	t := &Table{Cols: []string{"kind", "name", "node", "hash", "calls", "datasets"}, Rows: [][]any{}}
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
			var calls, datasets []string
			if l.kind == "pipeline" {
				calls, datasets = pipelineRefs(o)
			}
			rec := strings.Join([]string{l.kind, name, strings.Join(calls, ","), strings.Join(datasets, ",")}, "|")
			t.Rows = append(t.Rows, []any{
				l.kind, name, "adf:" + c.df + "/" + nodeKind(l.kind) + ":" + name, sha(rec)[:8],
				strings.Join(calls, ","), strings.Join(datasets, ","),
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

// pipelineRefs lists what a pipeline definition calls and which datasets its
// activities touch.
func pipelineRefs(o *obj) (calls, datasets []string) {
	acts, _ := firstPath(o, "activities", "properties.activities").([]any)
	for _, e := range acts {
		a, ok := e.(*obj)
		if !ok {
			continue
		}
		if str(a.vals["type"]) == "ExecutePipeline" {
			if po := findObj(a, "pipeline", 4); po != nil {
				if n := str(po.vals["referenceName"]); n != "" {
					calls = appendUnique(calls, n)
				}
			}
		}
		for _, ref := range []string{"inputs", "outputs"} {
			arr, _ := a.vals[ref].([]any)
			for _, d := range arr {
				if do, ok := d.(*obj); ok {
					if n := str(do.vals["referenceName"]); n != "" {
						datasets = appendUnique(datasets, n)
					}
				}
			}
		}
	}
	return calls, datasets
}

func appendUnique(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}
