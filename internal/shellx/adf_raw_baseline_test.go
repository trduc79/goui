package shellx

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type rawADFManifest struct {
	Branches []struct {
		Factory      string `json:"factory"`
		Result       string `json:"result"`
		Root         string `json:"root"`
		RootPipeline string `json:"rootPipeline"`
		RootStatus   string `json:"rootStatus"`
		Trigger      struct {
			Type string `json:"type"`
			Name string `json:"name"`
		} `json:"trigger"`
		IDs []string `json:"ids"`
	} `json:"branches"`
}

type rawADFRun struct {
	RunID        string `json:"runId"`
	PipelineName string `json:"pipelineName"`
	RunGroupID   string `json:"runGroupId"`
	IsLatest     bool   `json:"isLatest"`
	Status       string `json:"status"`
	InvokedBy    struct {
		Type        string `json:"invokedByType"`
		Name        string `json:"name"`
		ParentRunID string `json:"pipelineRunId"`
	} `json:"invokedBy"`
}

type rawADFActivity struct {
	PipelineRunID string          `json:"pipelineRunId"`
	Status        string          `json:"status"`
	Error         json.RawMessage `json:"error"`
	Output        json.RawMessage `json:"output"`
}

func readRawADFFile(t *testing.T, path string, dst any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, dst); err != nil {
		t.Fatalf("%s: %v", filepath.Base(path), err)
	}
}

