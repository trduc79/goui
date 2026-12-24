package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"goui/internal/radar"
)

// Read-only Radar tools use GOUI_RADAR_DIR; writes use the localhost hub API.

// radarSession opens the folder the tools read.
func radarSession() (*radar.Session, error) {
	dir := os.Getenv("GOUI_RADAR_DIR")
	if dir == "" {
		return nil, fmt.Errorf("radar: set GOUI_RADAR_DIR to the Radar folder on this machine")
	}
	return radar.OpenSession(dir)
}

func radarTools() []tool {
	return append([]tool{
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
		{
			Name:        "radar_probe_test",
			Description: "Run one operator-approved filesystem probe in the remote helper's running watch without recording an update. Returns opaque object IDs and completeness metadata.",
			InputSchema: schema(map[string]any{
				"id": desc(pStr, "Probe id from the operator-installed probes.json."),
			}, "id"),
			run: func(a args) (any, error) {
				if a.str("id") == "" {
					return nil, fmt.Errorf("probe-test: give an id")
				}
				return runRemoteShell("radar", nil, []string{"probe-test", a.str("id")}, shellSecs(a))
			},
		},
		{
			Name:        "radar_today",
			Description: "Today's Radar incidents from the Radar folder: open, acknowledged, recovered and resolved, worst impact first. Read-only. Commitment states come with the hub API.",
			InputSchema: schema(map[string]any{
				"day": desc(pStr, "Optional day, YYYY-MM-DD (default: every day in the log)."),
			}),
			run: func(a args) (any, error) {
				dir := os.Getenv("GOUI_RADAR_DIR")
				if dir == "" {
					return nil, fmt.Errorf("radar: set GOUI_RADAR_DIR to the Radar folder on this machine")
				}
				st, err := radar.OpenRead(dir)
				if err != nil {
					return nil, err
				}
				inc, err := radar.LoadIncidents(st)
				if err != nil {
					return nil, err
				}
				day := a.str("day")
				if day == "" {
					day = time.Now().Format("2006-01-02")
				}
				return inc.List(day), nil
			},
		},
		{
			Name:        "radar_incident",
			Description: "Read one Radar incident by id, with its current state, notes, prior incidents sharing its signature, and mapped downstream impact. Reads the host folder without taking the hub's writer lock.",
			InputSchema: schema(map[string]any{
				"incident": desc(pStr, "The incident id from radar_today."),
			}, "incident"),
			run: func(a args) (any, error) {
				id := a.str("incident")
				if id == "" {
					return nil, fmt.Errorf("incident: give the id")
				}
				dir := os.Getenv("GOUI_RADAR_DIR")
				if dir == "" {
					return nil, fmt.Errorf("radar: set GOUI_RADAR_DIR to the Radar folder on this machine")
				}
				st, err := radar.OpenRead(dir)
				if err != nil {
					return nil, err
				}
				incs, err := radar.LoadIncidents(st)
				if err != nil {
					return nil, err
				}
				cur, ok := incs.Get(id)
				if !ok {
					return nil, fmt.Errorf("no incident %q", id)
				}
				history := []radar.Incident{}
				if cur.Sig != "" {
					for _, prev := range incs.List("") {
						if prev.ID != id && prev.Sig == cur.Sig {
							history = append(history, prev)
						}
					}
					sort.Slice(history, func(i, j int) bool {
						return history[i].First.After(history[j].First)
					})
				}
				graph, err := radar.LoadGraph(st)
				if err != nil {
					return nil, err
				}
				var cf radar.CommitFile
				if err := radar.LoadConfig(filepath.Join(dir, "config", "commitments.json"), &cf); err != nil {
					return nil, err
				}
				down := []string{}
				commits := []radar.Commit{}
				if cur.Root != "" {
					if _, ok := graph.Node(cur.Root); ok {
						down = append(down, cur.Root)
						down = append(down, graph.Downstream(cur.Root, 0)...)
					}
					affected := map[string]bool{}
					for _, key := range down {
						affected[key] = true
					}
					for _, c := range cf.Commitments {
						if affected[c.DS] {
							commits = append(commits, c)
						}
					}
				}
				return map[string]any{
					"incident": cur, "history": history, "downstream": down,
					"commitments": commits,
				}, nil
			},
		},
		{
			Name:        "radar_impact",
			Description: "What a node affects: everything downstream of it in the map, plus the commitments that name one of those datasets.",
			InputSchema: schema(map[string]any{
				"node": desc(pStr, "A node key from radar_find."),
			}, "node"),
			run: func(a args) (any, error) {
				s, err := radarSession()
				if err != nil {
					return nil, err
				}
				node := a.str("node")
				down := append([]string{node}, s.Lineage(node, false, 0)...)
				in := map[string]bool{}
				for _, k := range down {
					in[k] = true
				}
				var commits []radar.Commit
				for _, c := range s.Commitments {
					if in[c.DS] {
						commits = append(commits, c)
					}
				}
				return map[string]any{"downstream": down, "commitments": commits}, nil
			},
		},
		{
			Name:        "radar_ack",
			Description: "Acknowledge an incident (a person is on it) through the Radar hub.",
			InputSchema: radarChangeSchema("incident", "text"),
			run:         radarChange("ack"),
		},
		{
			Name:        "radar_note",
			Description: "Add a note to an incident through the Radar hub.",
			InputSchema: radarChangeSchema("incident", "text"),
			run:         radarChange("note"),
		},
		{
			Name:        "radar_resolve",
			Description: "Resolve an incident, with a note and an optional Jira key, through the Radar hub.",
			InputSchema: radarChangeSchema("incident", "text", "jira"),
			run:         radarChange("resolve"),
		},
		{
			Name:        "radar_brief",
			Description: "The morning brief: the incidents of a day (default today), worst impact first, with roots, runs, matching commitments, latest notes and Jira keys. Read-only from the Radar folder; it is not posted anywhere.",
			InputSchema: schema(map[string]any{
				"day": desc(pStr, "Optional day, YYYY-MM-DD."),
			}),
			run: func(a args) (any, error) {
				dir := os.Getenv("GOUI_RADAR_DIR")
				if dir == "" {
					return nil, fmt.Errorf("radar: set GOUI_RADAR_DIR to the Radar folder on this machine")
				}
				st, err := radar.OpenRead(dir)
				if err != nil {
					return nil, err
				}
				inc, err := radar.LoadIncidents(st)
				if err != nil {
					return nil, err
				}
				var cf radar.CommitFile
				if err := radar.LoadConfig(filepath.Join(dir, "config", "commitments.json"), &cf); err != nil {
					return nil, err
				}
				day := a.str("day")
				if day == "" {
					day = time.Now().Format("2006-01-02")
				}
				return radar.Brief(inc.List(day), cf.Commitments, time.Now()), nil
			},
		},
		{
			Name:        "radar_alerts",
			Description: "The alerts Radar raised (newest first): kind, commitment, period, tier and text. Read-only from the Radar folder.",
			InputSchema: schema(map[string]any{}),
			run: func(a args) (any, error) {
				dir := os.Getenv("GOUI_RADAR_DIR")
				if dir == "" {
					return nil, fmt.Errorf("radar: set GOUI_RADAR_DIR to the Radar folder on this machine")
				}
				st, err := radar.OpenRead(dir)
				if err != nil {
					return nil, err
				}
				list, err := radar.LoadAlerts(st)
				if err != nil {
					return nil, err
				}
				for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
					list[i], list[j] = list[j], list[i]
				}
				return list, nil
			},
		},
		{
			Name:        "radar_propose",
			Description: "File a proposed map edge or classifier rule through the hub for a person to review (never used until accepted).",
			InputSchema: schema(map[string]any{
				"from":       desc(pStr, "edge: the dataset that feeds"),
				"to":         desc(pStr, "edge: the dataset it feeds"),
				"kind":       desc(pStr, "edge kind (default reads)"),
				"rule":       desc(pStr, "rule: the proposed rule as JSON (instead of from/to)"),
				"why":        desc(pStr, "the evidence for the proposal"),
				"confidence": desc(pStr, "low, medium or high (default low)"),
			}),
			run: func(a args) (any, error) {
				sug := radar.Suggestion{Why: a.str("why"), Conf: a.str("confidence"), Src: "ai"}
				if from, to := a.str("from"), a.str("to"); from != "" || to != "" {
					kind := a.str("kind")
					if kind == "" {
						kind = radar.EdgeReads
					}
					sug.Kind, sug.Edge = "edge", &radar.Edge{From: from, To: to, Kind: kind}
				} else if r := a.str("rule"); r != "" {
					sug.Kind, sug.Rule = "rule", json.RawMessage(r)
				} else {
					return nil, fmt.Errorf("give from/to (an edge) or rule")
				}
				var result struct {
					Suggestion radar.Suggestion `json:"suggestion"`
					New        bool             `json:"new"`
				}
				err := radarHubPost("/api/radar/suggestions", struct {
					Edge       *radar.Edge     `json:"edge,omitempty"`
					Rule       json.RawMessage `json:"rule,omitempty"`
					Why        string          `json:"why"`
					Confidence string          `json:"confidence"`
				}{sug.Edge, sug.Rule, sug.Why, sug.Conf}, &result)
				if err != nil {
					return nil, err
				}
				return map[string]any{"suggestion": result.Suggestion, "new": result.New}, nil
			},
		},
	}, radarTriageTools()...)
}

