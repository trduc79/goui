package shellx

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// fakeWhy answers the walk from fixtures: the activity runs and window of each
// pipeline run, by run id.
type fakeWhy struct {
	runs map[string][2]time.Time
	acts map[string][]whyActivity
}

func (f *fakeWhy) Run(ctx context.Context, runID string) (time.Time, time.Time, error) {
	t, ok := f.runs[runID]
	if !ok {
		return time.Time{}, time.Time{}, fmt.Errorf("no run %s", runID)
	}
	return t[0], t[1], nil
}

func (f *fakeWhy) Activities(ctx context.Context, runID string, from, to time.Time) ([]whyActivity, error) {
	return f.acts[runID], nil
}

func mustObj(t *testing.T, s string) *obj {
	t.Helper()
	v, err := decodeOrdered([]byte(s))
	if err != nil {
		t.Fatalf("fixture is not JSON: %v", err)
	}
	o, ok := v.(*obj)
	if !ok {
		t.Fatalf("fixture is not an object: %s", s)
	}
	return o
}

// whyAct builds one activity run starting at base+startMin.
func whyAct(t *testing.T, pipeline, runID, name, typ, status string, base time.Time, startMin, durMin int, code, msg, in, out string) whyActivity {
	t.Helper()
	a := whyActivity{
		Pipeline: pipeline, PipelineRunID: runID, Activity: name, Type: typ, Status: status,
		RunID: fmt.Sprintf("%s/%s@%d", runID, name, startMin), Start: base.Add(time.Duration(startMin) * time.Minute),
		ErrorCode: code, ErrorMessage: msg,
	}
	a.End = a.Start.Add(time.Duration(durMin) * time.Minute)
	a.DurationMS = int64(durMin * 60 * 1000)
	if in != "" {
		a.Input = mustObj(t, in)
	}
	if out != "" {
		a.Output = mustObj(t, out)
	}
	return a
}

func walkFixtures(t *testing.T, f *fakeWhy, runID string) []ChainStep {
	t.Helper()
	w := newWhyWalker(f, DefaultRules(), nil)
	if err := w.Walk(context.Background(), runID); err != nil {
		t.Fatal(err)
	}
	return w.Steps()
}

const pkMessage = "Violation of PRIMARY KEY constraint 'PK_Orders'. Cannot insert duplicate key in object 'dbo.Orders'. The duplicate key value is (12345)."

func TestWhyFollowsExecutePipelineChain(t *testing.T) {
	base := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	f := &fakeWhy{runs: map[string][2]time.Time{
		"runA": {base, base.Add(30 * time.Minute)},
		"runB": {base.Add(2 * time.Minute), base.Add(20 * time.Minute)},
		"runC": {base.Add(5 * time.Minute), base.Add(10 * time.Minute)},
	}, acts: map[string][]whyActivity{
		"runA": {whyAct(t, "PL_Master_Daily", "runA", "Exec_Sales", "ExecutePipeline", "Failed", base, 1, 5, "", "child failed", "", `{"pipelineRunId":"runB"}`),
			whyAct(t, "PL_Master_Daily", "runA", "After_Fail", "Copy", "Skipped", base, 7, 1, "", "", "", "")},
		"runB": {whyAct(t, "PL_Sales_Load", "runB", "Exec_Stage", "ExecutePipeline", "Failed", base, 2, 3, "", "child failed", "", `{"pipelineRunId":"runC"}`)},
		"runC": {whyAct(t, "PL_Stage_Orders", "runC", "Copy_Orders", "Copy", "Failed", base, 5, 2, "2200", pkMessage,
			`{"source":{"type":"RestSource","url":"https://api.orders.example/v2/orders?sig=SECRET","linkedServiceName":{"referenceName":"ls_api"},"dataset":{"referenceName":"ds_http"}},
			  "sink":{"type":"SqlSink","tableName":"dbo.Orders","linkedServiceName":{"referenceName":"ls_sql"}}}`,
			`{"rowsRead":51234,"rowsCopied":0}`)},
	}}
	steps := walkFixtures(t, f, "runA")
	if len(steps) != 3 {
		t.Fatalf("steps = %d: %+v", len(steps), steps)
	}
	if steps[0].Activity != "Exec_Sales" || steps[1].Activity != "Exec_Stage" {
		t.Errorf("chain = %+v", steps)
	}
	leaf := steps[2]
	if leaf.Activity != "Copy_Orders" || leaf.Cat != "copy.sink.dup" || leaf.Rule != "sql-pk-violation" || leaf.Sig == "" {
		t.Errorf("leaf = %+v", leaf)
	}
	if leaf.In != "ds_http via ls_api api:api.orders.example/v2/orders" {
		t.Errorf("in = %q", leaf.In)
	}
	if leaf.Out != "via ls_sql sql:ls_sql/dbo.Orders" {
		t.Errorf("out = %q", leaf.Out)
	}
	for _, st := range steps {
		if st.Activity == "After_Fail" {
			t.Errorf("a skipped activity became a root: %+v", st)
		}
	}
	if strings.Contains(fmt.Sprint(steps), "SECRET") || strings.Contains(leaf.Msg, "12345") {
		t.Errorf("a value leaked: %+v", steps)
	}
}

