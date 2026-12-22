package radar

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Ingest: the compact rows a harvester sent become map nodes and edges. The
// helper sends columnar tables (map.adf: kind, name, node, hash, calls,
// datasets; map.observed: from, to, kind, src, conf, run); the host turns them
// into the graph and never trusts them blindly: an empty key is ignored and the
// upserts are idempotent, so ingesting the same table twice changes nothing but
// last_seen.

// MapRow is one harvested row, by column name. A cell is what the table reply
// holds: a string, a number, or a list.
type MapRow map[string]any

// str is a cell as text; a list cell is joined with commas.
func (r MapRow) str(key string) string {
	switch v := r[key].(type) {
	case nil:
		return ""
	case string:
		return v
	case []any:
		parts := make([]string, 0, len(v))
		for _, e := range v {
			parts = append(parts, fmt.Sprint(e))
		}
		return strings.Join(parts, ",")
	default:
		return fmt.Sprint(v)
	}
}

// IngestADF lands map.adf rows: a node per ADF object, calls edges, dataset
// input -> pipeline reads edges and pipeline -> output writes edges.
func IngestADF(g *Graph, rows []MapRow, at time.Time) int {
	used := 0
	for _, r := range rows {
		key := r.str("node")
		if key == "" {
			continue
		}
		used++
		g.UpsertNode(Node{Key: key, Name: r.str("name"), Kind: r.str("kind"), Src: "def", Conf: "high"}, at)
		base := key
		if i := strings.LastIndex(base, "/"); i >= 0 {
			base = base[:i]
		}
		for _, child := range splitList(r.str("calls")) {
			ck := base + "/pl:" + child
			g.UpsertNode(Node{Key: ck, Kind: "pipeline", Src: "def", Conf: "high"}, at)
			g.AddEdge(Edge{From: key, To: ck, Kind: EdgeCalls, Src: "def", Conf: "high"}, at)
		}
		reads := splitList(r.str("reads"))
		writes := splitList(r.str("writes"))
		if _, directional := r["reads"]; !directional {
			reads = splitList(r.str("datasets")) // older helper rows
		}
		for _, ds := range reads {
			dk := base + "/ds:" + ds
			g.UpsertNode(Node{Key: dk, Kind: "dataset", Src: "def", Conf: "high"}, at)
			g.AddEdge(Edge{From: dk, To: key, Kind: EdgeReads, Src: "def", Conf: "high"}, at)
		}
		for _, ds := range writes {
			dk := base + "/ds:" + ds
			g.UpsertNode(Node{Key: dk, Kind: "dataset", Src: "def", Conf: "high"}, at)
			g.AddEdge(Edge{From: key, To: dk, Kind: EdgeWrites, Src: "def", Conf: "high"}, at)
		}
	}
	return used
}

// IngestObserved lands map.observed rows: the from and to nodes and one edge,
// with the source and confidence the helper reported.
func IngestObserved(g *Graph, rows []MapRow, at time.Time) int {
	used := 0
	for _, r := range rows {
		from := r.str("from")
		if from == "" {
			continue
		}
		src := r.str("src")
		if src == "" {
			src = "run"
		}
		conf := r.str("conf")
		if conf == "" {
			conf = "high"
		}
		if r.str("kind") == "node" {
			// A node with no edge yet (a Power BI workspace, model or report).
			n := Node{Key: from, Name: r.str("name"), Kind: r.str("type"), Src: src, Conf: conf}
			if m := r.str("meta"); m != "" {
				if err := json.Unmarshal([]byte(m), &n.Meta); err != nil {
					continue // a bad meta row is dropped, not half-ingested
				}
			}
			g.UpsertNode(n, at)
			used++
			continue
		}
		to := r.str("to")
		if to == "" {
			continue
		}
		used++
		g.UpsertNode(Node{Key: from, Src: "run", Conf: "high"}, at)
		g.UpsertNode(Node{Key: to, Src: "run", Conf: "high"}, at)
		kind := r.str("kind")
		if kind == "" {
			kind = EdgeReads
		}
		g.AddEdge(Edge{From: from, To: to, Kind: kind, Src: src, Conf: conf}, at)
	}
	return used
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
