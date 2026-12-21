package mcp

import (
	"fmt"
	"os"
	"time"

	"goui/internal/radar"
)

// The Radar tools read the host's radar folder (GOUI_RADAR_DIR). They are
// read-only; notes and acknowledgements need the hub API and are not here yet.

// radarSession opens the folder the tools read.
func radarSession() (*radar.Session, error) {
	dir := os.Getenv("GOUI_RADAR_DIR")
	if dir == "" {
		return nil, fmt.Errorf("radar: set GOUI_RADAR_DIR to the Radar folder on this machine")
	}
	return radar.OpenSession(dir)
}

func radarTools() []tool {
	return []tool{
		{
			Name:        "radar_find",
			Description: "Search the Radar map for a dataset, table, pipeline, job or report by name. Returns the node key, display name, layer and the time it was last seen.",
			InputSchema: schema(map[string]any{
				"text": desc(pStr, "Part of a name, e.g. \"orders\" or \"Sales Daily\"."),
				"max":  desc(pInt, "At most this many results (default 20)."),
			}, "text"),
			run: func(a args) (any, error) {
				s, err := radarSession()
				if err != nil {
					return nil, err
				}
				return s.Find(a.str("text"), int(a.num("max", 20))), nil
			},
		},
		{
			Name:        "radar_lineage",
			Description: "Walk the Radar map from a node: everything upstream (where its data comes from) or downstream (what it feeds). Depth 0 means all.",
			InputSchema: schema(map[string]any{
				"node":      desc(pStr, "A node key from radar_find."),
				"direction": map[string]any{"type": "string", "enum": []string{"up", "down"}, "description": "up = its inputs, down = what it feeds (default up)."},
				"depth":     desc(pInt, "How many levels (default 0 = all)."),
			}, "node"),
			run: func(a args) (any, error) {
				s, err := radarSession()
				if err != nil {
					return nil, err
				}
				return s.Lineage(a.str("node"), a.str("direction") != "down", int(a.num("depth", 0))), nil
			},
		},
		{
			Name:        "radar_eta",
			Description: "Expected finish of a target (a table or report) from the timing model, with its critical path and, when a due time is given, the slack (negative means it cannot make it).",
			InputSchema: schema(map[string]any{
				"target": desc(pStr, "A node key from radar_find."),
				"due":    desc(pStr, "Optional due time, RFC3339, e.g. 2026-12-22T08:00:00Z."),
			}, "target"),
			run: func(a args) (any, error) {
				s, err := radarSession()
				if err != nil {
					return nil, err
				}
				var due time.Time
				if v := a.str("due"); v != "" {
					if due, err = time.Parse(time.RFC3339, v); err != nil {
						return nil, fmt.Errorf("due: %v", err)
					}
				}
				return s.ETA(a.str("target"), due, time.Now()), nil
			},
		},
		{
			Name:        "radar_why",
			Description: "Live root-cause walk of one Azure Data Factory run through the helper (needs -shell az): the chain from the top pipeline to the activity that really failed, with its category, signature and the data involved. Prefer this over goui_remote_adf when you start from a run.",
			InputSchema: schema(map[string]any{
				"run": desc(pStr, "A pipeline run id (a GUID or a #short id)."),
			}, "run"),
			run: func(a args) (any, error) {
				id := a.str("run")
				if id == "" {
					return nil, fmt.Errorf("run: give a run id")
				}
				return runRemoteShell("adf", nil, []string{"why", id}, shellSecs(a))
			},
		},
	}
}
