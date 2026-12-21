package radar

import (
	"encoding/json"
	"sort"
	"time"
)

// Graph persistence: the map is an append-only log of node and edge records
// under the map-nodes/ and map-edges/ kinds, plus a gob snapshot. Saving writes
// only the records that changed since the last save, then a snapshot that
// covers them; loading reads the snapshot and replays just the tail. A full
// replay still works when there is no snapshot.

// graphSnap is what a snapshot holds: the whole map, and the log positions it
// covers.
type graphSnap struct {
	Nodes   []Node
	Edges   []Edge
	Removed []Edge
}

// SaveGraph appends the records that changed since the last save (including
// tombstones of removed edges), then writes a snapshot at the new positions.
func SaveGraph(s *Store, g *Graph, at time.Time) error {
	g.ensure()
	pos := map[string]Pos{}
	save := func(kind string, rec any) error {
		p, err := s.Append(kind, at, rec)
		if err != nil {
			return err
		}
		pos[kind] = p
		return nil
	}
	for _, k := range sortedSet(g.dirtyNodes) {
		if n, ok := g.nodes[k]; ok {
			if err := save("map-nodes", *n); err != nil {
				return err
			}
		}
	}
	for _, id := range sortedSet(g.dirtyEdges) {
		var e Edge
		if live, ok := g.edges[id]; ok {
			e = *live
		} else if tb, ok := g.removed[id]; ok {
			e = tb
		} else {
			continue
		}
		if err := save("map-edges", e); err != nil {
			return err
		}
	}
	if len(pos) == 0 {
		g.clearDirty()
		return nil // nothing changed: the old snapshot still covers the logs
	}
	for _, kind := range []string{"map-nodes", "map-edges"} {
		if _, ok := pos[kind]; ok {
			continue
		}
		p, err := s.LastPos(kind)
		if err != nil {
			return err
		}
		pos[kind] = p
	}
	seq := uint64(at.UnixNano())
	if at.UnixNano() < 0 {
		seq = 1
	}
	if last := s.MaxSnapshotSeq(); seq <= last {
		seq = last + 1 // the newest snapshot must win, even after a backdated save
	}
	if _, err := s.SaveSnapshot(seq, pos, g.snap()); err != nil {
		return err
	}
	g.clearDirty()
	return nil
}

func sortedSet(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (g *Graph) clearDirty() {
	g.dirtyNodes, g.dirtyEdges = map[string]bool{}, map[string]bool{}
}

// snap copies the graph into a gob-friendly value.
func (g *Graph) snap() graphSnap {
	return graphSnap{Nodes: g.Nodes(), Edges: g.Edges(), Removed: g.Tombstones()}
}

// applyNode merges one node record: the latest last_seen, the earliest first_seen.
func (g *Graph) applyNode(n Node) {
	g.UpsertNode(n, n.Last)
	if cur, ok := g.nodes[n.Key]; ok && (cur.First.IsZero() || (!n.First.IsZero() && n.First.Before(cur.First))) {
		cur.First = n.First
	}
}

// applyEdge merges one edge record, or applies its tombstone.
func (g *Graph) applyEdge(e Edge) {
	if e.Removed {
		g.putTombstone(e)
		return
	}
	g.AddEdge(e, e.Last)
	if cur, ok := g.edges[edgeID(e.From, e.Kind, e.To)]; ok && (cur.First.IsZero() || (!e.First.IsZero() && e.First.Before(cur.First))) {
		cur.First = e.First
	}
}

// LoadGraph rebuilds the map from the newest snapshot and the log tail, or from
// the whole log when there is no snapshot.
func LoadGraph(s *Store) (*Graph, error) {
	g := NewGraph()
	var snap graphSnap
	_, pos, ok, err := s.LoadSnapshot(&snap)
	if err != nil {
		return nil, err
	}
	if ok {
		for _, n := range snap.Nodes {
			g.applyNode(n)
		}
		for _, e := range snap.Edges {
			g.applyEdge(e)
		}
		for _, e := range snap.Removed {
			g.applyEdge(e)
		}
	}
	err = s.ReplayFrom("map-nodes", pos["map-nodes"], func(line []byte) error {
		var n Node
		if err := json.Unmarshal(line, &n); err != nil {
			return err
		}
		g.applyNode(n)
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = s.ReplayFrom("map-edges", pos["map-edges"], func(line []byte) error {
		var e Edge
		if err := json.Unmarshal(line, &e); err != nil {
			return err
		}
		g.applyEdge(e)
		return nil
	})
	if err != nil {
		return nil, err
	}
	g.clearDirty()
	return g, nil
}

// SaveColumns appends the column nodes and typed edges to the map's column
// logs, next to the dataset graph.
func SaveColumns(s *Store, cg *ColumnGraph, at time.Time) error {
	for _, c := range cg.Columns("") {
		if _, err := s.Append("map-columns", at, c); err != nil {
			return err
		}
	}
	for _, e := range cg.Edges() {
		if _, err := s.Append("map-column-edges", at, e); err != nil {
			return err
		}
	}
	return nil
}

// LoadColumns rebuilds the column graph from its logs.
func LoadColumns(s *Store) (*ColumnGraph, error) {
	cg := NewColumnGraph()
	if err := s.Replay("map-columns", func(line []byte) error {
		var c Column
		if err := json.Unmarshal(line, &c); err != nil {
			return err
		}
		cg.AddColumn(c)
		return nil
	}); err != nil {
		return nil, err
	}
	if err := s.Replay("map-column-edges", func(line []byte) error {
		var e ColEdge
		if err := json.Unmarshal(line, &e); err != nil {
			return err
		}
		cg.AddEdge(e)
		return nil
	}); err != nil {
		return nil, err
	}
	return cg, nil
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
