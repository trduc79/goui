package shellx

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSSISOutputMapRejectsUnreviewedPaths(t *testing.T) {
	scopes := []BlobScope{{Account: "acct", Container: "raw", Prefix: "orders"}}
	for _, contents := range []string{
		`{"packages":{"Ops/Load/Orders.dtsx":["other/raw/orders/x.csv"]}}`,
		`{"packages":{"Ops/Load/Orders.dtsx":["acct/raw/orders/x.csv","acct/raw/orders/x.csv"]}}`,
		`{"packages":{"Ops/Load/Orders.dtsx":["acct/raw/orders/a","acct/raw/orders/b","acct/raw/orders/c","acct/raw/orders/d"]}}`,
	} {
		path := filepath.Join(t.TempDir(), "outputs.json")
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := loadSSISOutputs(path, scopes); err == nil {
			t.Errorf("accepted unsafe SSIS output map: %s", contents)
		}
	}
	path := filepath.Join(t.TempDir(), "outputs.json")
	if err := os.WriteFile(path, []byte(`{"packages":{"Ops/Load/Orders.dtsx":["acct/raw/orders/"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Families: []string{"az"}, Dir: t.TempDir(), BlobAllow: scopes, SSISOutputsPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.ssisOutputs["Ops/Load/Orders.dtsx"]) != 1 {
		t.Fatal("reviewed output map was not installed")
	}
}

func TestSSISOutputMapAcceptsPipelineComponents(t *testing.T) {
	scopes := []BlobScope{{Account: "acct", Container: "raw", Prefix: "orders"}}
	path := filepath.Join(t.TempDir(), "outputs.json")
	contents := `{"components":{"PL_Load":{"extract_orders":["acct/raw/orders/latest.csv"]}}}`
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Families: []string{"az"}, Dir: t.TempDir(), BlobAllow: scopes, SSISOutputsPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.ssisComponentOutputs["PL_Load"]["extract_orders"]; len(got) != 1 || got[0] != "acct/raw/orders/latest.csv" {
		t.Fatalf("reviewed component map was not installed: %v", got)
	}
}

func TestADFSSISOutputsFindsRuntimeAndMappedLeases(t *testing.T) {
	const run = "11111111-1111-1111-1111-111111111111"
	s, calls := recipeSvc(t, map[string]string{
		"datafactory pipeline-run show": `{"runId":"` + run + `","runStart":"2026-03-10T05:00:00Z","runEnd":"2026-03-10T06:00:00Z"}`,
		"datafactory activity-run query-by-pipeline-run": `{"value":[
		 {"activityName":"theobald","activityType":"ExecuteSSISPackage","status":"Failed",
		  "input":{"packageLocation":{"packagePath":"Ops/Load/Orders.dtsx"}},
		  "output":{"outputBlobUrl":"https://acct.blob.core.windows.net/raw/orders/a.csv?sig=secret"}}]}`,
		"storage blob show": `{"name":"orders/a.csv","lease":"locked","modified":"2026-03-10T05:15:00Z"}`,
		"storage blob list": `[{"name":"orders/batch/b.csv","lease":"locked","modified":"2026-03-10T05:16:00Z"},
		 {"name":"orders/batch/c.csv","lease":"locked","modified":"2026-03-10T05:17:00Z"},
		 {"name":"orders/batch2/wrong.csv","lease":"locked","modified":"2026-03-10T05:17:00Z"},
		 {"name":"orders/batch/ok.csv","lease":"unlocked","modified":"2026-03-10T05:18:00Z"}]`,
	})
	s.cfg.BlobAllow = []BlobScope{{Account: "acct", Container: "raw", Prefix: "orders"}}
	s.ssisOutputs = map[string][]string{"Ops/Load/Orders.dtsx": {"acct/raw/orders/batch/"}}
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.ssis-outputs", run))
	if err != nil {
		t.Fatal(err)
	}
	cols, rr := rows(t, out)
	if strings.Join(cols, ",") != "activity,package,blob,source,lease,modified,note" || len(rr) != 3 {
		t.Fatalf("cols = %v rows = %v", cols, rr)
	}
	if decodeReply(t, out)["more"] == true {
		t.Fatal("a sibling prefix incorrectly marked the candidate list incomplete")
	}
	for _, row := range rr {
		if row[4] != "locked" || row[6] != "candidate; confirm before any lease break" {
			t.Errorf("unsafe lease candidate: %v", row)
		}
	}
	var narrowed bool
	for _, call := range *calls {
		if strings.Contains(strings.Join(call, " "), "--prefix orders/batch/") {
			narrowed = true
		}
	}
	if !narrowed {
		t.Errorf("blob list was not narrowed to the mapped folder: %v", *calls)
	}
	if strings.Contains(string(out), "secret") {
		t.Fatalf("SAS escaped in output: %s", out)
	}
	for _, call := range *calls {
		if strings.Contains(strings.Join(call, " "), "lease break") {
			t.Fatalf("recipe attempted a write: %v", call)
		}
	}
}

func TestADFSSISOutputsMissingMappingIsExplicit(t *testing.T) {
	const run = "11111111-1111-1111-1111-111111111111"
	s, calls := recipeSvc(t, map[string]string{
		"datafactory pipeline-run show": `{"runId":"` + run + `","runStart":"2026-03-10T05:00:00Z","runEnd":"2026-03-10T06:00:00Z"}`,
		"datafactory activity-run query-by-pipeline-run": `{"value":[
		 {"activityName":"theobald","activityType":"ExecuteSSISPackage","status":"Failed",
		  "input":{"packageLocation":{"packagePath":"Ops/Load/Orders.dtsx"}}}]}`,
	})
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.ssis-outputs", run))
	if err != nil {
		t.Fatal(err)
	}
	_, rr := rows(t, out)
	if len(rr) != 1 || !strings.Contains(rr[0][6].(string), "add a reviewed component or package mapping") {
		t.Fatalf("missing mapping was hidden: %v", rr)
	}
	if len(*calls) != 2 {
		t.Errorf("unexpected blob query or rerun: %v", *calls)
	}
}

func TestSSISOutputInferenceIgnoresInputSourceAndUnapprovedPath(t *testing.T) {
	a := whyActivity{
		Input: mustObj(t, `{"sourceBlobUrl":"https://acct.blob.core.windows.net/raw/orders/source.csv",
			"outputFile":"https://other.blob.core.windows.net/raw/orders/unknown.csv"}`),
		Output: mustObj(t, `{"sourceBlobUrl":"https://acct.blob.core.windows.net/raw/orders/source.csv",
			"outputFiles":["https://acct.blob.core.windows.net/raw/orders/result.csv?sig=private"]}`),
	}
	found := inferSSISBlobs(a, nil, []BlobScope{{Account: "acct", Container: "raw", Prefix: "orders"}})
	if len(found) != 1 || found[0].path != "acct/raw/orders/result.csv" {
		t.Fatalf("unsafe or missing candidates: %+v", found)
	}
}

func TestADFSSISOutputsUsesStaticPackageWhenRuntimeOmitsIt(t *testing.T) {
	const run = "11111111-1111-1111-1111-111111111111"
	s, _ := recipeSvc(t, map[string]string{
		"datafactory pipeline-run show": `{"runId":"` + run + `","pipelineName":"PL_Load",
			"runStart":"2026-03-10T05:00:00Z","runEnd":"2026-03-10T06:00:00Z"}`,
		"datafactory activity-run query-by-pipeline-run": `{"value":[
		 {"activityName":"theobald","activityType":"ExecuteSSISPackage","status":"Failed"}]}`,
		"datafactory pipeline show": `{"activities":[{"name":"theobald","type":"ExecuteSSISPackage",
			"packageLocation":{"packagePath":"Ops/Load/Orders.dtsx"}}]}`,
		"storage blob show": `{"name":"orders/a.csv","lease":"locked"}`,
	})
	s.cfg.BlobAllow = []BlobScope{{Account: "acct", Container: "raw", Prefix: "orders"}}
	s.ssisOutputs = map[string][]string{"Ops/Load/Orders.dtsx": {"acct/raw/orders/a.csv"}}
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.ssis-outputs", run))
	if err != nil {
		t.Fatal(err)
	}
	_, rr := rows(t, out)
	if len(rr) != 1 || rr[0][1] != "Ops/Load/Orders.dtsx" || rr[0][4] != "locked" {
		t.Fatalf("static package mapping was missed: %v", rr)
	}
}

func TestADFSSISOutputsPrefersReviewedComponentMapping(t *testing.T) {
	const run = "11111111-1111-1111-1111-111111111111"
	s, _ := recipeSvc(t, map[string]string{
		"datafactory pipeline-run show": `{"runId":"` + run + `","pipelineName":"PL_Load",
			"runStart":"2026-03-10T05:00:00Z","runEnd":"2026-03-10T06:00:00Z"}`,
		"datafactory activity-run query-by-pipeline-run": `{"value":[
		 {"activityName":"extract_orders","activityType":"ExecuteSSISPackage","status":"Failed",
		  "input":{"packageLocation":{"packagePath":"Ops/Load/Orders.dtsx"}},
		  "output":{"outputBlobUrl":"https://acct.blob.core.windows.net/raw/orders/runtime.csv"}}]}`,
		"storage blob show": `{"name":"orders/component.csv","lease":"locked"}`,
	})
	s.cfg.BlobAllow = []BlobScope{{Account: "acct", Container: "raw", Prefix: "orders"}}
	s.ssisOutputs = map[string][]string{"Ops/Load/Orders.dtsx": {"acct/raw/orders/package.csv"}}
	s.ssisComponentOutputs = map[string]map[string][]string{
		"PL_Load": {"extract_orders": {"acct/raw/orders/component.csv"}},
	}
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.ssis-outputs", run))
	if err != nil {
		t.Fatal(err)
	}
	_, rr := rows(t, out)
	if len(rr) != 3 || rr[0][2] != "acct/raw/orders/component.csv" || rr[0][3] != "reviewed component map" {
		t.Fatalf("component mapping did not take precedence: %v", rr)
	}
}
