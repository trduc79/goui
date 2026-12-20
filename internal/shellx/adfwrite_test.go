package shellx

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

const writeRunID = "11111111-2222-3333-4444-555555555555"

func writeSvc(t *testing.T, status string) (*Service, *[]armRec) {
	t.Helper()
	s, recs, _ := armSvc(t, func(w http.ResponseWriter, r *http.Request, rec armRec) {
		switch {
		case r.Method == "GET":
			io.WriteString(w, `{"runId":"`+writeRunID+`","pipelineName":"load sales","status":"`+status+`","runStart":"2026-03-09T10:00:00Z","parameters":{"day":"2026-03-08","full":"false"}}`)
		case strings.HasSuffix(rec.Path, "/createRun"):
			io.WriteString(w, `{"runId":"99999999-8888-7777-6666-555555555555"}`)
		default:
			io.WriteString(w, `{}`)
		}
	})
	s.cfg.ADFWrite = true
	return s, recs
}

func recipeKV(t *testing.T, s *Service, args ...string) (map[string]string, error) {
	t.Helper()
	out, err := s.Recipe(context.Background(), recipeArg(t, args[0], args[1:]...))
	if err != nil {
		return nil, err
	}
	_, rr := rows(t, out)
	kv := map[string]string{}
	for _, r := range rr {
		kv[fmt.Sprint(r[0])] = fmt.Sprint(r[1])
	}
	return kv, nil
}

func tokenOf(t *testing.T, kv map[string]string) string {
	t.Helper()
	i := strings.Index(kv["to confirm"], "confirm=")
	if i < 0 {
		t.Fatalf("no confirm hint: %v", kv)
	}
	return kv["to confirm"][i+8 : i+16]
}

func countWrites(recs *[]armRec) int {
	n := 0
	for _, r := range *recs {
		if r.Method == "POST" {
			n++
		}
	}
	return n
}

func TestRerunFromFailureNeedsAPreviewAndAToken(t *testing.T) {
	s, recs := writeSvc(t, "Failed")
	kv, err := recipeKV(t, s, "adf.rerun", writeRunID)
	if err != nil {
		t.Fatal(err)
	}
	if kv["preview"] == "" || kv["pipeline"] != "load sales" || kv["from"] != "failure" || !strings.Contains(kv["params"], "2026-03-08") {
		t.Errorf("preview = %v", kv)
	}
	if countWrites(recs) != 0 {
		t.Fatal("the preview changed something")
	}
	tok := tokenOf(t, kv)
	// A wrong token, and a token for another option, are refused and spend nothing.
	if _, err := recipeKV(t, s, "adf.rerun", writeRunID, "confirm=00000000"); err == nil {
		t.Error("an unknown token was accepted")
	}
	if _, err := recipeKV(t, s, "adf.rerun", writeRunID, "from=start", "confirm="+tok); err == nil || !strings.Contains(err.Error(), "different request") {
		t.Errorf("a token for another option: %v", err)
	}
	if countWrites(recs) != 0 {
		t.Fatal("a refused confirmation wrote")
	}
	// (the mismatched try used the token up: ask again)
	kv, _ = recipeKV(t, s, "adf.rerun", writeRunID)
	tok = tokenOf(t, kv)
	done, err := recipeKV(t, s, "adf.rerun", writeRunID, "confirm="+tok)
	if err != nil {
		t.Fatal(err)
	}
	if done["done"] == "" || done["new run"] == "" {
		t.Errorf("done = %v", done)
	}
	var post armRec
	for _, r := range *recs {
		if r.Method == "POST" {
			post = r
		}
	}
	if post.Path != "/subscriptions/"+testSub+"/resourceGroups/rg-data/providers/Microsoft.DataFactory/factories/adf%20prod/pipelines/load%20sales/createRun" ||
		post.Query != "api-version=2018-06-01&referencePipelineRunId="+writeRunID+"&isRecovery=true&startFromFailure=true" {
		t.Errorf("POST %s ? %s", post.Path, post.Query)
	}
	if b, _ := json.Marshal(post.Body); string(b) != `{"day":"2026-03-08","full":"false"}` {
		t.Errorf("body = %s", b)
	}
	// The token is single use.
	if _, err := recipeKV(t, s, "adf.rerun", writeRunID, "confirm="+tok); err == nil {
		t.Error("a token was used twice")
	}
	if countWrites(recs) != 1 {
		t.Errorf("%d writes", countWrites(recs))
	}
}

