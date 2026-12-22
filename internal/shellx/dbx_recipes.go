package shellx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// The dbx.* recipes (docs/plan-radar.md 5.5.3): compact answers read from the
// Databricks CLI through DbxRunner. They parse the CLI's JSON with the same
// ordered reader as the other families and never send a token, a query string
// or a notebook output.

// dbxRows turns the CLI's JSON into objects under a key ("runs", "jobs"), or one
// object when the output is a single record. It also returns the page token.
func dbxRows(data []byte, key string) ([]*obj, string, error) {
	v, err := decodeOrdered(data)
	if err != nil {
		return nil, "", errors.New("dbx: the CLI printed no JSON")
	}
	o, ok := v.(*obj)
	if !ok {
		return nil, "", errors.New("dbx: unexpected CLI output")
	}
	arr, ok := o.vals[key].([]any)
	if !ok {
		return []*obj{o}, "", nil
	}
	var rows []*obj
	for _, e := range arr {
		if x, ok := e.(*obj); ok {
			rows = append(rows, x)
		}
	}
	return rows, str(o.vals["next_page_token"]), nil
}

// valStr is a field as text, numbers included (a run id is a number).
func valStr(o *obj, key string) string {
	if o == nil || o.vals[key] == nil {
		return ""
	}
	if s := str(o.vals[key]); s != "" {
		return s
	}
	return fmt.Sprint(o.vals[key])
}

// msTime turns an epoch-milliseconds field into an ISO time.
func msTime(v any) any {
	if n, ok := v.(interface{ Int64() (int64, error) }); ok {
		if i, err := n.Int64(); err == nil && i > 0 {
			return time.UnixMilli(i).UTC().Format("2006-01-02T15:04:05Z")
		}
	}
	return nil
}

func numOf(v any) int64 {
	if n, ok := v.(interface{ Int64() (int64, error) }); ok {
		i, _ := n.Int64()
		return i
	}
	return 0
}

// runSeconds is the run's duration in seconds (now while it runs).
func runSeconds(run *obj) any {
	start := numOf(run.vals["start_time"])
	if start == 0 {
		return nil
	}
	end := numOf(run.vals["end_time"])
	if end == 0 {
		end = time.Now().UnixMilli()
	}
	return (end - start) / 1000
}

// runState reads a run's or task's state.
func runState(o *obj) (life, result, msg string) {
	return str(getPath(o, "state.life_cycle_state")), str(getPath(o, "state.result_state")), str(getPath(o, "state.state_message"))
}

// traceTail keeps the last n lines of a trace, redacted and cut.
func traceTail(s string, n int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return shorten(RedactTrace(strings.Join(lines, "\n")), 400)
}

// dbxRunner builds the CLI runner for the ws= alias (default prod).
func (c *recipeCall) dbxRunner() (*DbxRunner, error) {
	alias := c.p["ws"]
	if alias == "" {
		alias = "prod"
	}
	p, ok := c.s.cfg.DbxProfiles[alias]
	if !ok {
		return nil, fmt.Errorf("dbx: workspace %q is not configured (set GOUI_DBX_%s_PROFILE in the .env next to goui.exe)", alias, strings.ToUpper(alias))
	}
	return &DbxRunner{Exe: c.s.cfg.DbxExe, Profile: p, Alias: alias, Timeout: c.s.cfg.DbxTimeout, Exec: c.s.dbxExec}, nil
}

// ---- recipe entry points ----

func dbxRunRecipe(ctx context.Context, c *recipeCall) (*Table, error) {
	r, err := c.dbxRunner()
	if err != nil {
		return nil, err
	}
	return dbxRun(ctx, r, os.Environ(), c.p["id"])
}

func dbxRunsRecipe(ctx context.Context, c *recipeCall) (*Table, error) {
	r, err := c.dbxRunner()
	if err != nil {
		return nil, err
	}
	return dbxRuns(ctx, r, os.Environ(), c.sinceDur(), c.p["state"])
}

func dbxJobsRecipe(ctx context.Context, c *recipeCall) (*Table, error) {
	r, err := c.dbxRunner()
	if err != nil {
		return nil, err
	}
	return dbxJobs(ctx, r, os.Environ())
}

func dbxJobRecipe(ctx context.Context, c *recipeCall) (*Table, error) {
	r, err := c.dbxRunner()
	if err != nil {
		return nil, err
	}
	return dbxJob(ctx, r, os.Environ(), c.p["id"])
}

func dbxStatusRecipe(ctx context.Context, c *recipeCall) (*Table, error) {
	r, err := c.dbxRunner()
	if err != nil {
		return nil, err
	}
	return dbxStatus(ctx, r, os.Environ())
}

func dbxHealthRecipe(ctx context.Context, c *recipeCall) (*Table, error) {
	r, err := c.dbxRunner()
	if err != nil {
		return nil, err
	}
	return dbxHealth(ctx, r, os.Environ(), c.sinceDur())
}

