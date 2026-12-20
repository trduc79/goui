package shellx

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

const copyRunID = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"

// copyAnswers is the ADF side of one run with two copy activities.
var copyAnswers = map[string]string{
	"datafactory pipeline-run show": `{"pipelineName":"PL_Load","status":"Failed","runStart":"2026-03-10T05:00:00.0000000Z","runEnd":"2026-03-10T05:30:00.0000000Z","runId":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}`,
	"datafactory activity-run query-by-pipeline-run": `[
	  {"pipelineName":"PL_Load","pipelineRunId":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee","activityName":"Copy_Orders","activityType":"Copy","status":"Failed",
	   "activityRunStart":"2026-03-10T05:05:00Z","activityRunEnd":"2026-03-10T05:08:00Z","durationInMs":170000,
	   "error":{"errorCode":"2200","message":"Violation of PRIMARY KEY constraint 'PK_Orders'."},
	   "input":{"source":{"type":"RestSource","url":"https://api.orders.example/v2/orders?sig=SECRET","linkedServiceName":{"referenceName":"ls_api"},"dataset":{"referenceName":"ds_http"}},
	            "sink":{"type":"SqlSink","tableName":"dbo.Orders","linkedServiceName":{"referenceName":"ls_sql"}},
	            "preCopyScript":"TRUNCATE TABLE x","translator":{"columnMappings":[{"source":"a"},{"source":"b"}]}},
	   "output":{"dataRead":60000,"dataWritten":51234,"rowsRead":51234,"rowsCopied":0,"rowsSkipped":5,"copyDuration":170,"throughput":12.5,
	             "executionDetails":[{"integrationRuntime":"IR1","detailedDurations":{"queuingDuration":3,"timeToFirstByte":4,"transferDuration":163}}]}},
	  {"pipelineName":"PL_Load","pipelineRunId":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee","activityName":"Lookup_Check","activityType":"Lookup","status":"Succeeded",
	   "activityRunStart":"2026-03-10T05:01:00Z","activityRunEnd":"2026-03-10T05:02:00Z","durationInMs":60000},
	  {"pipelineName":"PL_Load","pipelineRunId":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee","activityName":"Copy_Customers","activityType":"Copy","status":"Succeeded",
	   "activityRunStart":"2026-03-10T05:10:00Z","activityRunEnd":"2026-03-10T05:12:00Z","durationInMs":120000}
	]`,
}

func kvRows(t *testing.T, out []byte) map[string]string {
	t.Helper()
	cols, rr := rows(t, out)
	if strings.Join(cols, ",") != "key,value" {
		t.Fatalf("cols = %v", cols)
	}
	kv := map[string]string{}
	for _, r := range rr {
		kv[fmt.Sprint(r[0])] = fmt.Sprint(r[1])
	}
	return kv
}

func TestADFCopyReportsTheActivity(t *testing.T) {
	s, calls := recipeSvc(t, copyAnswers)
	short := s.ctx.Short(copyRunID)
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.copy", short, "Copy_Orders"))
	if err != nil {
		t.Fatal(err)
	}
	kv := kvRows(t, out)
	for k, want := range map[string]string{
		"activity": "Copy_Orders", "status": "Failed", "code": "2200",
		"rowsRead": "51234", "rowsCopied": "0", "rowsSkipped": "5",
		"src_type": "RestSource", "sink_type": "SqlSink", "mappings": "2",
		"pre_copy_script": "yes", "ir": "IR1", "queue_s": "3", "ttfb_s": "4", "transfer_s": "163",
	} {
		if kv[k] != want {
			t.Errorf("%s = %q, want %q (all: %v)", k, kv[k], want, kv)
		}
	}
	if !strings.Contains(kv["from"], "api:api.orders.example/v2/orders") || strings.Contains(kv["from"], "SECRET") {
		t.Errorf("from = %q", kv["from"])
	}
	if !strings.Contains(kv["to"], "sql:ls_sql/dbo.Orders") {
		t.Errorf("to = %q", kv["to"])
	}
	// The run was shown once (the walk reuses it), then the activities were read.
	if len(*calls) != 2 {
		t.Errorf("az calls = %d: %v", len(*calls), *calls)
	}
}

func TestADFCopyPicksAndRefuses(t *testing.T) {
	s, _ := recipeSvc(t, copyAnswers)
	short := s.ctx.Short(copyRunID)
	if _, err := s.Recipe(context.Background(), recipeArg(t, "adf.copy", short, "Nope")); err == nil || !strings.Contains(err.Error(), "no Copy activity named") {
		t.Errorf("unknown activity: %v", err)
	}
	if _, err := s.Recipe(context.Background(), recipeArg(t, "adf.copy", short)); err == nil || !strings.Contains(err.Error(), "more than one Copy activity") {
		t.Errorf("ambiguous: %v", err)
	}

	onlyLookup := map[string]string{
		"datafactory pipeline-run show":                  copyAnswers["datafactory pipeline-run show"],
		"datafactory activity-run query-by-pipeline-run": `[{"pipelineName":"PL_Load","activityName":"L","activityType":"Lookup","status":"Failed","activityRunStart":"2026-03-10T05:01:00Z","activityRunEnd":"2026-03-10T05:02:00Z"}]`,
	}
	s2, _ := recipeSvc(t, onlyLookup)
	if _, err := s2.Recipe(context.Background(), recipeArg(t, "adf.copy", s2.ctx.Short(copyRunID))); err == nil || !strings.Contains(err.Error(), "no Copy activity") {
		t.Errorf("no copy: %v", err)
	}
}