func TestADFRawOfflineReplay(t *testing.T) {
	dir := os.Getenv("GOUI_ADF_RAW_DIR")
	if dir == "" {
		t.Skip("set GOUI_ADF_RAW_DIR to the local, git-ignored raw capture directory")
	}
	var manifest rawADFManifest
	readRawADFFile(t, filepath.Join(dir, "manifest.json"), &manifest)
	if len(manifest.Branches) == 0 {
		t.Fatal("no captured branches")
	}
	var failedTheobald, rerunTheobald rawADFRun
	for _, branch := range manifest.Branches {
		t.Run(branch.Factory+"/"+branch.Result, func(t *testing.T) {
			if len(branch.IDs) == 0 || branch.IDs[0] != branch.Root {
				t.Fatal("branch must start at its root")
			}
			s, _ := recipeSvc(t, nil)
			s.runAz = func(_ context.Context, args []string) (procResult, error) {
				id := ""
				for i := range args {
					if args[i] == "--run-id" && i+1 < len(args) {
						id = args[i+1]
					}
				}
				filename := ""
				switch strings.Join(azPath(args), " ") {
				case "datafactory pipeline-run show":
					filename = id + ".run.json"
				case "datafactory activity-run query-by-pipeline-run":
					filename = id + ".activities.json"
				default:
					return procResult{}, fmt.Errorf("unexpected offline ADF request")
				}
				data, err := os.ReadFile(filepath.Join(dir, branch.Factory, filename))
				if err != nil {
					return procResult{}, err
				}
				return procResult{Stdout: data}, nil
			}
			var parentActivities []rawADFActivity
			for i, id := range branch.IDs {
				base := filepath.Join(dir, branch.Factory, id)
				var run rawADFRun
				readRawADFFile(t, base+".run.json", &run)
				if run.RunID != id {
					t.Fatalf("run %d has a mismatched ID", i)
				}
				if i == 0 {
					if branch.RootPipeline != run.PipelineName || branch.RootStatus != run.Status ||
						branch.Trigger.Type != run.InvokedBy.Type || branch.Trigger.Name != run.InvokedBy.Name {
						t.Fatal("manifest root metadata does not match the captured run")
					}
					if run.InvokedBy.Type != "Manual" && run.InvokedBy.Type != "ScheduleTrigger" {
						t.Fatalf("root invocation is %q, not a manual/scheduled trigger", run.InvokedBy.Type)
					}
					if run.InvokedBy.Name == "" || guidRe.MatchString(run.InvokedBy.Name) ||
						run.InvokedBy.ParentRunID != "" {
						t.Fatal("root has no named/manual trigger or has a parent pipeline run")
					}
					if branch.Factory == "theobald" {
						if branch.Result == "failed" {
							failedTheobald = run
						} else if branch.Result == "successful-manual-rerun" {
							rerunTheobald = run
						}
					}
				} else {
					if run.InvokedBy.Type != "PipelineActivity" || run.InvokedBy.ParentRunID != branch.IDs[i-1] {
						t.Fatalf("run %d does not point to its recorded parent", i)
					}
					linked := false
					for _, activity := range parentActivities {
						var output struct {
							ChildRunID string `json:"pipelineRunId"`
						}
						if len(activity.Output) > 0 && activity.Output[0] == '{' {
							if err := json.Unmarshal(activity.Output, &output); err != nil {
								t.Fatalf("invalid parent activity output: %v", err)
							}
						}
						if output.ChildRunID == id {
							linked = true
						}
					}
					if !linked {
						t.Fatalf("run %d has no ExecutePipeline link from its parent activities", i)
					}
				}
				var response struct {
					Value []rawADFActivity `json:"value"`
				}
				readRawADFFile(t, base+".activities.json", &response)
				if len(response.Value) == 0 {
					t.Fatalf("run %d has no captured activities", i)
				}
				for _, activity := range response.Value {
					if activity.PipelineRunID != id {
						t.Fatalf("run %d contains an activity from another run", i)
					}
				}
				out, err := s.Recipe(context.Background(), recipeArg(t, "adf.acts", id))
				if err != nil {
					t.Fatalf("offline recipe for run %d: %v", i, err)
				}
				_, activities := rows(t, out)
				if len(activities) != len(response.Value) {
					t.Fatalf("run %d: recipe returned %d of %d captured activities", i, len(activities), len(response.Value))
				}
				parentActivities = response.Value
				if i == len(branch.IDs)-1 {
					want := "Failed"
					if strings.HasPrefix(branch.Result, "successful") {
						want = "Succeeded"
					}
					if run.Status != want {
						t.Fatalf("leaf status %q, want %q", run.Status, want)
					}
					wantCode := map[string]string{
						"failed":           "2906",
						"empty-filter":     "InvalidTemplate",
						"notebook-failure": "3204",
						"offline-ir":       "2015",
					}[branch.Result]
					if wantCode != "" {
						foundCode := false
						for _, activity := range response.Value {
							var failure struct {
								Code string `json:"errorCode"`
							}
							if len(activity.Error) > 0 && activity.Error[0] == '{' {
								if err := json.Unmarshal(activity.Error, &failure); err != nil {
									t.Fatalf("invalid activity error: %v", err)
								}
							}
							if activity.Status == "Failed" && failure.Code == wantCode {
								foundCode = true
							}
						}
						if !foundCode {
							t.Fatalf("leaf has no failed activity with code %s", wantCode)
						}
					}
				}
			}
			if branch.Result == "failed" || branch.Result == "empty-filter" {
				out, err := s.Recipe(context.Background(), recipeArg(t, "adf.why", branch.Root))
				if err != nil {
					t.Fatalf("offline root-cause walk: %v", err)
				}
				_, chain := rows(t, out)
				wantCode := "2906"
				if branch.Result == "empty-filter" {
					wantCode = "InvalidTemplate"
				}
				found := false
				for _, step := range chain {
					if step[5] == wantCode {
						found = true
					}
				}
				if !found {
					t.Fatalf("root-cause chain did not reach code %s", wantCode)
				}
			}
		})
	}
	if failedTheobald.RunGroupID == "" || failedTheobald.RunGroupID != rerunTheobald.RunGroupID ||
		failedTheobald.Status != "Failed" || failedTheobald.IsLatest ||
		rerunTheobald.Status != "Succeeded" || !rerunTheobald.IsLatest ||
		failedTheobald.InvokedBy.Type != "ScheduleTrigger" || rerunTheobald.InvokedBy.Name != "Manual" {
		t.Fatal("Theobald comparison is not a later manual rerun of the scheduled failure")
	}
}
