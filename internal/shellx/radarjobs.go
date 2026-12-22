package shellx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"goui/internal/shellx/radar"
)

// RadarJobs adapts the helper's recipes to the watch runner: each job runs the
// same read-only recipe an interactive call would (same allowlists, redaction,
// caps and audit) and turns its compact table into watch events.
type RadarJobs struct {
	S          *Service
	PerFailure int
	PerHour    int
	seen       map[string]string
	hour       int64
	used       int
}

// radarCall is the recipeCall of a recipe run from inside the helper: it binds
// the arguments and resolves the context values, like Recipe does, without the
// link shaping.
func (s *Service) radarCall(name string, args []string) (*recipe, *recipeCall, error) {
	r := findRecipe(name)
	if r == nil {
		return nil, nil, unknownRecipe(name)
	}
	if strings.HasPrefix(name, "adf.") || strings.HasPrefix(name, "blob.") || strings.HasPrefix(name, "map.") {
		if !s.cfg.Has("az") {
			return nil, nil, errors.New(name + " needs the az family")
		}
	}
	if (strings.HasPrefix(name, "sql.") || strings.HasPrefix(name, "ssis.") || name == "map.sql") && !s.cfg.Has("sql") {
		return nil, nil, errors.New(name + " needs the sql family")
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
	start := time.Now()
	t, err := r.run(ctx, c)
	c.ent.MS = time.Since(start).Milliseconds()
	if err != nil {
		c.ent.Err = shorten(Redact(err.Error()), 200)
	}
	j.S.audit.write(*c.ent)
	return t, err
}

// Run executes one watch job.
func (j *RadarJobs) Run(ctx context.Context, job string) ([]radar.JobResult, error) {
	switch job {
	case radar.JobFailures:
		_, c, err := j.S.radarCall("adf.failures", nil)
		if err != nil {
			return nil, err
		}
		var out []radar.JobResult
		if j.seen == nil {
			j.seen = map[string]string{}
		}
		start := time.Now()
		_, err = adfFailuresWith(ctx, c, func(fr failureRun, state string) bool {
			return j.seen[fr.runID] == state
		}, func(fr failureRun, w *whyWalker, state string) error {
			if state == "recovered" && j.seen[fr.runID] == "failed" {
				out = append(out, radar.JobResult{Kind: "recovered", Ref: fr.runID, Line: Redact(fr.pipeline)})
			} else {
				packet, err := j.failurePacket(ctx, fr, w, state, c.now)
				if err != nil {
					return err
				}
				out = append(out, radar.JobResult{Kind: "packet", Ref: fr.runID, Line: packet})
			}
			return nil
		})
		c.ent.MS = time.Since(start).Milliseconds()
		if err != nil {
			c.ent.Err = shorten(Redact(err.Error()), 200)
		}

		j.S.audit.write(*c.ent)
		return out, err
	case radar.JobRuns:
		tt, err := j.run(ctx, "adf.runs", "since=1h")
		if err != nil {
			return nil, err
		}
		var out []radar.JobResult
		for _, row := range tt.Rows {
			df, _ := j.S.ctx.Get("df")
			event, err := runJobResult("adf:"+df+"/pl:"+fmt.Sprint(row[0]), fmt.Sprint(row[4]),
				fmt.Sprint(row[1]), row[2], row[3])
			if err != nil {
				return nil, err
			}
			out = append(out, event)
		}
		return out, nil
	case radar.JobDbx:
		tt, err := j.run(ctx, "dbx.runs", "since=24h")
		if err != nil {
			return nil, err
		}
		var out []radar.JobResult
		for _, row := range tt.Rows {
			ws, _ := j.S.ctx.Get("ws")
			if ws == "" {
				ws = "prod" // the same default as dbxRunner
			}
			event, err := runJobResult("dbx:"+ws+"/job:"+fmt.Sprint(row[0]), fmt.Sprint(row[1]),
				dbxRunStatus(fmt.Sprint(row[2]), fmt.Sprint(row[3])), row[4], row[5])
			if err != nil {
				return nil, err
			}
			out = append(out, event)
		}
		return out, nil
	case radar.JobMap:
		tt, err := j.run(ctx, "map.adf")
		if err != nil {
			return nil, err
		}
		var out []radar.JobResult
		for _, row := range tt.Rows {
			event, err := mapJobResult("adf", tt.Cols, row)
			if err != nil {
				return nil, err
			}
			out = append(out, event)
		}
		return out, nil
	case radar.JobPbi:
		tt, err := j.run(ctx, "map.pbi")
		if err != nil {
			return nil, err
		}
		var out []radar.JobResult
		for _, row := range tt.Rows {
			event, err := mapJobResult("observed", tt.Cols, row)
			if err != nil {
				return nil, err
			}
			out = append(out, event)
		}
		return out, nil
	}
	return nil, fmt.Errorf("dbx: unknown watch job %q", job)
}

func dbxRunStatus(life, result string) string {
	switch strings.ToUpper(result) {
	case "SUCCESS":
		return "Succeeded"
	case "FAILED", "TIMEDOUT":
		return "Failed"
	case "CANCELED":
		return "Cancelled"
	}
	if strings.EqualFold(life, "RUNNING") || strings.EqualFold(life, "PENDING") {
		return "Running"
	}
	return ""
}

func runJobResult(node, id, status string, start, duration any) (radar.JobResult, error) {
	at, ok := parseAzTime(fmt.Sprint(start))
	if node == "" || id == "" || id == "<nil>" || len(id) > 128 || !ok {
		return radar.JobResult{}, fmt.Errorf("radar run: missing node, id or start time")
	}
	if status == "InProgress" {
		status = "Running"
	}
	switch status {
	case "Succeeded", "Failed", "Cancelled", "Running":
	default:
		return radar.JobResult{}, fmt.Errorf("radar run %s: unknown status %q", id, status)
	}
	seconds, err := strconv.ParseFloat(fmt.Sprint(duration), 64)
	if err != nil && duration != nil {
		return radar.JobResult{}, fmt.Errorf("radar run %s: invalid duration: %w", id, err)
	}
	if seconds < 0 {
		return radar.JobResult{}, fmt.Errorf("radar run %s: negative duration", id)
	}
	run := struct {
		ID     string    `json:"id"`
		Node   string    `json:"node"`
		Start  time.Time `json:"start"`
		End    time.Time `json:"end,omitempty"`
		Status string    `json:"status"`
	}{ID: id, Node: Redact(node), Start: at, Status: status}
	if status != "Running" && seconds > 0 {
		run.End = at.Add(time.Duration(seconds * float64(time.Second)))
	}
	b, err := json.Marshal(run)
	if err != nil {
		return radar.JobResult{}, err
	}
	if len(b) > 1300 {
		return radar.JobResult{}, fmt.Errorf("radar run %s: event is larger than 1300 bytes", id)
	}
	return radar.JobResult{Kind: "run", Ref: id, Line: string(b)}, nil
}

func mapJobResult(kind string, cols []string, row []any) (radar.JobResult, error) {
	if len(cols) != len(row) {
		return radar.JobResult{}, fmt.Errorf("map %s: row has %d cells for %d columns", kind, len(row), len(cols))
	}
	data := make(map[string]string, len(cols))
	for i, cell := range row {
		if cell != nil {
			data[cols[i]] = Redact(fmt.Sprint(cell))
		}
	}
	ref := data["node"]
	if kind == "observed" {
		ref = data["from"]
	}
	if ref == "" || len(ref) > 128 {
		return radar.JobResult{}, fmt.Errorf("map %s: invalid node identifier", kind)
	}
	b, err := json.Marshal(struct {
		Kind string            `json:"kind"`
		Row  map[string]string `json:"row"`
	}{kind, data})
	if err != nil {
		return radar.JobResult{}, err
	}
	if len(b) > 1300 {
		return radar.JobResult{}, fmt.Errorf("map %s: event is larger than 1300 bytes", kind)
	}
	return radar.JobResult{Kind: "map", Ref: ref, Line: string(b)}, nil
}

// Delivered advances the in-memory cursor only after the sink wrote the
// event. A failed disk write can then be retried on the next watch tick.
func (j *RadarJobs) Delivered(e radar.Event) {
	if j.seen == nil {
		j.seen = map[string]string{}
	}
	switch e.Kind {
	case "packet":
		var p failurePacket
		if json.Unmarshal([]byte(e.Line), &p) == nil {
			j.seen[e.Ref] = p.State
		}
	case "recovered":
		j.seen[e.Ref] = "recovered"
	}
}
