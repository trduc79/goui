package shellx

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"goui/internal/shellx/radar"
)

func TestRadarFailurePacketIsBoundedRedactedAndDeliveredOnce(t *testing.T) {
	const id = "11111111-1111-1111-1111-111111111111"
	const runs = `{"value":[{"pipelineName":"PL_Orders","status":"Failed",
			"runStart":"2026-03-10T05:00:00Z","runEnd":"2026-03-10T05:10:00Z",
			"runId":"` + id + `","isLatest":true}]}`
	const acts = `[{"pipelineName":"PL_Orders","pipelineRunId":"` + id + `",
			"activityName":"Copy_Orders","activityType":"Copy","status":"Failed",
			"activityRunStart":"2026-03-10T05:05:00Z","activityRunEnd":"2026-03-10T05:08:00Z",
			"error":{"errorCode":"2627","message":"Cannot insert duplicate key value is (secret-row). password=topsecret"},
			"input":{"source":{"type":"RestSource"},"sink":{"type":"AzureSqlSink","tableName":"dbo.Orders"}},
			"output":{"rowsRead":5,"rowsCopied":0}}]`
	s, calls := recipeSvc(t, map[string]string{
		"datafactory pipeline-run query-by-factory":      runs,
		"datafactory activity-run query-by-pipeline-run": acts,
	})
	// The show endpoint returns a single run, not the list response.
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		*calls = append(*calls, args)
		switch strings.Join(azPath(args), " ") {
		case "datafactory pipeline-run query-by-factory":
			return procResult{Stdout: []byte(runs)}, nil
		case "datafactory pipeline-run show":
			return procResult{Stdout: []byte(`{"pipelineName":"PL_Orders","runStart":"2026-03-10T05:00:00Z","runEnd":"2026-03-10T05:10:00Z"}`)}, nil
		case "datafactory activity-run query-by-pipeline-run":
			return procResult{Stdout: []byte(acts)}, nil
		}
		return procResult{Exit: 1, Stderr: "unexpected call"}, nil
	}
	j := &RadarJobs{S: s, PerFailure: 2, PerHour: 2}
	out, err := j.Run(context.Background(), radar.JobFailures)
	if err != nil || len(out) != 1 || out[0].Kind != "packet" {
		t.Fatalf("packets = %+v, %v", out, err)
	}
	var p failurePacket
	if err := json.Unmarshal([]byte(out[0].Line), &p); err != nil {
		t.Fatal(err)
	}
	if p.Category != "copy.sink.dup" || p.Signature == "" || len(p.Chain) != 1 ||
		len(p.Followups) != 2 || p.Followups[0].Tool != "adf.copy" {
		t.Fatalf("packet = %+v", p)
	}
	if len(out[0].Line) > maxPacketBytes || strings.Contains(out[0].Line, "topsecret") ||
		strings.Contains(out[0].Line, "secret-row") {
		t.Errorf("packet exceeds budget or leaks data: %s", out[0].Line)
	}
	envelope, err := json.Marshal(radar.Event{Kind: "packet", Ref: id, Line: out[0].Line})
	if err != nil || len(envelope) > 1536 {
		t.Errorf("event exceeds 1.5 KiB: %d bytes, %v", len(envelope), err)
	}
	j.Delivered(radar.Event{Kind: "packet", Ref: id, Line: out[0].Line})
	out, err = j.Run(context.Background(), radar.JobFailures)
	if err != nil || len(out) != 0 {
		t.Fatalf("repeated packet = %+v, %v", out, err)
	}
	if len(*calls) > 5 {
		t.Errorf("known failure was walked again: %d calls", len(*calls))
	}
}

func TestRadarPacketTrimsDetailsWithoutBreakingJSON(t *testing.T) {
	p := failurePacket{Run: strings.Repeat("a", 36), Pipeline: "orders",
		Followups: []packetFollowup{{Tool: "adf.copy", Detail: []string{
			strings.Repeat("x", 1100), strings.Repeat("y", 1100),
		}}}}
	line, err := encodeFailurePacket(p)
	if err != nil || len(line) > maxPacketBytes {
		t.Fatalf("packet bytes = %d, err = %v", len(line), err)
	}
	var decoded failurePacket
	if err := json.Unmarshal([]byte(line), &decoded); err != nil || !decoded.More {
		t.Fatalf("packet not valid or not marked truncated: %v, %+v", err, decoded)
	}
}

func TestRadarPacketKeepsFailureLogInsteadOfMetadataHeader(t *testing.T) {
	if got := followupDetail("dbx.run", []string{"key", "value"}, []any{"job_id", "123"}); got != "" {
		t.Errorf("job id took a log slot: %q", got)
	}
	if got := followupDetail("dbx.run", []string{"key", "value"}, []any{"trace", "failed: password=topsecret"}); !strings.Contains(got, "trace") || strings.Contains(got, "topsecret") {
		t.Errorf("trace was lost or leaked: %q", got)
	}
	if got := followupDetail("ssis.errors", []string{"time", "pkg", "component", "event", "msg"},
		[]any{"now", "package", "Copy", "OnError", "failed to load"}); !strings.Contains(got, "failed to load") {
		t.Errorf("SSIS error was lost: %q", got)
	}
}

