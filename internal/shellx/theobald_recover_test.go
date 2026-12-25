package shellx

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestTheobaldRecoveryPreviewsThenBreaksAndRerunsRootFromFailure(t *testing.T) {
	const (
		rootRun  = "11111111-1111-1111-1111-111111111111"
		childRun = "22222222-2222-2222-2222-222222222222"
		activity = "extract_billing"
		blob     = "acct/raw/orders/billing.txt"
	)
	s, recs, _ := armSvc(t, func(w http.ResponseWriter, r *http.Request, rec armRec) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(rec.Path, "/pipelineruns/"+rootRun):
			io.WriteString(w, `{"runId":"`+rootRun+`","pipelineName":"PL_Master","status":"Failed",
				"runStart":"2026-03-10T10:00:00Z","runEnd":"2026-03-10T10:10:00Z",
				"parameters":{"day":"2026-03-10"},"invokedBy":{"invokedByType":"ScheduleTrigger"}}`)
		case r.Method == http.MethodGet && strings.HasSuffix(rec.Path, "/pipelineruns/"+childRun):
			io.WriteString(w, `{"runId":"`+childRun+`","pipelineName":"PL_Billing","status":"Failed",
				"runStart":"2026-03-10T10:01:00Z","runEnd":"2026-03-10T10:09:00Z",
				"invokedBy":{"invokedByType":"PipelineActivity","pipelineRunId":"`+rootRun+`"}}`)
		case r.Method == http.MethodPost && strings.HasSuffix(rec.Path, "/pipelineruns/"+rootRun+"/queryActivityruns"):
			io.WriteString(w, `{"value":[{"pipelineName":"PL_Master","pipelineRunId":"`+rootRun+`",
				"activityName":"run_billing","activityType":"ExecutePipeline","status":"Failed",
				"activityRunStart":"2026-03-10T10:01:00Z","activityRunEnd":"2026-03-10T10:09:00Z",
				"error":{"message":"child failed"},"output":{"pipelineRunId":"`+childRun+`"}}]}`)
		case r.Method == http.MethodPost && strings.HasSuffix(rec.Path, "/pipelineruns/"+childRun+"/queryActivityruns"):
			io.WriteString(w, `{"value":[{"pipelineName":"PL_Billing","pipelineRunId":"`+childRun+`",
				"activityName":"`+activity+`","activityType":"ExecuteSSISPackage","status":"Failed",
				"activityRunStart":"2026-03-10T10:02:00Z","activityRunEnd":"2026-03-10T10:09:00Z",
				"input":{"packageLocation":{"packagePath":"Ops/Billing.dtsx"}},
				"error":{"errorCode":"2906","message":"The blob lease is locked"}}]}`)
		case r.Method == http.MethodPost && strings.Contains(rec.Path, "/pipelines/PL_Master/createRun"):
			io.WriteString(w, `{"runId":"99999999-9999-9999-9999-999999999999"}`)
		default:
			http.Error(w, "unexpected", http.StatusInternalServerError)
		}
	})
	s.cfg.ADFWrite = true
	s.cfg.FixLease = true
	s.cfg.BlobAllow = []BlobScope{{Account: "acct", Container: "raw", Prefix: "orders"}}
	s.cfg.FixLeaseAllow = s.cfg.BlobAllow
	s.ssisComponentOutputs = map[string]map[string][]string{
		"PL_Billing": {activity: {blob}},
	}
	state := "leased"
	azCalls := 0
	leaseBreaks := 0
	oldRunAz := s.runAz
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		switch strings.Join(azPath(args), " ") {
		case "storage blob show":
			azCalls++
			return procResult{Stdout: []byte(fmt.Sprintf(`{"name":"orders/billing.txt","size":42,
				"modified":"2026-03-10T10:08:00Z","lease":"locked","state":%q}`, state))}, nil
		case "storage blob lease break":
			azCalls++
			leaseBreaks++
			state = "broken"
			return procResult{Stdout: []byte(`{}`)}, nil
		default:
			return oldRunAz(ctx, args)
		}
	}

	preview, err := recipeKV(t, s, "fix.theobald-recover", childRun, activity)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimPrefix(preview["to confirm"], "goui remote fix theobald-recover "+childRun+" confirm=")
	if len(token) < 8 {
		t.Fatalf("preview = %v", preview)
	}
	token = token[:8]
	if preview["root pipeline"] != "PL_Master" || preview["root run"] != "#11111111" ||
		preview["rerun from"] != "failure (succeeded root activities are not repeated)" ||
		preview["blob"] != blob {
		t.Fatalf("unsafe preview = %v", preview)
	}
	countReruns := func() int {
		n := 0
		for _, rec := range *recs {
			if rec.Method == http.MethodPost && strings.Contains(rec.Path, "/createRun") {
				n++
			}
		}
		return n
	}
	if leaseBreaks != 0 || countReruns() != 0 {
		t.Fatal("preview performed a write")
	}

	done, err := recipeKV(t, s, "fix.theobald-recover", childRun, activity, "confirm="+token)
	if err != nil {
		t.Fatal(err)
	}
	if done["done"] == "" || done["root pipeline"] != "PL_Master" || done["new run"] == "" {
		t.Fatalf("done = %v", done)
	}
	if leaseBreaks != 1 || countReruns() != 1 {
		t.Fatalf("writes = lease %d arm %d", leaseBreaks, countReruns())
	}
	var rerun armRec
	for _, r := range *recs {
		if r.Method == http.MethodPost && strings.Contains(r.Path, "/createRun") {
			rerun = r
		}
	}
	if rerun.Query != "api-version=2018-06-01&referencePipelineRunId="+rootRun+"&isRecovery=true&startFromFailure=true" {
		t.Errorf("rerun query = %q", rerun.Query)
	}
	if azCalls < 3 || azCalls > 4 {
		t.Errorf("blob calls = %d, want preview, confirmation plan and post-break verification", azCalls)
	}
	_, err = recipeKV(t, s, "fix.theobald-recover", childRun, activity, "confirm="+token)
	if err == nil {
		t.Fatal("one-time confirmation token was reusable")
	}
	s.ssisComponentOutputs["PL_Billing"][activity] = []string{"acct/raw/orders/"}
	if _, err := recipeKV(t, s, "fix.theobald-recover", childRun, activity); err == nil ||
		!strings.Contains(err.Error(), "exactly one reviewed output filename") {
		t.Fatalf("prefix mapping was accepted: %v", err)
	}
}