// dbxRun is dbx.run: the failed task(s) of a run with their error and trace.
func dbxRun(ctx context.Context, r *DbxRunner, env []string, id string) (*Table, error) {
	res, err := r.Run(ctx, env, []string{"jobs", "get-run", id, "--include-history"})
	if err != nil {
		return nil, err
	}
	v, err := decodeOrdered(res.Stdout)
	run, ok := v.(*obj)
	if err != nil || !ok {
		return nil, errors.New("dbx.run: the CLI printed no run")
	}
	t := &Table{Cols: []string{"key", "value"}, Rows: [][]any{}}
	add := func(k string, v any) {
		if v != nil && fmt.Sprint(v) != "" {
			t.Rows = append(t.Rows, []any{k, v})
		}
	}
	add("job", firstString(run, "run_name"))
	add("job_id", valStr(run, "job_id"))
	add("run", valStr(run, "run_id"))
	life, result, msg := runState(run)
	add("state", life)
	add("result", result)
	add("msg", shorten(Redact(msg), 200))
	add("start", msTime(run.vals["start_time"]))
	add("s", runSeconds(run))
	add("attempt", valStr(run, "attempt_number"))
	add("cluster", firstString(run, "cluster_instance.cluster_id"))

	tasks, _ := run.vals["tasks"].([]any)
	failed := 0
	for _, e := range tasks {
		task, ok := e.(*obj)
		if !ok {
			continue
		}
		_, tr, _ := runState(task)
		if tr == "" || tr == "SUCCESS" {
			continue
		}
		failed++
		add("task", firstString(task, "task_key")+" "+tr)
		tid := valStr(task, "run_id")
		if tid == "" {
			continue
		}
		out, err := r.Run(ctx, env, []string{"jobs", "get-run-output", tid})
		if err != nil {
			continue
		}
		ov, derr := decodeOrdered(out.Stdout)
		oo, ok := ov.(*obj)
		if derr != nil || !ok {
			continue
		}
		add("error", shorten(Redact(str(oo.vals["error"])), 200))
		add("trace", traceTail(str(oo.vals["error_trace"]), 40))
		// notebook_output (dbutils.notebook.exit) is deliberately dropped.
	}
	if failed == 0 && len(tasks) == 0 {
		if cid := firstString(run, "cluster_instance.cluster_id"); cid != "" {
			if cres, err := r.Run(ctx, env, []string{"clusters", "get", cid}); err == nil {
				if cv, derr := decodeOrdered(cres.Stdout); derr == nil {
					if co, ok := cv.(*obj); ok {
						add("cluster_end", shorten(Redact(str(co.vals["termination_reason"])), 120))
					}
				}
			}
		}
	}
	return t, nil
}

// dbxRuns is dbx.runs: the runs of the window, paged, optionally filtered by state.
func dbxRuns(ctx context.Context, r *DbxRunner, env []string, since time.Duration, state string) (*Table, error) {
	from := time.Now().Add(-since).UnixMilli()
	base := []string{"jobs", "list-runs", "--start-time-from", strconv.FormatInt(from, 10), "--limit", "100"}
	t := &Table{Cols: []string{"job", "run", "state", "result", "start", "s", "trigger"}, Rows: [][]any{}}
	token := ""
	for page := 0; page < 5; page++ {
		args := base
		if token != "" {
			args = append(append([]string(nil), base...), "--page-token", token)
		}
		res, err := r.Run(ctx, env, args)
		if err != nil {
			return nil, err
		}
		rows, next, err := dbxRows(res.Stdout, "runs")
		if err != nil {
			return nil, err
		}
		for _, run := range rows {
			life, result, _ := runState(run)
			if state != "" && !strings.EqualFold(state, result) && !strings.EqualFold(state, life) {
				continue
			}
			t.Rows = append(t.Rows, []any{firstString(run, "run_name"), valStr(run, "run_id"), life, result,
				msTime(run.vals["start_time"]), runSeconds(run), firstString(run, "run_type")})
		}
		if next == "" {
			break
		}
		token = next
	}
	sortTable(t, "-start")
	return t, nil
}

// dbxJobs is dbx.jobs: id, name, schedule, task count.
func dbxJobs(ctx context.Context, r *DbxRunner, env []string) (*Table, error) {
	res, err := r.Run(ctx, env, []string{"jobs", "list", "--limit", "100"})
	if err != nil {
		return nil, err
	}
	rows, _, err := dbxRows(res.Stdout, "jobs")
	if err != nil {
		return nil, err
	}
	t := &Table{Cols: []string{"id", "name", "schedule", "tasks"}, Rows: [][]any{}}
	for _, j := range rows {
		set := findObj(j, "settings", 2)
		if set == nil {
			set = j
		}
		tasks, _ := set.vals["tasks"].([]any)
		t.Rows = append(t.Rows, []any{valStr(j, "job_id"), firstString(set, "name"), scheduleOf(set), int64(len(tasks))})
	}
	sortTable(t, "id")
	return t, nil
}