func TestRadarFollowupRejectsUntrustedDatabricksURL(t *testing.T) {
	j := &RadarJobs{S: &Service{cfg: Config{DbxProfiles: map[string]DbxProfile{
		"prod": {Host: "adb.example.net", Profile: "prod"},
	}}}}
	for _, raw := range []string{
		"https://evil.example/runs/123", "http://adb.example.net/runs/123",
		"https://adb.example.net.evil.example/runs/123",
	} {
		args, note := j.followupArgs("dbx.run", whyActivity{ErrorMessage: raw})
		if len(args) != 0 || note == "" {
			t.Errorf("%s: args=%v note=%s", raw, args, note)
		}
	}
	args, note := j.followupArgs("dbx.run", whyActivity{ErrorMessage: "https://adb.example.net/runs/123?token=secret"})
	if note != "" || strings.Join(args, ",") != "123,ws=prod" {
		t.Errorf("valid URL: args=%v note=%s", args, note)
	}
	args, note = j.followupArgs("dbx.run", whyActivity{ErrorMessage: "https://adb.example.net/?o=1#job/12/run/456"})
	if note != "" || strings.Join(args, ",") != "456,ws=prod" {
		t.Errorf("fragment URL: args=%v note=%s", args, note)
	}
}

func TestRadarFollowupRequiresConfiguredTargets(t *testing.T) {
	j := &RadarJobs{S: &Service{cfg: Config{SQLHosts: map[string]SQLHost{
		"dw": {}, "ssis": {},
	}}}}
	leaf := whyActivity{ErrorMessage: "execution id: 123456789012; https://acct.blob.core.windows.net/raw/orders.csv?sig=private"}
	if args, note := j.followupArgs("ssis.errors", leaf); len(args) != 0 || note == "" {
		t.Errorf("ambiguous SSISDB alias: %v, %s", args, note)
	}
	if args, note := j.followupArgs("blob.show", leaf); note != "" || strings.Join(args, ",") != "acct/raw/orders.csv" {
		t.Errorf("blob show: %v, %s", args, note)
	}
	leaf.ErrorMessage = "https://acct.blob.core.windows.net.evil.example/raw/orders.csv"
	if args, note := j.followupArgs("blob.show", leaf); len(args) != 0 || note == "" {
		t.Errorf("untrusted blob URL: %v, %s", args, note)
	}
}

