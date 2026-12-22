package shellx

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"goui/internal/shellreq"
)

func recipeArg(t *testing.T, name string, args ...string) string {
	t.Helper()
	b, err := json.Marshal(shellreq.RecipeReq{Name: name, Args: args})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// recipeSvc is a service whose az answers from a table keyed by the command path.
func recipeSvc(t *testing.T, answers map[string]string) (*Service, *[][]string) {
	t.Helper()
	s, calls := newTestService(t, "az", nil)
	s.now = func() time.Time { return time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC) }
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		*calls = append(*calls, args)
		key := strings.Join(azPath(args), " ")
		for _, a := range args {
			if a == "--continuation-token" {
				key += " page2"
			}
		}
		out, ok := answers[key]
		if !ok {
			return procResult{Exit: 1, Stderr: "no answer for " + key}, nil
		}
		return procResult{Stdout: []byte(out)}, nil
	}
	if _, err := s.Ctx(context.Background(), `{"op":"set","kv":{"rg":"rg-data","df":"adf-prod"}}`); err != nil {
		t.Fatal(err)
	}
	return s, calls
}

func rows(t *testing.T, out []byte) ([]string, [][]any) {
	t.Helper()
	rep := decodeReply(t, out)
	var rr [][]any
	for _, r := range rep["rows"].([]any) {
		rr = append(rr, r.([]any))
	}
	return toStrings(rep["cols"]), rr
}

const runsPage1 = `{"continuationToken":"tok1","value":[
 {"pipelineName":"load_sales","status":"Failed","runStart":"2026-03-10T08:00:00.0000000Z","durationInMs":65000,"runId":"11111111-2222-3333-4444-555555555555","message":"Copy failed:\nlogin error"},
 {"pipelineName":"load_sales","status":"Succeeded","runStart":"2026-03-10T06:00:00.0000000Z","durationInMs":30000,"runId":"11111111-2222-3333-4444-555555555556","message":""}]}`
const runsPage2 = `{"continuationToken":null,"value":[
 {"pipelineName":"nightly","status":"Failed","runStart":"2026-03-10T09:30:00.0000000Z","durationInMs":1000,"runId":"11111111-2222-3333-4444-555555555557","message":"boom"},
 {"pipelineName":"nightly","status":"InProgress","runStart":"2026-03-10T10:30:00.0000000Z","durationInMs":null,"runId":"11111111-2222-3333-4444-555555555558","message":""}]}`

// -disk-raw reaches a recipe's disk export too (the sql. family redacts).
func TestRecipeDiskRaw(t *testing.T) {
	const card = "4111111111111111"
	for _, raw := range []bool{false, true} {
		fams, _ := ParseFamilies("sql")
		s, err := New(Config{Families: fams, Dir: t.TempDir(), Redact: true, DiskRaw: raw,
			SQLHosts: map[string]SQLHost{"rpt": {Server: "h", Auth: "windows"}}})
		if err != nil {
			t.Fatal(err)
		}
		s.runSQL = func(ctx context.Context, in sqlInput) (procResult, error) {
			return procResult{Stdout: []byte(`{"cols":["note"],"rows":[["card ` + card + `"]]}`)}, nil
		}
		fe := &fakeExport{}
		s.SetExporter(fe.fn)
		b, _ := json.Marshal(shellreq.RecipeReq{Name: "sql.top", Args: []string{"dbo.t", "5", "host=rpt"}, Opts: shellreq.Opts{To: shellreq.ToDisk}})
		if _, err := s.Recipe(context.Background(), string(b)); err != nil {
			t.Fatal(err)
		}
		if hasCard := strings.Contains(fmt.Sprint(fe.rows), card); hasCard != raw {
			t.Errorf("raw=%v: card present=%v in %v", raw, hasCard, fe.rows)
		}
	}
}

func TestRecipeRunsPagesAndShapes(t *testing.T) {
	s, calls := recipeSvc(t, map[string]string{
		"datafactory pipeline-run query-by-factory":       runsPage1,
		"datafactory pipeline-run query-by-factory page2": runsPage2,
	})
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.runs", "since=6h", "status=failed"))
	if err != nil {
		t.Fatal(err)
	}
	cols, rr := rows(t, out)
	if strings.Join(cols, ",") != "pipeline,status,start,s,run,msg" {
		t.Errorf("cols = %v", cols)
	}
	if len(rr) != 4 {
		t.Fatalf("rows = %d, want 4 (two pages)", len(rr))
	}
	// Newest first.
	if rr[0][0] != "nightly" || rr[0][3] != nil && fmt.Sprint(rr[0][3]) != "<nil>" && rr[0][1] != "InProgress" {
		t.Errorf("first row = %v", rr[0])
	}
	// The window and the filter reached az; the status was normalised to its case.
	first := strings.Join((*calls)[0], " ")
	for _, want := range []string{"-g rg-data", "--factory-name adf-prod", "--last-updated-after 2026-03-10T06:00:00Z", "--last-updated-before 2026-03-10T12:00:00Z",
		"--filters operand=Status operator=Equals values=Failed"} {
		if !strings.Contains(first, want) {
			t.Errorf("argv lacks %q: %s", want, first)
		}
	}
	if !strings.Contains(strings.Join((*calls)[1], " "), "--continuation-token tok1") {
		t.Errorf("second page did not use the token: %v", (*calls)[1])
	}
	// Run ids became short ids the host can use.
	run := fmt.Sprint(rr[0][4])
	if !strings.HasPrefix(run, "#") {
		t.Errorf("run id not shortened: %s", run)
	}
	if _, err := s.ctx.expandID(run); err != nil {
		t.Errorf("short id not registered: %v", err)
	}
}

