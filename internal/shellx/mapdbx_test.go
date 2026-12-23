package shellx

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"goui/internal/radar"
)

func TestMapDbxUsesSelectedJobAndIngestsDependencies(t *testing.T) {
	s, _ := newTestService(t, "az", func(c *Config) {
		c.DbxProfiles = map[string]DbxProfile{"prod": {Profile: "prod-p"}}
	})
	calls := 0
	s.dbxExec = func(ctx context.Context, exe string, args, env []string) (procResult, error) {
		calls++
		if !strings.HasPrefix(strings.Join(args, " "), "jobs get 42 ") {
			t.Fatalf("unexpected CLI call: %v", args)
		}
		return procResult{Stdout: []byte(`{"settings":{"tasks":[
			{"task_key":"extract","notebook_task":{"notebook_path":"/secret/source"}},
			{"task_key":"load","depends_on":[{"task_key":"extract"}],
			 "notebook_task":{"notebook_path":"/secret/load"}}]}}`)}, nil
	}
	out, err := s.Recipe(context.Background(), recipeArg(t, "map.dbx", "42", "ws=prod"))
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || strings.Contains(string(out), "/secret/") {
		t.Fatalf("map fetched %d jobs or leaked notebook paths: %s", calls, out)
	}
	cols, rows := rows(t, out)
	if len(rows) != 6 {
		t.Fatalf("map rows = %v", rows)
	}
	var mapped []radar.MapRow
	for _, row := range rows {
		record := radar.MapRow{}
		for i, col := range cols {
			record[col] = fmt.Sprint(row[i])
		}
		mapped = append(mapped, record)
	}
	graph := radar.NewGraph()
	if n := radar.IngestObserved(graph, mapped, time.Now()); n != 6 {
		t.Fatalf("ingested %d of 6 map rows", n)
	}
	job := "dbx:prod/job:42"
	if !graph.HasEdge(job, radar.EdgeCalls, job+"/task:extract") ||
		!graph.HasEdge(job+"/task:extract", radar.EdgeDepends, job+"/task:load") {
		t.Fatalf("missing Databricks task lineage: %+v", graph.Edges())
	}
	if _, err := s.Recipe(context.Background(), recipeArg(t, "map.dbx", "42", "ws=unknown")); err == nil {
		t.Fatal("unconfigured workspace was accepted")
	}
}
