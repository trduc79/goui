package shellx

import (
	"context"
	"fmt"
	"strings"

	"goui/internal/shellx/radar"
)

// RadarJobs adapts the helper's recipes to the watch runner: each job runs the
// same read-only recipe an interactive call would (same allowlists, redaction,
// caps and audit) and turns its compact table into watch events.
type RadarJobs struct {
	S *Service
}

// radarCall is the recipeCall of a recipe run from inside the helper: it binds
// the arguments and resolves the context values, like Recipe does, without the
// link shaping.
func (s *Service) radarCall(name string, args []string) (*recipe, *recipeCall, error) {
	r := findRecipe(name)
	if r == nil {
		return nil, nil, unknownRecipe(name)
	}
	p, err := bindRecipe(r, args)
	if err != nil {
		return nil, nil, err
	}
	c := &recipeCall{s: s, ent: &auditEntry{Op: "recipe", Family: "az", Verb: name}, p: p, now: s.clock()}
	for _, need := range r.Needs {
		v := p[need]
		if v == "" {
			v, _ = s.ctx.Get(need)
		}
		if v == "" {
			return nil, nil, fmt.Errorf("%s needs %s", name, need)
		}
		if need == "rg" {
			c.rg = v
		} else {
			c.df = v
		}
	}
	if id, ok := p["id"]; ok && strings.HasPrefix(id, "#") {
		full, err := s.ctx.expandID(id)
		if err != nil {
			return nil, nil, err
		}
		c.p["id"] = full
	}
	return r, c, nil
}

func (j *RadarJobs) run(ctx context.Context, name string, args ...string) (*Table, error) {
	r, c, err := j.S.radarCall(name, args)
	if err != nil {
		return nil, err
	}
	return r.run(ctx, c)
}

// Run executes one watch job.
func (j *RadarJobs) Run(ctx context.Context, job string) ([]radar.JobResult, error) {
	switch job {
	case radar.JobFailures:
		tt, err := j.run(ctx, "adf.failures")
		if err != nil {
			return nil, err
		}
		var out []radar.JobResult
		for _, row := range tt.Rows {
			out = append(out, radar.JobResult{Kind: "failure", Ref: fmt.Sprint(row[1]),
				Line: shorten(fmt.Sprintf("%v %v %v", row[0], row[3], row[6]), 200)})
		}
		return out, nil
	case radar.JobRuns:
		tt, err := j.run(ctx, "adf.runs", "since=1h")
		if err != nil {
			return nil, err
		}
		var out []radar.JobResult
		for _, row := range tt.Rows {
			out = append(out, radar.JobResult{Kind: "run", Ref: fmt.Sprint(row[4]),
				Line: shorten(fmt.Sprintf("%v %v", row[0], row[1]), 200)})
		}
		return out, nil
	case radar.JobDbx:
		tt, err := j.run(ctx, "dbx.runs", "since=24h")
		if err != nil {
			return nil, err
		}
		var out []radar.JobResult
		for _, row := range tt.Rows {
			out = append(out, radar.JobResult{Kind: "run", Ref: fmt.Sprint(row[1]),
				Line: shorten(fmt.Sprintf("%v %v %v", row[0], row[2], row[3]), 200)})
		}
		return out, nil
	case radar.JobMap:
		tt, err := j.run(ctx, "map.adf")
		if err != nil {
			return nil, err
		}
		var out []radar.JobResult
		for _, row := range tt.Rows {
			out = append(out, radar.JobResult{Kind: "map", Ref: fmt.Sprint(row[2]),
				Line: shorten(fmt.Sprintf("%v %v", row[0], row[1]), 200)})
		}
		return out, nil
	case radar.JobPbi:
		tt, err := j.run(ctx, "map.pbi")
		if err != nil {
			return nil, err
		}
		var out []radar.JobResult
		for _, row := range tt.Rows {
			out = append(out, radar.JobResult{Kind: "map", Ref: fmt.Sprint(row[0]),
				Line: shorten(fmt.Sprintf("%v %v", row[2], row[6]), 200)})
		}
		return out, nil
	}
	return nil, fmt.Errorf("dbx: unknown watch job %q", job)
}