func TestRecipeNeedsContext(t *testing.T) {
	s, _ := newTestService(t, "az", nil)
	_, err := s.Recipe(context.Background(), recipeArg(t, "adf.pipelines"))
	if err == nil || !strings.Contains(err.Error(), "ctx set rg=") {
		t.Fatalf("err = %v", err)
	}
	// rg= and df= on the call stand in for the context.
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		return procResult{Stdout: []byte(`[{"name":"p1","activities":[{},{}],"parameters":{"a":1,"b":2},"folder":{"name":"f"}}]`)}, nil
	}
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.pipelines", "rg=g1", "df=d1"))
	if err != nil {
		t.Fatal(err)
	}
	cols, rr := rows(t, out)
	if strings.Join(cols, ",") != "name,folder,acts,params" || fmt.Sprint(rr[0]) != "[p1 f 2 a,b]" {
		t.Errorf("%v %v", cols, rr)
	}
}

func TestRecipeBadArguments(t *testing.T) {
	s, _ := recipeSvc(t, nil)
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"adf.nope", nil, "unknown recipe"},
		{"adf.runs", []string{"since=9999d"}, "since"},
		{"adf.runs", []string{"since=soon"}, "duration"},
		{"adf.runs", []string{"status=Exploded"}, "not one of"},
		{"adf.runs", []string{"pipeline=a;b"}, "valid name"},
		{"adf.runs", []string{"pipeline=--debug"}, "valid name"},
		{"adf.runs", []string{"rg=-x"}, "valid name"},
		{"adf.runs", []string{"since=1h", "since=2h"}, "twice"},
		{"adf.factories", []string{"more"}, "unexpected"},
		{"adf.run", nil, "required"},
		{"adf.run", []string{"not-an-id"}, "run id"},
		{"adf.acts", []string{"#00000000"}, "not an id this helper has seen"},
		{"adf.pipeline", nil, "required"},
	} {
		_, err := s.Recipe(context.Background(), recipeArg(t, c.name, c.args...))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %v: err = %v, want %q", c.name, c.args, err, c.want)
		}
		if err2 := CheckRecipe(c.name, c.args); (err2 == nil) != (c.want == "not an id this helper has seen") {
			t.Errorf("CheckRecipe(%s %v) = %v", c.name, c.args, err2)
		}
	}
}

func TestRecipeActsUsesRunWindowAndShortID(t *testing.T) {
	s, calls := recipeSvc(t, map[string]string{
		"datafactory pipeline-run show": `{"pipelineName":"p","status":"Failed","runStart":"2026-03-09T10:00:00.0000000+00:00","runEnd":"2026-03-09T10:20:00.0000000+00:00","durationInMs":1200000,"runId":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}`,
		"datafactory activity-run query-by-pipeline-run": `[
		 {"activityName":"copy","activityType":"Copy","status":"Failed","activityRunStart":"2026-03-09T10:05:00Z","durationInMs":5000,"error":{"message":"timeout"}},
		 {"activityName":"lookup","activityType":"Lookup","status":"Succeeded","activityRunStart":"2026-03-09T10:01:00Z","durationInMs":1000,"error":{}}]`,
	})
	short := s.ctx.Short("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee")
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.acts", short))
	if err != nil {
		t.Fatal(err)
	}
	cols, rr := rows(t, out)
	if strings.Join(cols, ",") != "activity,type,status,start,s,err" || len(rr) != 2 || rr[0][0] != "lookup" || rr[1][5] != "timeout" {
		t.Errorf("%v %v", cols, rr)
	}
	if rr[0][1] != "Lookup" || fmt.Sprint(rr[1][4]) != "5" {
		t.Errorf("row = %v", rr)
	}
	act := strings.Join((*calls)[1], " ")
	for _, want := range []string{"--run-id aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "--last-updated-after 2026-03-09T09:00:00Z", "--last-updated-before 2026-03-09T11:20:00Z"} {
		if !strings.Contains(act, want) {
			t.Errorf("argv lacks %q: %s", want, act)
		}
	}
	// A status filter is applied on the helper.
	out, err = s.Recipe(context.Background(), recipeArg(t, "adf.acts", short, "status=Failed"))
	if err != nil {
		t.Fatal(err)
	}
	if _, rr = rows(t, out); len(rr) != 1 || rr[0][0] != "copy" {
		t.Errorf("filtered rows = %v", rr)
	}
}