func TestRadarSSISPacketIncludesOnlyFailedActivityOutput(t *testing.T) {
	const run = "11111111-1111-1111-1111-111111111111"
	s, calls := recipeSvc(t, map[string]string{
		"datafactory pipeline-run show": `{"pipelineName":"PL_Load",
			"runStart":"2026-03-10T05:00:00Z","runEnd":"2026-03-10T06:00:00Z"}`,
		"datafactory activity-run query-by-pipeline-run": `{"value":[
			{"activityName":"failed","activityType":"ExecuteSSISPackage","status":"Failed",
			 "input":{"packageLocation":{"packagePath":"Ops/Load/Orders.dtsx"}}},
			{"activityName":"other","activityType":"ExecuteSSISPackage","status":"Succeeded",
			 "input":{"packageLocation":{"packagePath":"Ops/Load/Other.dtsx"}}}]}`,
		"storage blob show": `{"name":"orders/a.csv","lease":"locked"}`,
	})
	s.cfg.BlobAllow = []BlobScope{{Account: "acct", Container: "raw", Prefix: "orders"}}
	s.ssisOutputs = map[string][]string{
		"Ops/Load/Orders.dtsx": {"acct/raw/orders/a.csv"},
		"Ops/Load/Other.dtsx":  {"acct/raw/orders/b.csv"},
	}
	w := newWhyWalker(nil, nil, nil)
	w.leaf(whyActivity{Pipeline: "PL_Load", PipelineRunID: run, Activity: "failed",
		Type: "ExecuteSSISPackage", ErrorMessage: "lease conflict"})
	j := &RadarJobs{S: s}
	line, err := j.failurePacket(context.Background(), failureRun{runID: run, pipeline: "PL_Load"},
		w, "failed", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var packet failurePacket
	if err := json.Unmarshal([]byte(line), &packet); err != nil {
		t.Fatal(err)
	}
	if packet.Category != "ssis.lease" || len(line) > maxPacketBytes {
		t.Fatalf("unexpected packet: %+v", packet)
	}
	var found bool
	for _, f := range packet.Followups {
		if f.Tool == "adf.ssis-outputs" {
			found = len(f.Detail) == 1 && strings.Contains(f.Detail[0], "blob=acct/raw/orders/a.csv") &&
				strings.Contains(f.Detail[0], "lease=locked")
		}
	}
	if !found || strings.Contains(line, "orders/b.csv") {
		t.Fatalf("failed activity lease candidate missing or unrelated: %+v", packet)
	}
	for _, call := range *calls {
		args := strings.Join(call, " ")
		if strings.Contains(args, "orders/b.csv") || strings.Contains(args, "lease break") {
			t.Fatalf("queried another activity or attempted a write: %v", call)
		}
	}
}

func TestRadarSSISOutputFollowupNeedsRunAndActivity(t *testing.T) {
	j := &RadarJobs{S: &Service{}}
	for _, leaf := range []whyActivity{
		{Type: "Copy", PipelineRunID: "run", Activity: "failed"},
		{Type: "ExecuteSSISPackage", Activity: "failed"},
		{Type: "ExecuteSSISPackage", PipelineRunID: "run"},
	} {
		if args, note := j.followupArgs("adf.ssis-outputs", leaf); len(args) != 0 || note == "" {
			t.Errorf("unsafe SSIS follow-up: %v, %s", args, note)
		}
	}
}

func TestRadarJobsAdapter(t *testing.T) {
	s, _ := newTestService(t, "az,sql", func(c *Config) {
		c.SQLHosts = testHosts
		c.DbxProfiles = map[string]DbxProfile{"prod": {Profile: "prod-p"}}
	})
	if _, err := s.Ctx(context.Background(), `{"op":"set","kv":{"rg":"rg-data","df":"adf-prod","sql":"rpt"}}`); err != nil {
		t.Fatal(err)
	}
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		switch strings.Join(azPath(args), " ") {
		case "datafactory pipeline list":
			return procResult{Stdout: []byte(`[{"name":"PL_Main","activities":[{"type":"ExecutePipeline","typeProperties":{"pipeline":{"referenceName":"PL_Child"}}}]}]`)}, nil
		case "datafactory dataset list", "datafactory trigger list":
			return procResult{Stdout: []byte(`[]`)}, nil
		case "datafactory linked-service list":
			return procResult{Stdout: []byte(`[{"name":"ls"}]`)}, nil
		}
		return procResult{Exit: 1, Stderr: "unexpected az call"}, nil
	}
	s.dbxExec = func(ctx context.Context, exe string, args, env []string) (procResult, error) {
		return procResult{Stdout: []byte(`{"runs":[{"run_name":"j1","run_id":7,
		 "state":{"life_cycle_state":"TERMINATED","result_state":"FAILED"},
		 "start_time":1766300000000,"end_time":1766300060000}]}`)}, nil
	}
	j := &RadarJobs{S: s}
	res, err := j.Run(context.Background(), radar.JobMap)
	found := false
	for _, r := range res {
		if r.Kind == "map" && r.Ref == "adf:adf-prod/pl:PL_Main" {
			found = true
		}
	}
	if err != nil || !found {
		t.Errorf("map = %+v, %v", res, err)
	}
	res, err = j.Run(context.Background(), radar.JobDbx)
	if err != nil || len(res) != 1 || res[0].Kind != "run" ||
		!strings.Contains(res[0].Line, `"status":"Failed"`) ||
		!strings.Contains(res[0].Line, `"node":"dbx:prod/job:j1"`) {
		t.Errorf("dbx = %+v, %v", res, err)
	}
	if _, err := j.Run(context.Background(), "nope"); err == nil {
		t.Error("an unknown job was accepted")
	}
}

func TestRadarMapEventCarriesIngestibleBoundedRow(t *testing.T) {
	event, err := mapJobResult("adf", []string{"node", "reads", "writes"},
		[]any{"adf:f1/pl:Load", "ds_in", "ds_out"})
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Kind string            `json:"kind"`
		Row  map[string]string `json:"row"`
	}
	if err := json.Unmarshal([]byte(event.Line), &body); err != nil ||
		event.Ref != "adf:f1/pl:Load" || body.Row["writes"] != "ds_out" {
		t.Fatalf("map event = %+v, %v", event, err)
	}
	if _, err := mapJobResult("adf", []string{"node", "name"},
		[]any{"adf:f1/pl:Load", strings.Repeat("x", 1400)}); err == nil {
		t.Fatal("oversized map event was silently truncated")
	}
}

func TestRadarRunEventCarriesTiming(t *testing.T) {
	event, err := runJobResult("adf:f1/pl:Load", "run-1", "Succeeded",
		"2026-12-21T05:00:00Z", int64(90))
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		ID     string `json:"id"`
		Node   string `json:"node"`
		End    string `json:"end"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(event.Line), &body); err != nil ||
		event.Ref != "run-1" || body.ID != "run-1" ||
		body.End != "2026-12-21T05:01:30Z" || body.Status != "Succeeded" {
		t.Fatalf("run event = %+v, %v", event, err)
	}
	if _, err := runJobResult("adf:f1/pl:Load", "run-2", "Unknown",
		"2026-12-21T05:00:00Z", 5); err == nil {
		t.Fatal("unknown run status was invented")
	}
}