func TestWhyGroupsForEachIterations(t *testing.T) {
	base := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	acts := []whyActivity{
		whyAct(t, "PL_Loop", "runL", "Loop_Files", "ForEach", "Failed", base, 0, 30, "", "one or more iterations failed", "", ""),
		whyAct(t, "PL_Loop", "runL", "Load_File", "Copy", "Failed", base, 2, 1, "2200", pkMessage, "", ""),
		whyAct(t, "PL_Loop", "runL", "Load_File", "Copy", "Failed", base, 5, 1, "2200", pkMessage, "", ""),
		whyAct(t, "PL_Loop", "runL", "Load_File", "Copy", "Failed", base, 8, 1, "2200", pkMessage, "", ""),
		whyAct(t, "PL_Loop", "runL", "Load_File", "Copy", "Failed", base, 11, 1, "4999", "another problem entirely", "", ""),
	}
	f := &fakeWhy{
		runs: map[string][2]time.Time{"runL": {base, base.Add(time.Hour)}},
		acts: map[string][]whyActivity{"runL": acts},
	}
	steps := walkFixtures(t, f, "runL")
	if len(steps) != 3 {
		t.Fatalf("steps = %d: %+v", len(steps), steps)
	}
	if steps[0].Activity != "Loop_Files" {
		t.Errorf("first = %+v", steps[0])
	}
	grouped := steps[1]
	if grouped.N != 3 || !strings.Contains(grouped.Note, "3 of the iterations") {
		t.Errorf("group = %+v", grouped)
	}
	if steps[2].N != 0 || steps[2].Code != "4999" {
		t.Errorf("second group = %+v", steps[2])
	}
}

func TestWhyIfConditionAndFailDependency(t *testing.T) {
	base := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	acts := []whyActivity{
		whyAct(t, "PL_Check", "runI", "If_Check", "IfCondition", "Failed", base, 0, 10, "", "branch failed", "", ""),
		whyAct(t, "PL_Check", "runI", "chk_Flag", "Lookup", "Failed", base, 1, 1, "123", "no rows", "", ""),
		whyAct(t, "PL_Check", "runI", "Fail_NotReady", "Fail", "Failed", base, 4, 1, "", "the data is not ready", "", ""),
	}
	f := &fakeWhy{runs: map[string][2]time.Time{"runI": {base, base.Add(20 * time.Minute)}}, acts: map[string][]whyActivity{"runI": acts}}
	steps := walkFixtures(t, f, "runI")
	if len(steps) != 3 || steps[0].Activity != "If_Check" {
		t.Fatalf("steps = %+v", steps)
	}
	if steps[1].Activity != "chk_Flag" || steps[1].Cat != "dependency" {
		t.Errorf("lookup = %+v", steps[1])
	}
	if steps[2].Activity != "Fail_NotReady" || !strings.Contains(steps[2].After, "chk_Flag") {
		t.Errorf("fail = %+v", steps[2])
	}
}

func TestWhySwitchUntilAndParallelRoots(t *testing.T) {
	base := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	acts := []whyActivity{
		whyAct(t, "PL_Many", "runM", "Sw", "Switch", "Failed", base, 0, 4, "", "case failed", "", ""),
		whyAct(t, "PL_Many", "runM", "Copy_A", "Copy", "Failed", base, 1, 1, "1", "A failed", "", ""),
		whyAct(t, "PL_Many", "runM", "Until_Wait", "Until", "Failed", base, 5, 2, "", "timed out", "", ""),
		whyAct(t, "PL_Many", "runM", "Lookup_Again", "Lookup", "Failed", base, 6, 1, "", "Operation on target Lookup_Again timed out", "", ""),
		whyAct(t, "PL_Many", "runM", "Copy_B", "Copy", "Failed", base, 8, 1, "2", "B failed", "", ""),
	}
	f := &fakeWhy{runs: map[string][2]time.Time{"runM": {base, base.Add(time.Hour)}}, acts: map[string][]whyActivity{"runM": acts}}
	steps := walkFixtures(t, f, "runM")
	var leaves []string
	for _, st := range steps {
		if st.Cat != "" {
			leaves = append(leaves, st.Activity+":"+st.Cat)
		}
	}
	want := "Copy_A:unknown,Lookup_Again:timeout,Copy_B:unknown"
	if strings.Join(leaves, ",") != want {
		t.Errorf("leaves = %v, want %s (steps %+v)", leaves, want, steps)
	}
}

func TestWhyDepthLimit(t *testing.T) {
	base := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	f := &fakeWhy{runs: map[string][2]time.Time{}, acts: map[string][]whyActivity{}}
	for i := 0; i < 12; i++ {
		run, child := fmt.Sprintf("run%d", i), fmt.Sprintf("run%d", i+1)
		f.runs[run] = [2]time.Time{base, base.Add(time.Hour)}
		f.acts[run] = []whyActivity{whyAct(t, "P", run, fmt.Sprintf("Exec%d", i), "ExecutePipeline", "Failed", base, i, 1, "", "", "", fmt.Sprintf(`{"pipelineRunId":%q}`, child))}
	}
	steps := walkFixtures(t, f, "run0")
	if len(steps) != maxWhyDepth+2 {
		t.Fatalf("steps = %d: %+v", len(steps), steps)
	}
	last := steps[len(steps)-1]
	if last.Activity != "(depth limit)" || !strings.Contains(last.Note, "8") {
		t.Errorf("last = %+v", last)
	}
}

func TestWhyNothingFailed(t *testing.T) {
	base := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	f := &fakeWhy{
		runs: map[string][2]time.Time{"runS": {base, base.Add(time.Hour)}},
		acts: map[string][]whyActivity{"runS": {
			whyAct(t, "P", "runS", "A", "Copy", "Skipped", base, 1, 1, "", "", "", ""),
			whyAct(t, "P", "runS", "B", "Copy", "Cancelled", base, 2, 1, "", "", "", ""),
		}},
	}
	if steps := walkFixtures(t, f, "runS"); len(steps) != 0 {
		t.Errorf("steps = %+v", steps)
	}
}