func TestRerunFromStartAndChecks(t *testing.T) {
	s, recs := writeSvc(t, "Succeeded")
	// From failure needs a failed run.
	if _, err := recipeKV(t, s, "adf.rerun", writeRunID); err == nil || !strings.Contains(err.Error(), "not Failed") {
		t.Errorf("rerun from failure of a succeeded run: %v", err)
	}
	kv, err := recipeKV(t, s, "adf.rerun", writeRunID, "from=start")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := recipeKV(t, s, "adf.rerun", writeRunID, "from=start", "confirm="+tokenOf(t, kv)); err != nil {
		t.Fatal(err)
	}
	for _, r := range *recs {
		if r.Method == "POST" && (strings.Contains(r.Query, "startFromFailure") || !strings.Contains(r.Query, "isRecovery=true")) {
			t.Errorf("from=start query = %s", r.Query)
		}
	}
	// A running run cannot be rerun.
	s, _ = writeSvc(t, "InProgress")
	if _, err := recipeKV(t, s, "adf.rerun", writeRunID, "from=start"); err == nil || !strings.Contains(err.Error(), "cancel it first") {
		t.Errorf("rerun of a running run: %v", err)
	}
}

func TestCancel(t *testing.T) {
	s, recs := writeSvc(t, "InProgress")
	kv, err := recipeKV(t, s, "adf.cancel", writeRunID, "recursive=false")
	if err != nil || countWrites(recs) != 0 {
		t.Fatalf("%v %d", err, countWrites(recs))
	}
	if _, err := recipeKV(t, s, "adf.cancel", writeRunID, "confirm="+tokenOf(t, kv)); err == nil {
		t.Error("a token for recursive=false confirmed recursive=true")
	}
	kv, _ = recipeKV(t, s, "adf.cancel", writeRunID, "recursive=false")
	if _, err := recipeKV(t, s, "adf.cancel", writeRunID, "recursive=false", "confirm="+tokenOf(t, kv)); err != nil {
		t.Fatal(err)
	}
	var post armRec
	for _, r := range *recs {
		if r.Method == "POST" {
			post = r
		}
	}
	if !strings.HasSuffix(post.Path, "/pipelineruns/"+writeRunID+"/cancel") || post.Query != "api-version=2018-06-01&isRecursive=false" {
		t.Errorf("POST %s ? %s", post.Path, post.Query)
	}
	// Only a running run can be cancelled.
	s, _ = writeSvc(t, "Failed")
	if _, err := recipeKV(t, s, "adf.cancel", writeRunID); err == nil || !strings.Contains(err.Error(), "only a running") {
		t.Errorf("cancel of a failed run: %v", err)
	}
}

func TestWritesAreOffByDefaultAndNeedREST(t *testing.T) {
	s, recs := writeSvc(t, "Failed")
	s.cfg.ADFWrite = false
	if _, err := recipeKV(t, s, "adf.rerun", writeRunID); err == nil || !strings.Contains(err.Error(), "-shell-adf-write") {
		t.Errorf("writes off: %v", err)
	}
	s.cfg.ADFWrite, s.cfg.NoRest = true, true
	if _, err := recipeKV(t, s, "adf.cancel", writeRunID); err == nil || !strings.Contains(err.Error(), "REST") {
		t.Errorf("no REST: %v", err)
	}
	if len(*recs) != 0 {
		t.Error("something was called")
	}
	// The az command line still cannot start or cancel a run.
	for _, args := range [][]string{{"datafactory", "pipeline", "create-run", "-g", "g", "--factory-name", "f", "--name", "p"}, {"datafactory", "pipeline-run", "cancel", "-g", "g", "--factory-name", "f", "--run-id", writeRunID}} {
		if err := CheckAz(args); err == nil {
			t.Errorf("%v is allowed", args)
		}
	}
}

func TestConfirmTokenExpires(t *testing.T) {
	var w writeConfirm
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	tok, err := w.issue("k", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.take(tok, "k", now.Add(confirmTTL+1)); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Errorf("expired token: %v", err)
	}
	for i := 0; i < 20; i++ {
		if _, err := w.issue("k", now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.issue("k", now); err == nil {
		t.Error("no cap on open previews")
	}
}