// scheduleOf shows the cron and whether it is paused.
func scheduleOf(set *obj) string {
	sch := findObj(set, "schedule", 2)
	if sch == nil {
		return ""
	}
	q := firstString(sch, "quartz_expression", "cron_expression")
	pause := str(sch.vals["pause_status"])
	if pause == "PAUSED" {
		return q + " (paused)"
	}
	return q
}

// dbxJob is dbx.job: one row per task, with its path and order.
func dbxJob(ctx context.Context, r *DbxRunner, env []string, id string) (*Table, error) {
	res, err := r.Run(ctx, env, []string{"jobs", "get", id})
	if err != nil {
		return nil, err
	}
	v, err := decodeOrdered(res.Stdout)
	j, ok := v.(*obj)
	if err != nil || !ok {
		return nil, errors.New("dbx.job: the CLI printed no job")
	}
	set := findObj(j, "settings", 2)
	if set == nil {
		set = j
	}
	t := &Table{Cols: []string{"task", "type", "path", "after", "cluster"}, Rows: [][]any{}}
	tasks, _ := set.vals["tasks"].([]any)
	for _, e := range tasks {
		task, ok := e.(*obj)
		if !ok {
			continue
		}
		typ, path := taskKind(task)
		var after []string
		if arr, ok := task.vals["depends_on"].([]any); ok {
			for _, d := range arr {
				if o, ok := d.(*obj); ok {
					if k := str(o.vals["task_key"]); k != "" {
						after = append(after, k)
					}
				}
			}
		}
		cluster := firstString(task, "existing_cluster_id")
		if cluster == "" {
			if nc := findObj(task, "new_cluster", 2); nc != nil {
				cluster = "new " + firstString(nc, "spark_version")
			}
		}
		t.Rows = append(t.Rows, []any{firstString(task, "task_key"), typ, path, strings.Join(after, ","), cluster})
	}
	return t, nil
}

// taskKind names a task's type and its code path.
func taskKind(task *obj) (typ, path string) {
	for _, k := range []struct{ key, typ string }{
		{"notebook_task", "notebook"}, {"spark_python_task", "python"}, {"spark_jar_task", "jar"},
		{"sql_task", "sql"}, {"pipeline_task", "pipeline"}, {"dbt_task", "dbt"},
	} {
		if o := findObj(task, k.key, 2); o != nil {
			typ = k.typ
			path = firstString(o, "notebook_path", "python_file", "parameters", "file", "path")
			return typ, path
		}
	}
	return "", ""
}

// dbxStatus is dbx.status: one row per configured profile: ok or needs-login,
// and the CLI version. The user name is never sent.
func dbxStatus(ctx context.Context, r *DbxRunner, env []string) (*Table, error) {
	t := &Table{Cols: []string{"alias", "state", "cli"}, Rows: [][]any{}}
	cli := ""
	if res, err := r.Run(ctx, env, []string{"version"}); err == nil {
		cli = shorten(strings.TrimSpace(string(res.Stdout)), 60)
	}
	state := "ok"
	if _, err := r.Run(ctx, env, []string{"current-user", "me"}); err != nil {
		if strings.Contains(err.Error(), "needs a login") {
			state = "needs-login"
		} else {
			return nil, err
		}
	}
	t.Rows = append(t.Rows, []any{r.Alias, state, cli})
	return t, nil
}

// dbxHealth is dbx.health: per job in the window, ok, failed and the last failure.
func dbxHealth(ctx context.Context, r *DbxRunner, env []string, since time.Duration) (*Table, error) {
	tt, err := dbxRuns(ctx, r, env, since, "")
	if err != nil {
		return nil, err
	}
	type agg struct {
		ok, failed int64
		lastFail   string
	}
	by := map[string]*agg{}
	for _, row := range tt.Rows {
		job := fmt.Sprint(row[0])
		a := by[job]
		if a == nil {
			a = &agg{}
			by[job] = a
		}
		switch fmt.Sprint(row[3]) {
		case "SUCCESS":
			a.ok++
		case "FAILED", "TIMED_OUT", "INTERNAL_ERROR":
			a.failed++
			if st := fmt.Sprint(row[4]); st > a.lastFail {
				a.lastFail = st
			}
		}
	}
	t := &Table{Cols: []string{"job", "ok", "failed", "last_fail"}, Rows: [][]any{}}
	for job, a := range by {
		var lf any
		if a.failed > 0 {
			lf = a.lastFail
		}
		t.Rows = append(t.Rows, []any{job, a.ok, a.failed, lf})
	}
	sortTable(t, "-failed")
	return t, nil
}