// radarChangeSchema is the input of the incident write tools.
func radarChangeSchema(required ...string) map[string]any {
	return schema(map[string]any{
		"incident": desc(pStr, "The incident id."),
		"text":     desc(pStr, "What you did or found."),
		"jira":     desc(pStr, "Optional Jira key (resolve)."),
	}, required...)
}

// radarChange applies one operation through the hub's one-writer API.
func radarChange(op string) func(a args) (any, error) {
	return func(a args) (any, error) {
		id := a.str("incident")
		if id == "" {
			return nil, fmt.Errorf("incident: give the id")
		}
		var next radar.Incident
		err := radarHubPost("/api/radar/incidents/"+url.PathEscape(id)+"/"+op,
			map[string]string{"text": a.str("text"), "jira": a.str("jira")}, &next)
		if err != nil {
			return nil, err
		}
		return next, nil
	}
}

func radarHubPost(path string, value, result any) error {
	token := os.Getenv("GOUI_RADAR_TOKEN")
	if token == "" {
		return fmt.Errorf("radar: set GOUI_RADAR_TOKEN to the running hub token for writes")
	}
	addr := os.Getenv("GOUI_RADAR_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8788"
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("radar: invalid GOUI_RADAR_ADDR: %w", err)
	}
	switch host {
	case "127.0.0.1", "localhost", "::1":
	default:
		return fmt.Errorf("radar: hub must be on localhost, not %q", host)
	}
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("X-Radar-Token", token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("radar hub: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil {
		return err
	}
	if len(body) > 1<<20 {
		return fmt.Errorf("radar hub: response exceeds 1 MiB")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var failure struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &failure) == nil && failure.Error != "" {
			return fmt.Errorf("radar hub: %s (%d)", failure.Error, resp.StatusCode)
		}
		return fmt.Errorf("radar hub: HTTP %d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, result); err != nil {
		return fmt.Errorf("radar hub: invalid response: %w", err)
	}
	if warning := resp.Header.Get("X-Radar-Audit-Error"); strings.TrimSpace(warning) != "" {
		return fmt.Errorf("radar hub: write applied, but audit failed: %s", warning)
	}
	return nil
}
