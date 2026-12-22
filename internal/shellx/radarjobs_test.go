package shellx

import (
	"context"
	"strings"
	"testing"

	"goui/internal/shellx/radar"
)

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
	if err != nil || len(res) != 1 || res[0].Kind != "run" || !strings.Contains(res[0].Line, "FAILED") {
		t.Errorf("dbx = %+v, %v", res, err)
	}
	if _, err := j.Run(context.Background(), "nope"); err == nil {
		t.Error("an unknown job was accepted")
	}
}
