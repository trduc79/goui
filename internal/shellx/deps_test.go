package shellx

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

const depsRunID = "99999999-8888-7777-6666-555555555555"

var depsAnswers = map[string]string{
	"datafactory pipeline show": `{"name":"PL_Check","properties":{"activities":[
	 {"name":"chk_Orders","type":"Lookup","dependsOn":[],"inputs":[{"referenceName":"ds_control"}],
	  "typeProperties":{"source":{"type":"SqlSource","sqlReaderQuery":"SELECT COUNT(*) n FROM dbo.Control WHERE ready = 1"}}},
	 {"name":"Fail_NotReady","type":"Fail","dependsOn":[{"activity":"chk_Orders"}],"typeProperties":{"message":"the data is not ready"}},
	 {"name":"Copy_Normal","type":"Copy","inputs":[{"referenceName":"ds_x"}],"outputs":[{"referenceName":"ds_y"}]},
	 {"name":"Wait_Child","type":"ExecutePipeline","typeProperties":{"pipeline":{"referenceName":"PL_Child"},"waitOnCompletion":true}}
	]}}`,
	"datafactory pipeline-run show": `{"pipelineName":"PL_Check","status":"Failed","runStart":"2026-03-10T05:00:00Z","runEnd":"2026-03-10T05:20:00Z","runId":"99999999-8888-7777-6666-555555555555"}`,
	"datafactory activity-run query-by-pipeline-run": `[
	 {"pipelineName":"PL_Check","activityName":"chk_Orders","activityType":"Lookup","status":"Failed",
	  "activityRunStart":"2026-03-10T05:01:00Z","activityRunEnd":"2026-03-10T05:02:00Z","durationInMs":60000,
	  "output":{"count":0,"result":[{"status":"not-ready","amount":12345,"load_date":"2026-03-10"}]}},
	 {"pipelineName":"PL_Check","activityName":"Fail_NotReady","activityType":"Fail","status":"Failed",
	  "activityRunStart":"2026-03-10T05:03:00Z","activityRunEnd":"2026-03-10T05:04:00Z","durationInMs":1000,
	  "error":{"message":"the data is not ready"}},
	 {"pipelineName":"PL_Check","activityName":"Copy_Normal","activityType":"Copy","status":"Succeeded",
	  "activityRunStart":"2026-03-10T05:05:00Z","activityRunEnd":"2026-03-10T05:06:00Z","durationInMs":1000}
	]`,
}

func depsRow(t *testing.T, out []byte) map[string][]any {
	t.Helper()
	_, rr := rows(t, out)
	m := map[string][]any{}
	for _, r := range rr {
		m[fmt.Sprint(r[0])] = r
	}
	return m
}

func TestADFDepsStaticAndRun(t *testing.T) {
	s, calls := recipeSvc(t, depsAnswers)
	short := s.ctx.Short(depsRunID)
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.deps", "PL_Check", short))
	if err != nil {
		t.Fatal(err)
	}
	cols, _ := rows(t, out)
	if strings.Join(cols, ",") != "activity,type,check,after,reads,status,detail" {
		t.Fatalf("cols = %v", cols)
	}
	m := depsRow(t, out)
	if _, ok := m["Copy_Normal"]; ok {
		t.Errorf("a normal copy activity was listed")
	}
	chk := m["chk_Orders"]
	if chk == nil || chk[2] != "yes" || chk[5] != "Failed" {
		t.Fatalf("chk = %v", chk)
	}
	if !strings.Contains(fmt.Sprint(chk[4]), "dbo.Control") || !strings.Contains(fmt.Sprint(chk[4]), "ds ds_control") {
		t.Errorf("reads = %v", chk[4])
	}
	detail := fmt.Sprint(chk[6])
	for _, want := range []string{"rows 0", "cols status,amount,load_date", "status=not-ready", "load_date=2026-03-10"} {
		if !strings.Contains(detail, want) {
			t.Errorf("detail lacks %q: %s", want, detail)
		}
	}
	if strings.Contains(detail, "12345") {
		t.Errorf("a data value leaked: %s", detail)
	}
	fail := m["Fail_NotReady"]
	if fail == nil || !strings.Contains(fmt.Sprint(fail[3]), "chk_Orders") || !strings.Contains(fmt.Sprint(fail[6]), "not ready") {
		t.Errorf("fail = %v", fail)
	}
	wait := m["Wait_Child"]
	if wait == nil || !strings.Contains(fmt.Sprint(wait[4]), "child PL_Child") || !strings.Contains(fmt.Sprint(wait[6]), "waits for the child") {
		t.Errorf("wait = %v", wait)
	}
	// One pipeline definition, one run and its activities.
	if len(*calls) != 3 {
		t.Errorf("az calls = %d: %v", len(*calls), *calls)
	}
}

func TestADFDepsStaticOnly(t *testing.T) {
	s, calls := recipeSvc(t, depsAnswers)
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.deps", "PL_Check"))
	if err != nil {
		t.Fatal(err)
	}
	m := depsRow(t, out)
	if len(m) != 3 {
		t.Errorf("rows = %v", m)
	}
	for _, name := range []string{"chk_Orders", "Fail_NotReady", "Wait_Child"} {
		if m[name] == nil {
			t.Errorf("%s missing", name)
		}
	}
	if len(*calls) != 1 {
		t.Errorf("az calls = %d (no run was given)", len(*calls))
	}
}
