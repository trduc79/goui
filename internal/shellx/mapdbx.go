package shellx

import (
	"context"
	"fmt"
	"os"
	"strings"
)

// mapDbx reads one explicitly selected job; it never enumerates a workspace.
func mapDbx(ctx context.Context, c *recipeCall) (*Table, error) {
	runner, err := c.dbxRunner()
	if err != nil {
		return nil, err
	}
	id := c.p["id"]
	tasks, err := dbxJob(ctx, runner, os.Environ(), id)
	if err != nil {
		return nil, err
	}
	const maxTasks = 100
	if len(tasks.Rows) > maxTasks {
		return nil, fmt.Errorf("map.dbx: job %s has %d tasks; limit is %d", id, len(tasks.Rows), maxTasks)
	}
	job := "dbx:" + runner.Alias + "/job:" + id
	out := &Table{Cols: []string{"from", "to", "kind", "src", "conf", "name", "type"},
		Rows: [][]any{{job, "", "node", "dbx", "high", id, "job"}}}
	known := make(map[string]string, len(tasks.Rows))
	for _, row := range tasks.Rows {
		key := strings.TrimSpace(fmt.Sprint(row[0]))
		node := job + "/task:" + key
		if key == "" || len(node) > 128 {
			return nil, fmt.Errorf("map.dbx: invalid task key in job %s", id)
		}
		if _, exists := known[key]; exists {
			return nil, fmt.Errorf("map.dbx: duplicate task key %q", key)
		}
		known[key] = node
		out.Rows = append(out.Rows,
			[]any{node, "", "node", "dbx", "high", Redact(key), fmt.Sprint(row[1])},
			[]any{job, node, "calls", "dbx", "high", "", ""})
	}
	for _, row := range tasks.Rows {
		to := known[strings.TrimSpace(fmt.Sprint(row[0]))]
		for _, dep := range strings.Split(fmt.Sprint(row[3]), ",") {
			if dep = strings.TrimSpace(dep); dep == "" {
				continue
			}
			from, ok := known[dep]
			if !ok {
				return nil, fmt.Errorf("map.dbx: task %s depends on an unknown task", row[0])
			}
			out.Rows = append(out.Rows, []any{from, to, "depends", "dbx", "high", "", ""})
		}
	}
	return out, nil
}
