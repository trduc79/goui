package radar

import (
	"sort"
	"time"
)

// The Map's graph (docs/plan-radar.md 6.1 and 6.5): datasets are nodes,
// transforms and other links are typed edges. Every record keeps where it came
// from (src), how sure it is (conf), and when it was first and last seen, so a
// group's scope at a past time can use the map as it was then.
//
// The Graph is in memory; the Store keeps it as JSONL (nodes.jsonl, edges.jsonl)
// and a snapshot. Upserts are idempotent: harvesting the same object twice moves
// last_seen, it does not duplicate.

// Node is one data asset (or container) of the map.
type Node struct {
	Key   string            `json:"key"`
	Name  string            `json:"name,omitempty"`
	Kind  string            `json:"kind,omitempty"`  // sql, blob, delta, api, file, pbi.model, pbi.report, ...
	Layer string            `json:"layer,omitempty"` // source, raw, staging, curated, semantic, report
	Store string            `json:"store,omitempty"`
	Owner string            `json:"owner,omitempty"`
	Src   string            `json:"src,omitempty"`  // def, run, sqldep, uc, pbi, code, ai, manual
	Conf  string            `json:"conf,omitempty"` // high, medium, low
	Meta  map[string]string `json:"meta,omitempty"` // small facts: refresh time/status, schedule
	First time.Time         `json:"first_seen"`
	Last  time.Time         `json:"last_seen"`
}

// Edge kinds kept in the model.
const (
	EdgeReads   = "reads" // dataset -> dataset through a transform
	EdgeWrites  = "writes"
	EdgeCalls   = "calls"   // parent pipeline -> leaf pipeline
	EdgeDepends = "depends" // prerequisite task -> dependent task
	EdgeChecks  = "checks"  // a dependency check -> what it waits for
	EdgeServes  = "serves"  // report -> audience
	EdgeTrigger = "trigger" // trigger -> container
)

// Edge is one link between two nodes. Removed is a tombstone kept in the log:
// a manual override says an inferred edge is wrong, and the replay must know.
type Edge struct {
	From    string    `json:"from"`
	To      string    `json:"to"`
	Kind    string    `json:"kind"`
	Src     string    `json:"src,omitempty"`
	Conf    string    `json:"conf,omitempty"`
	First   time.Time `json:"first_seen"`
	Last    time.Time `json:"last_seen"`
	Removed bool      `json:"removed,omitempty"`
}

// Graph holds the map in memory, indexed both ways. It is not safe for
// concurrent use: the hub is the one owner and serializes access (the dashboard,
// CLI and MCP tools go through it). NewGraph is the normal constructor, but the
// zero value works too.
type Graph struct {
	nodes   map[string]*Node
	edges   map[string]*Edge
	out     map[string]map[string]bool // node -> edge ids leaving it
	in      map[string]map[string]bool // node -> edge ids entering it
	removed map[string]Edge            // tombstones by edge id
	// changed since the last save, so the log gets deltas, not the whole graph
	dirtyNodes map[string]bool
	dirtyEdges map[string]bool
}

// NewGraph makes an empty graph.
func NewGraph() *Graph {
	return &Graph{
		nodes:   map[string]*Node{},
		edges:   map[string]*Edge{},
		out:     map[string]map[string]bool{},
		in:      map[string]map[string]bool{},
		removed: map[string]Edge{},
	}
}

func edgeID(from, kind, to string) string { return from + "\x00" + kind + "\x00" + to }

// ensure makes the zero Graph usable.
func (g *Graph) ensure() {
	if g.nodes == nil {
		g.nodes = map[string]*Node{}
	}
	if g.edges == nil {
		g.edges = map[string]*Edge{}
	}
	if g.out == nil {
		g.out = map[string]map[string]bool{}
	}
	if g.in == nil {
		g.in = map[string]map[string]bool{}
	}
	if g.removed == nil {
		g.removed = map[string]Edge{}
	}
	if g.dirtyNodes == nil {
		g.dirtyNodes = map[string]bool{}
	}
	if g.dirtyEdges == nil {
		g.dirtyEdges = map[string]bool{}
	}
}

