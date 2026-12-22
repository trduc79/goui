package shellx

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const failureRuns = `{"continuationToken":null,"value":[
 {"pipelineName":"PL_Master","status":"Failed","runStart":"2026-03-10T05:00:00Z","runId":"11111111-1111-1111-1111-111111111111","runGroupId":"g1","isLatest":true,"invokedBy":{"invokedByType":"ScheduleTrigger"}},
 {"pipelineName":"PL_Child","status":"Failed","runStart":"2026-03-10T05:01:00Z","runId":"22222222-2222-2222-2222-222222222222","invokedBy":{"invokedByType":"PipelineActivity"}},
 {"pipelineName":"PL_Master","status":"Succeeded","runStart":"2026-03-10T06:00:00Z","runId":"33333333-3333-3333-3333-333333333333","runGroupId":"g1","isLatest":true,"invokedBy":{"invokedByType":"ScheduleTrigger"}},
 {"pipelineName":"PL_Other","status":"Failed","runStart":"2026-03-10T05:30:00Z","runId":"44444444-4444-4444-4444-444444444444","isLatest":true,"invokedBy":{"invokedByType":"Manual"}}
]}`

const failureActs = `[{"pipelineName":"PL_Stage_Orders","pipelineRunId":"11111111-1111-1111-1111-111111111111",
 "activityName":"Copy_Orders","activityType":"Copy","status":"Failed",
 "activityRunStart":"2026-03-10T05:05:00Z","activityRunEnd":"2026-03-10T05:08:00Z","durationInMs":170000,
 "error":{"errorCode":"2200","message":"Violation of PRIMARY KEY constraint 'PK_Orders'."}}]`

func TestADFFailuresRootsAndRecovered(t *testing.T) {
	s, _ := recipeSvc(t, map[string]string{
		"datafactory pipeline-run query-by-factory":      failureRuns,
		"datafactory activity-run query-by-pipeline-run": failureActs,
	})
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.failures"))
	if err != nil {
		t.Fatal(err)
	}
	cols, rr := rows(t, out)
	if strings.Join(cols, ",") != "pipeline,run,start,root,cat,sig,state" {
		t.Fatalf("cols = %v", cols)
	}
	if len(rr) != 2 {
		t.Fatalf("rows = %d (the child run must not be listed): %v", len(rr), rr)
	}
	// Newest first.
	if rr[0][0] != "PL_Other" || rr[0][6] != "failed" {
		t.Errorf("first = %v", rr[0])
	}
	if rr[1][0] != "PL_Master" || rr[1][6] != "recovered" {
		t.Errorf("second = %v", rr[1])
	}
	if rr[1][3] != "PL_Stage_Orders/Copy_Orders" || rr[1][4] != "copy.sink.dup" || rr[1][5] == "" {
		t.Errorf("root = %v", rr[1])
	}
	if r := rr[1][1].(string); !strings.HasPrefix(r, "#") {
		t.Errorf("run id not shortened: %q", r)
	}
}

func TestADFFailuresDifferentRunGroupIsNotRecovered(t *testing.T) {
	const runsJSON = `{"value":[
	 {"pipelineName":"PL_Grouped","status":"Failed","runStart":"2026-03-10T05:00:00Z","runId":"11111111-1111-1111-1111-111111111111","runGroupId":"g1"},
	 {"pipelineName":"PL_Grouped","status":"Succeeded","runStart":"2026-03-10T06:00:00Z","runId":"33333333-3333-3333-3333-333333333333","runGroupId":"g2","isLatest":true},
	 {"pipelineName":"PL_Unknown","status":"Failed","runStart":"2026-03-10T05:00:00Z","runId":"44444444-4444-4444-4444-444444444444"},
	 {"pipelineName":"PL_Unknown","status":"Succeeded","runStart":"2026-03-10T06:00:00Z","runId":"55555555-5555-5555-5555-555555555555","isLatest":true}
	]}`
	s, _ := recipeSvc(t, map[string]string{
		"datafactory pipeline-run query-by-factory":      runsJSON,
		"datafactory activity-run query-by-pipeline-run": failureActs,
	})
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.failures"))
	if err != nil {
		t.Fatal(err)
	}
	_, rr := rows(t, out)
	if len(rr) != 2 {
		t.Fatalf("rows = %v", rr)
	}
	for _, row := range rr {
		if row[6] != "failed" {
			t.Errorf("%s was incorrectly recovered: %v", row[0], row)
		}
	}
}

func TestADFFailuresUsesReviewedRules(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rules.json")
	if err := os.WriteFile(path, []byte(`{"rules":[{"id":"reviewed","category":"reviewed.duplicate","when":{"error_codes":["2200"]}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, _ := recipeSvc(t, map[string]string{
		"datafactory pipeline-run query-by-factory":      failureRuns,
		"datafactory activity-run query-by-pipeline-run": failureActs,
		"datafactory pipeline-run show": `{"pipelineName":"PL_Master","status":"Failed",
			"runStart":"2026-03-10T05:00:00Z","runId":"11111111-1111-1111-1111-111111111111"}`,
	})
	reviewed, err := New(Config{Families: []string{"az"}, Dir: t.TempDir(), RulesPath: path})
	if err != nil {
		t.Fatal(err)
	}
	s.rules = reviewed.rules
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.failures"))
	if err != nil {
		t.Fatal(err)
	}
	_, rr := rows(t, out)
	if len(rr) != 2 || rr[1][4] != "reviewed.duplicate" {
		t.Fatalf("reviewed rules not used in failures: %v", rr)
	}
	out, err = s.Recipe(context.Background(), recipeArg(t, "adf.why", "11111111-1111-1111-1111-111111111111"))
	if err != nil {
		t.Fatal(err)
	}
	_, rr = rows(t, out)
	if len(rr) == 0 || rr[len(rr)-1][6] != "reviewed.duplicate" {
		t.Fatalf("reviewed rules not used in why: %v", rr)
	}
}

func TestReviewedRulesFailClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.json")
	if _, err := New(Config{Families: []string{"az"}, Dir: t.TempDir(), RulesPath: path}); err == nil {
		t.Fatal("missing explicit rules were silently replaced by defaults")
	}
	if err := os.WriteFile(path, []byte(`{"rules":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Config{Families: []string{"az"}, Dir: t.TempDir(), RulesPath: path}); err == nil {
		t.Fatal("invalid explicit rules were silently replaced by defaults")
	}
}

func TestADFFailuresWalksAtMostTen(t *testing.T) {
	var runs strings.Builder
	runs.WriteString(`{"continuationToken":null,"value":[`)
	for i := 0; i < 12; i++ {
		if i > 0 {
			runs.WriteString(",")
		}
		runs.WriteString(`{"pipelineName":"P` + string(rune('A'+i)) + `","status":"Failed","runStart":"2026-03-10T05:00:00Z","runId":"11111111-1111-1111-1111-11111111111` + string(rune('0'+i%10)) + `","isLatest":true}`)
	}
	runs.WriteString(`]}`)
	s, _ := recipeSvc(t, map[string]string{
		"datafactory pipeline-run query-by-factory":      runs.String(),
		"datafactory activity-run query-by-pipeline-run": failureActs,
	})
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.failures"))
	if err != nil {
		t.Fatal(err)
	}
	rep := decodeReply(t, out)
	if n := int(rep["n"].(float64)); n != maxWhyWalks {
		t.Errorf("rows = %d, want %d", n, maxWhyWalks)
	}
	if rep["more"] != true {
		t.Errorf("more = %v, want true", rep["more"])
	}
}
