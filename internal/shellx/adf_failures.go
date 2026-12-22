package shellx

import (
	"context"
)

// adf.failures: the day's top-level failures with their root cause, one row
// each. A run started by another run (a child of Execute Pipeline) is left out:
// its failure is part of its parent's chain and adf.why shows it there.
//
// A failure is "recovered" only when a later successful run in the same
// run group is the latest one. A new scheduled run may process a different
// period, so it cannot establish that the earlier failure was fixed.

// maxWhyWalks is how many failed runs one adf.failures call walks.
const maxWhyWalks = 10

type failureRun struct {
	pipeline string
	runID    string
	group    string
	start    string
	status   string
	latest   bool
	top      bool
	o        *obj
}

func adfFailures(ctx context.Context, c *recipeCall) (*Table, error) {
	return adfFailuresWith(ctx, c, nil, nil)
}

// adfFailuresWith lets the watch use the same walk as the interactive list.
// The callback runs only for top-level failures, after their chain is known.
func adfFailuresWith(ctx context.Context, c *recipeCall, skip func(failureRun, string) bool, visit func(failureRun, *whyWalker, string) error) (*Table, error) {
	rows, more, err := c.runs(ctx)
	if err != nil {
		return nil, err
	}
	runs := make([]failureRun, 0, len(rows))
	for _, o := range rows {
		typ := str(getPath(o, "invokedBy.invokedByType"))
		latest, _ := o.vals["isLatest"].(bool)
		runs = append(runs, failureRun{
			pipeline: str(o.vals["pipelineName"]),
			runID:    str(o.vals["runId"]),
			group:    str(o.vals["runGroupId"]),
			start:    str(o.vals["runStart"]),
			status:   str(o.vals["status"]),
			latest:   latest,
			top:      typ != "PipelineActivity",
			o:        o,
		})
	}
	t := &Table{Cols: []string{"pipeline", "run", "start", "root", "cat", "sig", "state"}, Rows: [][]any{}}
	walked := 0
	for _, r := range runs {
		if !r.top || r.status != "Failed" {
			continue
		}
		state := "failed"
		for _, o := range runs {
			if r.group != "" && o.group == r.group && o.pipeline == r.pipeline && o.start > r.start && o.status == "Succeeded" && o.latest {
				state = "recovered"
				break
			}
		}
		if skip != nil && skip(r, state) {
			continue
		}
		if walked >= maxWhyWalks {
			c.more = true
			break
		}
		walked++
		root, cat, sig := "?", "", ""
		f := newArmWhyFetcher(c, r.runID, r.o)
		w := newWhyWalker(f, c.s.rules, c.s.ctx.Short)
		walkErr := w.Walk(ctx, r.runID)
		if walkErr == nil {
			for i := len(w.steps) - 1; i >= 0; i-- {
				if w.steps[i].Cat != "" {
					root = w.steps[i].Pipeline + "/" + w.steps[i].Activity
					cat, sig = w.steps[i].Cat, w.steps[i].Sig
					break
				}
			}
		}
		if visit != nil {
			if walkErr != nil {
				return nil, walkErr
			}
			if err := visit(r, w, state); err != nil {
				return nil, err
			}
		}
		t.Rows = append(t.Rows, []any{r.pipeline, r.runID, r.start, root, cat, sig, state})
	}
	sortTable(t, "-start")
	if more {
		c.more = true
	}
	return t, nil
}
