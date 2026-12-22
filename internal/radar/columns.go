package radar

import (
	"regexp"
	"sort"
	"strings"
)

// Column lineage (docs/plan-radar.md 6.13): down to the individual column.
// A column node hangs under its dataset (ds:column), a model column under its
// table (model/table:column), a measure under its model (model/[measure]), and
// a visual field under its report. Edges are typed by what the step does, and
// an expression is kept where there is one.
//
// The graph is in memory; it is saved with the map (columns.jsonl) like the
// dataset graph. It is shown on demand, never by default: it is far too dense
// for the flow map.

// Column edge kinds.
const (
	ColCopy    = "copy"    // same values, maybe renamed
	ColExpr    = "expr"    // computed from one or more columns
	ColAgg     = "agg"     // aggregated
	ColFilter  = "filter"  // used to filter or join, not copied
	ColMeasure = "measure" // a DAX measure uses a column or another measure
	ColVisual  = "visual"  // a visual field shows a column or measure
)

// Column kinds.
const (
	ColKindColumn  = "column"
	ColKindMeasure = "measure"
	ColKindField   = "field"
)

// Column is one node of the column graph.
type Column struct {
	ID   string `json:"id"`
	DS   string `json:"ds"` // the dataset, model or report it belongs to
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// ColEdge is one typed step between columns.
type ColEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"`
	Expr string `json:"expr,omitempty"`
	Src  string `json:"src,omitempty"`
	Conf string `json:"conf,omitempty"`
}

// ColumnGraph holds the column nodes and edges.
type ColumnGraph struct {
	cols  map[string]Column
	edges map[string]ColEdge
	out   map[string]map[string]bool
	in    map[string]map[string]bool
}

// NewColumnGraph makes an empty column graph.
func NewColumnGraph() *ColumnGraph {
	return &ColumnGraph{
		cols:  map[string]Column{},
		edges: map[string]ColEdge{},
		out:   map[string]map[string]bool{},
		in:    map[string]map[string]bool{},
	}
}

func colEdgeID(e ColEdge) string { return e.From + "\x00" + e.Kind + "\x00" + e.To }

func (g *ColumnGraph) ensure() {
	if g.cols == nil {
		g.cols = map[string]Column{}
	}
	if g.edges == nil {
		g.edges = map[string]ColEdge{}
	}
	if g.out == nil {
		g.out = map[string]map[string]bool{}
	}
	if g.in == nil {
		g.in = map[string]map[string]bool{}
	}
}

// AddColumn adds or replaces a column node.
func (g *ColumnGraph) AddColumn(c Column) {
	if c.ID == "" {
		return
	}
	g.ensure()
	g.cols[c.ID] = c
}

// AddEdge adds one typed column edge (idempotent by from/kind/to).
func (g *ColumnGraph) AddEdge(e ColEdge) {
	if e.From == "" || e.To == "" || e.Kind == "" {
		return
	}
	g.ensure()
	id := colEdgeID(e)
	if _, ok := g.edges[id]; ok {
		return
	}
	g.edges[id] = e
	if g.out[e.From] == nil {
		g.out[e.From] = map[string]bool{}
	}
	if g.in[e.To] == nil {
		g.in[e.To] = map[string]bool{}
	}
	g.out[e.From][id] = true
	g.in[e.To][id] = true
}

// Column returns one column node.
func (g *ColumnGraph) Column(id string) (Column, bool) {
	c, ok := g.cols[id]
	return c, ok
}

// Columns returns the columns of one dataset (all when ds is empty), sorted.
func (g *ColumnGraph) Columns(ds string) []Column {
	var out []Column
	for _, c := range g.cols {
		if ds == "" || c.DS == ds {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Edges returns every column edge, sorted.
func (g *ColumnGraph) Edges() []ColEdge {
	out := make([]ColEdge, 0, len(g.edges))
	for _, e := range g.edges {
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

// Upstream is everything a column comes from (depth 0 = all).
func (g *ColumnGraph) Upstream(id string, depth int) []string { return g.walk(id, g.in, true, depth) }

// Downstream is everything a column feeds (depth 0 = all).
func (g *ColumnGraph) Downstream(id string, depth int) []string {
	return g.walk(id, g.out, false, depth)
}

func (g *ColumnGraph) walk(start string, idx map[string]map[string]bool, back bool, depth int) []string {
	seen := map[string]bool{start: true}
	var out []string
	level := []string{start}
	for d := 1; depth <= 0 || d <= depth; d++ {
		var next []string
		for _, k := range level {
			for id := range idx[k] {
				e, ok := g.edges[id]
				if !ok {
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

// ColumnMapping is one source -> sink column of a copy activity.
type ColumnMapping struct{ Source, Sink string }

// CopyMappings adds a copy edge for each mapped column: the source column of
// fromDS feeds the sink column of toDS. Without a mapping, ADF copies by name;
// the caller passes the same name on both sides then.
func (g *ColumnGraph) CopyMappings(fromDS, toDS string, maps []ColumnMapping, src, conf string) int {
	n := 0
	for _, m := range maps {
		if m.Source == "" || m.Sink == "" {
			continue
		}
		from, to := fromDS+":"+m.Source, toDS+":"+m.Sink
		g.AddColumn(Column{ID: from, DS: fromDS, Name: m.Source, Kind: ColKindColumn})
		g.AddColumn(Column{ID: to, DS: toDS, Name: m.Sink, Kind: ColKindColumn})
		g.AddEdge(ColEdge{From: from, To: to, Kind: ColCopy, Src: src, Conf: conf})
		n++
	}
	return n
}

// daxRefRe matches a DAX reference in one pass, so their order is kept:
// 'Table'[Column], Table[Column] or [Measure].
var daxRefRe = regexp.MustCompile(`'([^']+)'\[([^\]]+)\]|\b([A-Za-z_][A-Za-z0-9_ ]*)\[([^\]]+)\]|\[([^\]]+)\]`)

// DAXRefs lists what a DAX expression references: "Table[Column]" (quoted or
// not) and a bare "[Measure]", in order of first appearance and without repeats.
func DAXRefs(expr string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range daxRefRe.FindAllStringSubmatch(expr, -1) {
		var s string
		switch {
		case m[1] != "":
			s = m[1] + "[" + m[2] + "]"
		case m[3] != "":
			s = strings.TrimSpace(m[3]) + "[" + m[4] + "]"
		default:
			s = "[" + m[5] + "]"
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// measureRef is the node id of a DAX reference inside a model.
func measureRef(model, ref string) string {
	if strings.HasPrefix(ref, "[") {
		return model + "/" + ref
	}
	table, col, _ := strings.Cut(ref, "[")
	return model + "/" + table + ":" + strings.TrimSuffix(col, "]")
}

// AddMeasure adds a measure node and a measure edge from every column or
// measure its DAX expression uses.
func (g *ColumnGraph) AddMeasure(model, measure, expr string) int {
	mid := model + "/[" + measure + "]"
	g.AddColumn(Column{ID: mid, DS: model, Name: measure, Kind: ColKindMeasure})
	n := 0
	for _, ref := range DAXRefs(expr) {
		from := measureRef(model, ref)
		g.AddColumn(Column{ID: from, DS: model, Name: ref, Kind: ColKindColumn})
		g.AddEdge(ColEdge{From: from, To: mid, Kind: ColMeasure, Expr: expr, Src: "pbi", Conf: "high"})
		n++
	}
	return n
}
