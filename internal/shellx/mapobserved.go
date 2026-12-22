package shellx

import (
	"context"
	"strings"
)

// weakStore says whether a store key is too weak to be a map node: a bare SQL
// query (may hold literals) or a raw path.
func weakStore(s string) bool {
	return strings.HasPrefix(s, "sql-query:") || strings.HasPrefix(s, "path:")
}

// map.observed: what really ran in the window, as data-first edges. For the
// activity runs of the last day it resolves the source and the sink (the same
// extraction the why walker uses, so parameters are filled in) and sends one
// deduplicated row per from -> to pair. Raw JSON, column names and values never
// cross the link.
//
// A run that cannot be read is skipped, not fatal: one broken run must not cost
// the whole harvest. The first 10 runs are walked; more sets "more".
func mapObserved(ctx context.Context, c *recipeCall) (*Table, error) {
	runs, more, err := c.runs(ctx)
	if err != nil {
		return nil, err
	}
	if more {
		c.more = true
	}
	t := &Table{Cols: []string{"from", "to", "kind", "src", "conf", "run"}, Rows: [][]any{}}
	seen := map[string]bool{}
	walked := 0
	for _, run := range runs {
		if walked >= 10 {
			c.more = true
			break
		}
		id := str(run.vals["runId"])
		if id == "" {
			continue
		}
		walked++
		f := newArmWhyFetcher(c, id, run)
		from, to, err := f.Run(ctx, id)
		if err != nil {
			continue
		}
		acts, err := f.Activities(ctx, id, from, to)
		if err != nil {
			continue
		}
		for _, a := range acts {
			// Only a copy's resolved source/sink is trusted so far: other
			// activity types do not have that shape.
			if a.Type != "Copy" {
				continue
			}
			in, out := extractResources(a)
			if in.Store == "" || out.Store == "" || in.Store == out.Store {
				continue
			}
			// Never put literals or a raw path in a map key.
			if weakStore(in.Store) || weakStore(out.Store) {
				continue
			}
			key := in.Store + "|reads|" + out.Store
			if seen[key] {
				continue
			}
			seen[key] = true
			t.Rows = append(t.Rows, []any{in.Store, out.Store, "reads", "run", "high", c.s.ctx.Short(id)})
		}
	}
	return t, nil
}
