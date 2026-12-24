package shellx

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type adfBaseline struct {
	Runs       []json.RawMessage            `json:"runs"`
	Activities map[string][]json.RawMessage `json:"activities"`
}

func baselineService(t *testing.T, name string) (*Service, adfBaseline) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "adf", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture adfBaseline
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	s, _ := recipeSvc(t, nil)
	s.now = func() time.Time { return time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC) }
	s.runAz = func(_ context.Context, args []string) (procResult, error) {
		path := strings.Join(azPath(args), " ")
		id := ""
		for i := range args {
			if args[i] == "--run-id" && i+1 < len(args) {
				id = args[i+1]
			}
		}
		var answer any
		switch path {
		case "datafactory pipeline-run query-by-factory":
			answer = map[string]any{"value": fixture.Runs}
		case "datafactory pipeline-run show":
			for _, run := range fixture.Runs {
				var key struct {
					RunID string `json:"runId"`
				}
				if err := json.Unmarshal(run, &key); err != nil {
					return procResult{}, err
				}
				if key.RunID == id {
					answer = run
					break
				}
			}
		case "datafactory activity-run query-by-pipeline-run":
			if acts, ok := fixture.Activities[id]; ok {
				answer = map[string]any{"value": acts}
			}
		}
		if answer == nil {
			return procResult{Exit: 1, Stderr: fmt.Sprintf("fixture has no %s for %s", path, id)}, nil
		}
		out, err := json.Marshal(answer)
		return procResult{Stdout: out}, err
	}
	return s, fixture
}

func TestADFOfflineBaselines(t *testing.T) {
	for _, tc := range []struct {
		name, failedRun, activity, code, category string
	}{
		{"theobald", "11111111-1111-4111-8111-111111111111", "Extract_Package", "2906", "ssis"},
		{"dap03", "33333333-3333-4333-8333-333333333333", "If_Files_Exist", "InvalidTemplate", ""},
		{"amimo", "66666666-6666-4666-8666-666666666666", "Delete_Snapshot", "2015", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, fixture := baselineService(t, tc.name)
			ctx := context.Background()
			out, err := s.Recipe(ctx, recipeArg(t, "adf.runs", "since=96h"))
			if err != nil {
				t.Fatal(err)
			}
			_, runRows := rows(t, out)
			if len(runRows) != len(fixture.Runs) {
				t.Fatalf("runs: got %d, want %d", len(runRows), len(fixture.Runs))
			}
			for id, acts := range fixture.Activities {
				out, err = s.Recipe(ctx, recipeArg(t, "adf.acts", id))
				if err != nil {
					t.Fatal(err)
				}
				_, activityRows := rows(t, out)
				if len(activityRows) != len(acts) {
					t.Errorf("%s: got %d activities, want %d", id, len(activityRows), len(acts))
				}
			}
			out, err = s.Recipe(ctx, recipeArg(t, "adf.why", tc.failedRun))
			if err != nil {
				t.Fatal(err)
			}
			_, chain := rows(t, out)
			found := false
			for _, step := range chain {
				if step[1] == tc.activity && step[5] == tc.code {
					found = true
					if tc.category != "" && step[6] != tc.category {
						t.Errorf("category for %s: %v", tc.activity, step[6])
					}
				}
			}
			if !found {
				t.Errorf("missing failed leaf %s (%s) in %v", tc.activity, tc.code, chain)
			}
		})
	}
}
