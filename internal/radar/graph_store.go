package radar

import (
	"encoding/json"
	"sort"
	"time"
)

// Graph persistence: the map is an append-only log of node and edge records
// under the map-nodes/ and map-edges/ kinds, replayed into memory on start (and
// later skipped ahead by a snapshot). Saving the same graph twice appends
// records again, which is harmless: an upsert by key or by from/kind/to is
// idempotent.

// SaveGraph appends every node and edge of g to the store at time at, then the
// tombstones of the removed edges, so a manual override survives a restart.
// Saving the same graph twice appends records again, which is harmless: an
// upsert by key or by from/kind/to is idempotent.
func SaveGraph(s *Store, g *Graph, at time.Time) error {
	for _, n := range g.Nodes() {
		if _, err := s.Append("map-nodes", at, n); err != nil {
			return err
		}
	}
	for _, e := range g.Edges() {
		if _, err := s.Append("map-edges", at, e); err != nil {
			return err
		}
	}
	for _, e := range g.Tombstones() {
		if _, err := s.Append("map-edges", at, e); err != nil {
			return err
		}
	}
	return nil
}

// LoadGraph rebuilds the map from the logs, keeping each record's own
// first_seen (the earliest) and last_seen (the latest), and applying tombstones.
func LoadGraph(s *Store) (*Graph, error) {
	g := NewGraph()
	if err := s.Replay("map-nodes", func(line []byte) error {
		var n Node
		if err := json.Unmarshal(line, &n); err != nil {
			return err
		}
		g.UpsertNode(n, n.Last)
		if cur, ok := g.nodes[n.Key]; ok && (cur.First.IsZero() || (!n.First.IsZero() && n.First.Before(cur.First))) {
			cur.First = n.First
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if err := s.Replay("map-edges", func(line []byte) error {
		var e Edge
		if err := json.Unmarshal(line, &e); err != nil {
			return err
		}
		if e.Removed {
			g.putTombstone(e)
			return nil
		}
		g.AddEdge(e, e.Last)
		if cur, ok := g.edges[edgeID(e.From, e.Kind, e.To)]; ok && (cur.First.IsZero() || (!e.First.IsZero() && e.First.Before(cur.First))) {
			cur.First = e.First
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return g, nil
}

// ScopeAt is a group's slice at a past time: the same rules as Scope, over the
// edges that existed at t.
func (g *Graph) ScopeAt(members []string, downstream bool, at time.Time) []string {
	seen := map[string]bool{}
	for _, m := range members {
		seen[m] = true
		for _, u := range g.UpstreamAt(m, 0, at) {
			seen[u] = true
		}
		if downstream {
			for _, d := range g.DownstreamAt(m, 0, at) {
				seen[d] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