// UpsertNode adds a node or updates it: fields that are set replace the old
// ones, first_seen stays, last_seen moves to at.
func (g *Graph) UpsertNode(n Node, at time.Time) {
	if n.Key == "" {
		return
	}
	g.ensure()
	g.dirtyNodes[n.Key] = true
	if old, ok := g.nodes[n.Key]; ok {
		if n.Name != "" {
			old.Name = n.Name
		}
		if n.Kind != "" {
			old.Kind = n.Kind
		}
		if n.Layer != "" {
			old.Layer = n.Layer
		}
		if n.Store != "" {
			old.Store = n.Store
		}
		if n.Owner != "" {
			old.Owner = n.Owner
		}
		if n.Src != "" {
			old.Src = n.Src
		}
		if n.Conf != "" {
			old.Conf = n.Conf
		}
		for k, v := range n.Meta {
			if n.Src == "pbi" {
				// A refresh value must not go stale: replace the whole set.
				old.Meta = n.Meta
				break
			}
			if old.Meta == nil {
				old.Meta = map[string]string{}
			}
			old.Meta[k] = v
		}
		if at.After(old.Last) {
			old.Last = at // a replayed older record never moves last_seen back
		}
		return
	}
	n.First, n.Last = at, at
	c := n
	g.nodes[n.Key] = &c
}

// AddEdge adds an edge or moves its last_seen. The same from/kind/to is one edge.
// It does not create the endpoint nodes: the harvester owns node creation.
func (g *Graph) AddEdge(e Edge, at time.Time) {
	if e.From == "" || e.To == "" || e.Kind == "" {
		return
	}
	g.ensure()
	id := edgeID(e.From, e.Kind, e.To)
	delete(g.removed, id) // an explicit re-add wins over an older tombstone
	g.dirtyEdges[id] = true
	if old, ok := g.edges[id]; ok {
		if e.Src != "" {
			old.Src = e.Src
		}
		if e.Conf != "" {
			old.Conf = e.Conf
		}
		if at.After(old.Last) {
			old.Last = at
		}
		return
	}
	e.First, e.Last = at, at
	c := e
	g.edges[id] = &c
	if g.out[e.From] == nil {
		g.out[e.From] = map[string]bool{}
	}
	if g.in[e.To] == nil {
		g.in[e.To] = map[string]bool{}
	}
	g.out[e.From][id] = true
	g.in[e.To][id] = true
}

// RemoveEdge deletes one edge (a manual override that says an inferred edge is
// wrong) and keeps a tombstone so the removal survives a restart. The optional
// time is when it was removed (default: the edge's last_seen). It reports
// whether the edge was there.
func (g *Graph) RemoveEdge(from, kind, to string, at ...time.Time) bool {
	id := edgeID(from, kind, to)
	e, ok := g.edges[id]
	if !ok {
		return false
	}
	when := e.Last
	if len(at) > 0 {
		when = at[0]
	}
	tomb := *e
	tomb.Removed, tomb.Last = true, when
	g.putTombstone(tomb)
	return true
}

// putTombstone records a removed edge, whether or not it is still live. The
// replay of a log uses it directly: a tombstone is saved even when the edge it
// removes was already gone.
func (g *Graph) putTombstone(e Edge) {
	g.ensure()
	id := edgeID(e.From, e.Kind, e.To)
	e.Removed = true
	g.removed[id] = e
	g.dirtyEdges[id] = true
	delete(g.edges, id)
	delete(g.out[e.From], id)
	delete(g.in[e.To], id)
	if len(g.out[e.From]) == 0 {
		delete(g.out, e.From)
	}
	if len(g.in[e.To]) == 0 {
		delete(g.in, e.To)
	}
}

// Tombstones lists the removed edges, sorted, so they can be saved.
func (g *Graph) Tombstones() []Edge {
	out := make([]Edge, 0, len(g.removed))
	for _, e := range g.removed {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].From != out[j].From {
			return out[i].From < out[j].From
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].To < out[j].To
	})
	return out
}

