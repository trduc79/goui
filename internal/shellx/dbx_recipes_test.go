package shellx

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// fakeDbx answers the CLI calls by their first two words and records the argv.
func fakeDbx(answers map[string]string) (*DbxRunner, *[][]string) {
	var calls [][]string
	r := &DbxRunner{Alias: "prod", Profile: DbxProfile{Profile: "prod"},
		Exec: func(ctx context.Context, exe string, args, env []string) (procResult, error) {
			calls = append(calls, args)
			key := args[0]
			if key != "version" && len(args) > 1 {
				key += " " + args[1]
			}
			if out, ok := answers[key]; ok {
				return procResult{Stdout: []byte(out)}, nil
			}
			return procResult{Exit: 1, Stderr: "no answer for " + key}, nil
		}}
	return r, &calls
}

func kvOf(t *testing.T, tt *Table) map[string]string {
	t.Helper()
	kv := map[string]string{}
	for _, row := range tt.Rows {
		kv[fmt.Sprint(row[0])] = fmt.Sprint(row[1])
	}
	return kv
}

func TestDbxRunRecipe(t *testing.T) {
	r, calls := fakeDbx(map[string]string{
		"jobs get-run": `{"run_id":555,"job_id":9,"run_name":"nightly_features",
		 "start_time":1766300000000,"end_time":1766300060000,"attempt_number":1,
		 "state":{"life_cycle_state":"TERMINATED","result_state":"FAILED","state_message":"Task failed"},
		 "cluster_instance":{"cluster_id":"c-1"},
		 "tasks":[{"task_key":"enrich","run_id":777,"state":{"life_cycle_state":"TERMINATED","result_state":"FAILED"}}]}`,
		"jobs get-run-output": `{"error":"AnalysisException: TABLE_OR_VIEW_NOT_FOUND",
		 "error_trace":"line one\nline two\nBOOM","metadata":{"state":"FAILED"},
		 "notebook_output":{"result":"SECRET DATA"}}`,
	})
	tt, err := dbxRun(context.Background(), r, nil, "555")
	if err != nil {
		t.Fatal(err)
	}
	kv := kvOf(t, tt)
	if kv["job"] != "nightly_features" || kv["run"] != "555" || kv["result"] != "FAILED" {
		t.Errorf("kv = %v", kv)
	}
	if !strings.Contains(kv["error"], "TABLE_OR_VIEW_NOT_FOUND") || !strings.Contains(kv["trace"], "BOOM") {
		t.Errorf("error/trace = %v", kv)
	}
	if strings.Contains(fmt.Sprint(tt.Rows), "SECRET DATA") {
		t.Error("notebook_output was sent")
	}
	if len(*calls) != 2 || strings.Join((*calls)[1], " ") != "jobs get-run-output 777 --profile prod -o json" {
		t.Errorf("calls = %v", *calls)
	}
}