func TestRecipeHealthGroupsByPipeline(t *testing.T) {
	s, _ := recipeSvc(t, map[string]string{
		"datafactory pipeline-run query-by-factory":       runsPage1,
		"datafactory pipeline-run query-by-factory page2": runsPage2,
	})
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.health"))
	if err != nil {
		t.Fatal(err)
	}
	cols, rr := rows(t, out)
	if strings.Join(cols, ",") != "pipeline,ok,failed,running,last_fail,last_msg" || len(rr) != 2 {
		t.Fatalf("%v %v", cols, rr)
	}
	// Both pipelines have one failure; ties sort by name.
	if rr[0][0] != "load_sales" || fmt.Sprint(rr[0][1:4]) != "[1 1 0]" || rr[1][0] != "nightly" || fmt.Sprint(rr[1][1:4]) != "[0 1 1]" {
		t.Errorf("rows = %v", rr)
	}
	if !strings.Contains(fmt.Sprint(rr[0][5]), "Copy failed") {
		t.Errorf("last_msg = %v", rr[0][5])
	}
}

func TestRecipePipelineActivities(t *testing.T) {
	s, _ := recipeSvc(t, map[string]string{
		"datafactory pipeline show": `{"name":"load_sales","activities":[
		 {"name":"lookup","type":"Lookup","dependsOn":[],"typeProperties":{"dataset":{"referenceName":"ds_cfg","type":"DatasetReference"}}},
		 {"name":"copy","type":"Copy","dependsOn":[{"activity":"lookup","dependencyConditions":["Succeeded"]}],
		  "inputs":[{"referenceName":"ds_src"}],"outputs":[{"referenceName":"ds_dst"}]},
		 {"name":"run_package","type":"ExecuteSSISPackage","typeProperties":{"packageLocation":{"type":"SSISDB","packagePath":"Ops/Load/Orders.dtsx"}}}]}`,
	})
	out, err := s.Recipe(context.Background(), recipeArg(t, "adf.pipeline", "load_sales"))
	if err != nil {
		t.Fatal(err)
	}
	_, rr := rows(t, out)
	if len(rr) != 3 || fmt.Sprint(rr[0]) != "[lookup Lookup  ds_cfg ]" || fmt.Sprint(rr[1]) != "[copy Copy lookup ds_src,ds_dst ]" ||
		fmt.Sprint(rr[2]) != "[run_package ExecuteSSISPackage   Ops/Load/Orders.dtsx]" {
		t.Errorf("rows = %v", rr)
	}
	s, _ = recipeSvc(t, map[string]string{
		"datafactory pipeline show": `{"activities":[{"name":"flat","type":"ExecuteSSISPackage",
			"packageLocation":{"packagePath":"Ops/Load/Flat.dtsx"}}]}`,
	})
	out, err = s.Recipe(context.Background(), recipeArg(t, "adf.pipeline", "load_sales"))
	if err != nil {
		t.Fatal(err)
	}
	_, rr = rows(t, out)
	if len(rr) != 1 || rr[0][4] != "Ops/Load/Flat.dtsx" {
		t.Fatalf("flattened ADF SSIS package path was missed: %v", rr)
	}
}

func TestRecipeAzFamilyOffAndAllowlistStillApplies(t *testing.T) {
	// Without the az family the recipe is refused before anything runs.
	s, _ := newTestService(t, "ps", nil)
	if _, err := s.Recipe(context.Background(), recipeArg(t, "adf.factories")); err == nil || !strings.Contains(err.Error(), "az family") {
		t.Errorf("err = %v", err)
	}
	// Every az command a recipe builds is on the allowlist.
	s, calls := recipeSvc(t, map[string]string{})
	for _, r := range recipeList() {
		args := []string{}
		for _, p := range r.Params {
			if p.Required {
				if p.Kind == "id" {
					args = append(args, "11111111-2222-3333-4444-555555555555")
				} else {
					args = append(args, "x")
				}
			}
		}
		_, _ = s.Recipe(context.Background(), recipeArg(t, r.Name, args...))
	}
	if len(*calls) < 10 {
		t.Fatalf("only %d az calls were made", len(*calls))
	}
	for _, c := range *calls {
		// runAz sees the resolved argv plus -o json --only-show-errors.
		argv := c[:len(c)-3]
		if len(argv) >= 2 && argv[0] == "account" && argv[1] == "get-access-token" {
			continue // the helper's own token fetch (internal, never a caller command)
		}
		if err := CheckAz(argv); err != nil {
			t.Errorf("recipe built a refused command %v: %v", c, err)
		}
	}
}

func TestRecipeFamiliesParse(t *testing.T) {
	if _, err := ParseFamilies("adf"); err == nil || !strings.Contains(err.Error(), "az family") {
		t.Errorf("adf: %v", err)
	}
	if f, err := ParseFamilies("sql,az"); err != nil || len(f) != 2 {
		t.Errorf("sql,az: %v %v", f, err)
	}
}