// Keys lists every node key in the map, including endpoints of edges whose node
// record has not been written yet.
func (g *Graph) Keys() []string {
	seen := map[string]bool{}
	for k := range g.nodes {
		seen[k] = true
	}
	for k := range g.out {
		seen[k] = true
	}
	for k := range g.in {
		seen[k] = true
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// HasEdge reports whether from -kind-> to is in the map. A removed edge is
// not: its tombstone says a person decided it is wrong.
func (g *Graph) HasEdge(from, kind, to string) bool {
	id := edgeID(from, kind, to)
	if _, removed := g.removed[id]; removed {
		return false
	}
	_, ok := g.edges[id]
	return ok
}

// WasRemoved reports whether a person removed this edge (a tombstone).
func (g *Graph) WasRemoved(from, kind, to string) bool {
	_, ok := g.removed[edgeID(from, kind, to)]
	return ok
}

// Node returns a copy of one node.
func (g *Graph) Node(key string) (Node, bool) {
	n, ok := g.nodes[key]
	if !ok {
		return Node{}, false
	}
	return *n, true
}

// Nodes returns every node, sorted by key.
func (g *Graph) Nodes() []Node {
	out := make([]Node, 0, len(g.nodes))
	for _, n := range g.nodes {
		out = append(out, *n)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// Edges returns every edge, sorted by from, kind, to.
func (g *Graph) Edges() []Edge {
	out := make([]Edge, 0, len(g.edges))
	for _, e := range g.edges {
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].From != out[j].From {
			return out[i].From < out[j].From
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].To < out[j].To
	})
	return out
}

// Upstream is everything that feeds key, back to the sources (depth 0 = all).
func (g *Graph) Upstream(key string, depth int) []string { return g.walk(key, g.in, true, depth, nil) }

// Downstream is everything key feeds (depth 0 = all).
func (g *Graph) Downstream(key string, depth int) []string {
	return g.walk(key, g.out, false, depth, nil)
}

// UpstreamAt and DownstreamAt use the map as it was at t: an edge that was
// first seen after t does not count.
func (g *Graph) UpstreamAt(key string, depth int, at time.Time) []string {
	return g.walk(key, g.in, true, depth, seenBy(at))
}

// DownstreamAt is Downstream at a past time.
func (g *Graph) DownstreamAt(key string, depth int, at time.Time) []string {
	return g.walk(key, g.out, false, depth, seenBy(at))
}

func seenBy(at time.Time) func(*Edge) bool {
	return func(e *Edge) bool {
		if !e.First.IsZero() && e.First.After(at) {
			return false
		}
		// last_seen is the last time the edge was confirmed: after it, the map
		// may no longer have it. A zero time means unknown.
		if !e.Last.IsZero() && e.Last.Before(at) {
			return false
		}
		return true
	}
}

// walk goes breadth first over one direction, without the start node. A depth
// of 0 or less means no limit. keep, when set, filters the edges.
func (g *Graph) walk(start string, idx map[string]map[string]bool, back bool, depth int, keep func(*Edge) bool) []string {
	seen := map[string]bool{start: true}
	var out []string
	level := []string{start}
	for d := 1; depth <= 0 || d <= depth; d++ {
		var next []string
		for _, k := range level {
			for id := range idx[k] {
				e := g.edges[id]
				if e == nil || (keep != nil && !keep(e)) {
					continue
				}
				n := e.To
				if back {
					n = e.From
				}
				if !seen[n] {
					seen[n] = true
					out = append(out, n)
					next = append(next, n)
				}
			}
		}
		if len(next) == 0 {
			break
		}
		level = next
	}
	sort.Strings(out)
	return out
}

// Scope is a business group's slice (6.9): the members plus everything upstream
// of them, and what they feed too when asked. A member that is not in the map
// yet is still included, so a group never silently loses what it names.
func (g *Graph) Scope(members []string, downstream bool) []string {
	seen := map[string]bool{}
	for _, m := range members {
		seen[m] = true
	}
	if downstream {
		for _, m := range members {
			for _, d := range g.Downstream(m, 0) {
				seen[d] = true
			}
		}
	}
	for _, u := range g.allUpstream(members) {
		seen[u] = true
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// allUpstream is the upstream closure of several nodes at once.
func (g *Graph) allUpstream(start []string) []string {
	seen := map[string]bool{}
	for _, s := range start {
		seen[s] = true
	}
	var out []string
	level := start
	for len(level) > 0 {
		var next []string
		for _, k := range level {
			for id := range g.in[k] {
				if e := g.edges[id]; e != nil && !seen[e.From] {
					seen[e.From] = true
					out = append(out, e.From)
					next = append(next, e.From)
				}
			}
		}
		level = next
	}
	return out
}
