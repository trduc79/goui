package shellx

import (
	"context"
)

// adf.failures: the day's top-level failures with their root cause, one row
// each. A run started by another run (a child of Execute Pipeline) is left out:
// its failure is part of its parent's chain and adf.why shows it there.
//
// A failure is "recovered" when a later run of the same pipeline succeeded and
// is the latest one: a rerun or the next scheduled run fixed it. The runs query
// is the only call besides the why walk of each failed run, which is capped.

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
		if walked >= maxWhyWalks {
			c.more = true
			break
		}
		walked++
		root, cat, sig := "?", "", ""
		f := newArmWhyFetcher(c, r.runID, r.o)
		w := newWhyWalker(f, DefaultRules(), c.s.ctx.Short)
		if err := w.Walk(ctx, r.runID); err == nil {
			for i := len(w.steps) - 1; i >= 0; i-- {
				if w.steps[i].Cat != "" {
					root = w.steps[i].Pipeline + "/" + w.steps[i].Activity
					cat, sig = w.steps[i].Cat, w.steps[i].Sig
					break
				}
			}
		}
		state := "failed"
		for _, o := range runs {
			if o.pipeline == r.pipeline && o.start > r.start && o.status == "Succeeded" && o.latest {
				state = "recovered"
				break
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