func TestDbxRunsAndHealth(t *testing.T) {
	r, _ := fakeDbx(map[string]string{
		"jobs list-runs": `{"runs":[
		 {"run_name":"j1","run_id":1,"run_type":"JOB_RUN","start_time":1766300000000,"end_time":1766300060000,"state":{"life_cycle_state":"TERMINATED","result_state":"SUCCESS"}},
		 {"run_name":"j1","run_id":2,"run_type":"JOB_RUN","start_time":1766300100000,"end_time":1766300160000,"state":{"life_cycle_state":"TERMINATED","result_state":"FAILED"}},
		 {"run_name":"j2","run_id":3,"run_type":"JOB_RUN","start_time":1766300200000,"end_time":1766300260000,"state":{"life_cycle_state":"TERMINATED","result_state":"FAILED"}}
		],"next_page_token":""}`,
	})
	tt, err := dbxRuns(context.Background(), r, nil, 24*time.Hour, "")
	if err != nil || len(tt.Rows) != 3 {
		t.Fatalf("runs = %v %v", tt, err)
	}
	// Newest first.
	if fmt.Sprint(tt.Rows[0][1]) != "3" {
		t.Errorf("order = %v", tt.Rows)
	}
	tt, err = dbxRuns(context.Background(), r, nil, 24*time.Hour, "FAILED")
	if err != nil || len(tt.Rows) != 2 {
		t.Errorf("filtered = %v %v", tt, err)
	}
	hl, err := dbxHealth(context.Background(), r, nil, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, row := range hl.Rows {
		got[fmt.Sprint(row[0])] = fmt.Sprint(row[1], "/", row[2])
	}
	if got["j1"] != "1/1" || got["j2"] != "0/1" {
		t.Errorf("health = %v", got)
	}
}

func TestDbxJobsAndJob(t *testing.T) {
	r, _ := fakeDbx(map[string]string{
		"jobs list": `{"jobs":[{"job_id":9,"settings":{"name":"nightly_features",
		 "schedule":{"quartz_expression":"0 0 2 * * ?","pause_status":"UNPAUSED"},"tasks":[{},{}]}}]}`,
		"jobs get": `{"job_id":9,"settings":{"name":"nightly_features","tasks":[
		 {"task_key":"extract","notebook_task":{"notebook_path":"/Repos/x/extract"},"new_cluster":{"spark_version":"15.4"}},
		 {"task_key":"enrich","depends_on":[{"task_key":"extract"}],"spark_python_task":{"python_file":"s3://x/enrich.py"},"existing_cluster_id":"c-1"}
		]}}`,
	})
	tt, err := dbxJobs(context.Background(), r, nil)
	if err != nil || len(tt.Rows) != 1 || fmt.Sprint(tt.Rows[0]) != "[9 nightly_features 0 0 2 * * ? 2]" {
		t.Errorf("jobs = %v %v", tt, err)
	}
	tt, err = dbxJob(context.Background(), r, nil, "9")
	if err != nil || len(tt.Rows) != 2 {
		t.Fatalf("job = %v %v", tt, err)
	}
	if fmt.Sprint(tt.Rows[0]) != "[extract notebook /Repos/x/extract  new 15.4]" {
		t.Errorf("task = %v", tt.Rows[0])
	}
	if fmt.Sprint(tt.Rows[1]) != "[enrich python s3://x/enrich.py extract c-1]" {
		t.Errorf("task = %v", tt.Rows[1])
	}
}

func TestDbxRecipesThroughTheRecipeEngine(t *testing.T) {
	s, _ := newTestService(t, "az", func(c *Config) {
		c.DbxProfiles = map[string]DbxProfile{"prod": {Profile: "prod-p"}}
	})
	called := 0
	s.dbxExec = func(ctx context.Context, exe string, args, env []string) (procResult, error) {
		called++
		if strings.HasPrefix(strings.Join(args, " "), "jobs get-run 1 ") {
			return procResult{Stdout: []byte(`{"run_id":1,"run_name":"j","state":{"result_state":"FAILED"},"tasks":[]}`)}, nil
		}
		return procResult{Exit: 1, Stderr: "unexpected"}, nil
	}
	out, err := s.Recipe(context.Background(), recipeArg(t, "dbx.run", "1", "ws=prod"))
	if err != nil {
		t.Fatal(err)
	}
	cols, rr := rows(t, out)
	if strings.Join(cols, ",") != "key,value" || len(rr) == 0 || called != 1 {
		t.Errorf("cols %v rows %v calls %d", cols, rr, called)
	}
	if _, err := s.Recipe(context.Background(), recipeArg(t, "dbx.run", "1", "ws=risk")); err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Errorf("unknown workspace: %v", err)
	}
}

func TestDbxStatus(t *testing.T) {
	r, _ := fakeDbx(map[string]string{
		"version":         `Databricks CLI v0.230.0`,
		"current-user me": `{"user_name":"someone@corp.com"}`,
	})
	tt, err := dbxStatus(context.Background(), r, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tt.Rows) != 1 || fmt.Sprint(tt.Rows[0][0]) != "prod" || fmt.Sprint(tt.Rows[0][1]) != "ok" || !strings.Contains(fmt.Sprint(tt.Rows[0][2]), "v0.230.0") {
		t.Errorf("status = %v", tt.Rows)
	}
	if strings.Contains(fmt.Sprint(tt.Rows), "someone@corp.com") {
		t.Error("the user name was sent")
	}
	// An expired login is a state, not an error.
	r2 := &DbxRunner{Alias: "prod", Profile: DbxProfile{Profile: "prod"},
		Exec: func(ctx context.Context, exe string, args, env []string) (procResult, error) {
			if strings.HasPrefix(strings.Join(args, " "), "version") {
				return procResult{Stdout: []byte("v1")}, nil
			}
			return procResult{Exit: 1, Stderr: "invalid_grant"}, nil
		}}
	tt, err = dbxStatus(context.Background(), r2, nil)
	if err != nil || fmt.Sprint(tt.Rows[0][1]) != "needs-login" {
		t.Errorf("expired = %v %v", tt, err)
	}
}
