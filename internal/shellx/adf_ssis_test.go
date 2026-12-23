package shellx

import (
	"context"
	"strings"
	"testing"
)

const ssisADFRun = "11111111-1111-1111-1111-111111111111"

func ssisADFService(t *testing.T, acts string) *Service {
	t.Helper()
	s, _ := recipeSvc(t, map[string]string{
		"datafactory pipeline-run show":                  `{"runId":"` + ssisADFRun + `","runStart":"2026-03-10T05:00:00Z","runEnd":"2026-03-10T06:00:00Z"}`,
		"datafactory activity-run query-by-pipeline-run": acts,
	})
	families, err := ParseFamilies("az,sql")
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.Families = families
	s.cfg.SQLHosts = map[string]SQLHost{
		"first":  {Server: "server-a", Database: "SSISDB", Auth: "windows"},
		"second": {Server: "server-b", Database: "SSISDB", Auth: "windows"},
	}
	return s
}

func TestADFSSISFindsExactExecutionOnConfiguredProfile(t *testing.T) {
	s := ssisADFService(t, `{"value":[
	 {"activityName":"run_package","activityType":"ExecuteSSISPackage","status":"Succeeded",
	  "activityRunStart":"2026-03-10T05:10:00Z",
	  "input":{"packageLocation":{"packagePath":"Ops/Load/Orders.dtsx"}},
	  "output":{"executionId":4177}},
	 {"activityName":"copy","activityType":"Copy","status":"Succeeded"}]}`)
	var hosts []string
	s.runSQL = func(_ context.Context, in sqlInput) (procResult, error) {
		hosts = append(hosts, in.Host.Server)
		if !strings.Contains(in.Query, "execution_id = @p1") || len(in.Params) != 1 || in.Params[0] != "4177" {
			t.Errorf("query = %q, params = %v", in.Query, in.Params)
		}
		if in.Host.Server == "server-a" {
			return procResult{Stdout: []byte(`{"cols":["id","folder","project","pkg","state","start","end"],"rows":[]}`)}, nil
		}
		return procResult{Stdout: []byte(`{"cols":["id","folder","project","pkg","state","start","end"],
			"rows":[[4177,"Ops","Load","Orders.dtsx","succeeded","2026-03-10T05:10:00Z","2026-03-10T05:20:00Z"]]}`)}, nil
	}
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.ssis", ssisADFRun))
	if err != nil {
		t.Fatal(err)
	}
	cols, rr := rows(t, out)
	if strings.Join(cols, ",") != "activity,adf_state,package,execution,ssis_state,profile,start,end" {
		t.Fatalf("cols = %v", cols)
	}
	if len(rr) != 1 || rr[0][0] != "run_package" || rr[0][2] != "Ops/Load/Orders.dtsx" ||
		rr[0][4] != "succeeded" || rr[0][5] != "second" || len(hosts) != 2 {
		t.Fatalf("rows = %v, queried = %v", rr, hosts)
	}
}

func TestADFSSISMissingIDDoesNotGuessByPackage(t *testing.T) {
	s := ssisADFService(t, `{"value":[{"activityName":"run_package","activityType":"ExecuteSSISPackage",
		"status":"Failed","input":{"packageLocation":{"packagePath":"Ops/Load/Orders.dtsx"}}}]}`)
	s.runSQL = func(_ context.Context, _ sqlInput) (procResult, error) {
		t.Fatal("package name is not an execution identifier")
		return procResult{}, nil
	}
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.ssis", ssisADFRun))
	if err != nil {
		t.Fatal(err)
	}
	_, rr := rows(t, out)
	if len(rr) != 1 || rr[0][2] != "Ops/Load/Orders.dtsx" || rr[0][4] != "execution id unavailable" {
		t.Fatalf("rows = %v", rr)
	}
}

func TestADFSSISUsesHostDatabaseFingerprintWhenPresent(t *testing.T) {
	s := ssisADFService(t, `{"value":[{"activityName":"run_package","activityType":"ExecuteSSISPackage",
		"status":"Running","input":{"packageLocation":{"serverName":"SERVER-B","databaseName":"ssisdb",
		"packagePath":"Ops/Load/Orders.dtsx"}},"output":{"executionId":"4177"}}]}`)
	var hosts []string
	s.runSQL = func(_ context.Context, in sqlInput) (procResult, error) {
		hosts = append(hosts, in.Host.Server)
		return procResult{Stdout: []byte(`{"cols":["folder","project","pkg","state","start","end"],"rows":[["Ops","Load","Orders.dtsx","running",null,null]]}`)}, nil
	}
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.ssis", ssisADFRun))
	if err != nil {
		t.Fatal(err)
	}
	_, rr := rows(t, out)
	if len(hosts) != 1 || hosts[0] != "server-b" || len(rr) != 1 || rr[0][5] != "second" {
		t.Fatalf("queried = %v, rows = %v", hosts, rr)
	}
	if strings.Contains(string(out), "server-b") {
		t.Fatalf("SQL endpoint leaked: %s", out)
	}
	profiles, err := ssisProfiles(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ssisSourceProfile(whyActivity{Input: mustObj(t, `{"packageLocation":{"serverName":"unknown","databaseName":"SSISDB"}}`)}, profiles); err == nil {
		t.Fatal("unknown ADF host/database was accepted")
	}
}

func TestADFSSISRejectsAmbiguousAndInvalidIDs(t *testing.T) {
	s := ssisADFService(t, `{"value":[{"activityName":"run_package","activityType":"ExecuteSSISPackage",
		"status":"Failed","output":{"executionId":"4177; DROP"}}]}`)
	s.runSQL = func(_ context.Context, _ sqlInput) (procResult, error) {
		t.Fatal("invalid ID reached SQL")
		return procResult{}, nil
	}
	if _, err := s.Recipe(context.Background(), recipeArg(t, "adf.ssis", ssisADFRun)); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Fatalf("invalid ID: %v", err)
	}

	s = ssisADFService(t, `{"value":[{"activityName":"run_package","activityType":"ExecuteSSISPackage",
		"status":"Failed","output":{"executionId":"4177"}}]}`)
	s.runSQL = func(_ context.Context, _ sqlInput) (procResult, error) {
		return procResult{Stdout: []byte(`{"cols":["folder","project","pkg","state","start","end"],"rows":[["Ops","Load","Orders.dtsx","failed",null,null]]}`)}, nil
	}
	if _, err := s.Recipe(context.Background(), recipeArg(t, "adf.ssis", ssisADFRun)); err == nil || !strings.Contains(err.Error(), "multiple configured profiles") {
		t.Fatalf("ambiguous execution: %v", err)
	}
	s.cfg.SQLHosts["second"] = SQLHost{Server: "SERVER-A", Database: "ssisdb", Auth: "windows"}
	if _, err := s.Recipe(context.Background(), recipeArg(t, "adf.ssis", ssisADFRun)); err == nil || !strings.Contains(err.Error(), "same host/database") {
		t.Fatalf("duplicate profile: %v", err)
	}
}
