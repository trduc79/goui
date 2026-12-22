package radar

import (
	"encoding/json"
	"fmt"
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

// ---- SQL procedure bodies (src=code) ----

var (
	sqlLineComment  = regexp.MustCompile(`--[^\n]*`)
	sqlBlockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	insertSelectRe  = regexp.MustCompile(`(?is)\binsert\s+into\s+([\[\]\w.$#@]+)\s*\(([^)]*)\)\s*select\s+(.*?)\s+from\s+([\[\]\w.$#@]+)`)
	mergeHeadRe     = regexp.MustCompile(`(?is)\bmerge\s+into\s+([\[\]\w.$#@]+)(?:\s+as\s+\w+)?\s+using\s+([\[\]\w.$#@]+)(?:\s+as\s+\w+)?`)
	mergeSetRe      = regexp.MustCompile(`(?is)\bupdate\s+set\s+(.*?)(?:\bwhen\b|;|$)`)
	mergeInsRe      = regexp.MustCompile(`(?is)\binsert\s*\(([^)]*)\)\s*values\s*\(([^)]*)\)`)
	sqlIdentRe      = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_$#@]*`)
	sqlLiteralRe    = regexp.MustCompile(`'[^']*'`)
)

// sqlKeywords are never taken as a source column.
var sqlKeywords = map[string]bool{
	"SELECT": true, "FROM": true, "WHERE": true, "AND": true, "OR": true, "NOT": true,
	"NULL": true, "CASE": true, "WHEN": true, "THEN": true, "ELSE": true, "END": true,
	"AS": true, "ON": true, "JOIN": true, "INNER": true, "LEFT": true, "RIGHT": true,
	"OUTER": true, "GROUP": true, "BY": true, "ORDER": true, "HAVING": true, "CAST": true,
	"IS": true, "IN": true, "EXISTS": true, "DISTINCT": true, "TOP": true, "VALUES": true,
	"SET": true, "INTO": true, "USING": true, "MERGE": true, "INSERT": true, "UPDATE": true,
}

// cleanSQL removes comments and collapses white space.
func cleanSQL(s string) string {
	s = sqlBlockComment.ReplaceAllString(s, " ")
	s = sqlLineComment.ReplaceAllString(s, " ")
	return strings.Join(strings.Fields(s), " ")
}

// normTable is a table name for a map key: no brackets or quotes, lower case.
func normTable(s string) string {
	s = strings.NewReplacer("[", "", "]", "", `"`, "", "'", "").Replace(strings.TrimSpace(s))
	return strings.ToLower(s)
}

// normCol is a column name: the part after the last dot, no brackets, lower case.
func normCol(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '.'); i >= 0 {
		s = s[i+1:]
	}
	s = strings.NewReplacer("[", "", "]", "", `"`, "").Replace(s)
	return strings.ToLower(strings.TrimSpace(s))
}

// splitTop splits on commas that are not inside parentheses.
func splitTop(s string) []string {
	var out []string
	depth, start := 0, 0
	for i, r := range s {
		switch r {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	if rest := strings.TrimSpace(s[start:]); rest != "" {
		out = append(out, rest)
	}
	return out
}

// sourceCol is the column an expression reads: the last identifier that is
// neither a keyword nor a function name (literals are ignored).
func sourceCol(expr string) string {
	expr = sqlLiteralRe.ReplaceAllString(expr, " ")
	ids := sqlIdentRe.FindAllString(expr, -1)
	for i := len(ids) - 1; i >= 0; i-- {
		id := ids[i]
		if sqlKeywords[strings.ToUpper(id)] {
			continue
		}
		if m, _ := regexp.MatchString(`(?i)\b`+regexp.QuoteMeta(id)+`\s*\(`, expr); m {
			continue // a function name
		}
		return strings.ToLower(id)
	}
	return ""
}

func cutStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// SQLColumns parses a procedure body's INSERT ... SELECT and MERGE (update set
// and insert values) into typed column edges with src=code, conf=medium. It
// returns how many edges it added.
func (g *ColumnGraph) SQLColumns(body, proc string) int {
	clean := cleanSQL(body)
	n := 0
	for _, m := range insertSelectRe.FindAllStringSubmatch(clean, -1) {
		target, source := normTable(m[1]), normTable(m[4])
		tcols, exprs := splitTop(m[2]), splitTop(m[3])
		for i, e := range exprs {
			if i >= len(tcols) {
				break
			}
			sc := sourceCol(e)
			if sc == "" {
				continue
			}
			g.AddEdge(ColEdge{From: source + ":" + sc, To: target + ":" + normCol(tcols[i]),
				Kind: copyOrExpr(e, sc), Expr: cutStr(strings.TrimSpace(e), 120), Src: "code", Conf: "medium"})
			n++
		}
	}
	for _, loc := range mergeHeadRe.FindAllStringSubmatchIndex(clean, -1) {
		target, source := normTable(clean[loc[2]:loc[3]]), normTable(clean[loc[4]:loc[5]])
		rest := clean[loc[1]:]
		if m := mergeSetRe.FindStringSubmatch(rest); m != nil {
			for _, as := range splitTop(m[1]) {
				lhs, rhs, ok := strings.Cut(as, "=")
				if !ok {
					continue
				}
				sc := sourceCol(rhs)
				if sc == "" {
					continue
				}
				g.AddEdge(ColEdge{From: source + ":" + sc, To: target + ":" + normCol(lhs),
					Kind: ColExpr, Expr: cutStr(strings.TrimSpace(as), 120), Src: "code", Conf: "medium"})
				n++
			}
		}
		if m := mergeInsRe.FindStringSubmatch(rest); m != nil {
			cols, vals := splitTop(m[1]), splitTop(m[2])
			for i, v := range vals {
				if i >= len(cols) {
					break
				}
				sc := sourceCol(v)
				if sc == "" {
					continue
				}
				g.AddEdge(ColEdge{From: source + ":" + sc, To: target + ":" + normCol(cols[i]),
					Kind: copyOrExpr(v, sc), Expr: cutStr(strings.TrimSpace(v), 120), Src: "code", Conf: "medium"})
				n++
			}
		}
	}
	return n
}

// ---- ADF data flow scripts (src=def, conf=high) ----

var (
	dfTransformRe = regexp.MustCompile(`(?i)\b(derive|aggregate|join)\s*\(`)
	dfStreamRe    = regexp.MustCompile(`(?is)~>\s*([A-Za-z_]\w*)`)
	aggFnRe       = regexp.MustCompile(`(?i)\b(sum|avg|count|min|max|countdistinct)\s*\(`)
	groupByRe     = regexp.MustCompile(`(?is)groupBy\s*\(([^)]*)\)`)
)

// balanced returns the text inside the parentheses that open at open, and the
// index after the closing one (-1 when it never closes). Quotes are respected.
func balanced(s string, open int) (string, int) {
	depth := 0
	inQuote := false
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '\'':
			inQuote = !inQuote
		case '(':
			if !inQuote {
				depth++
			}
		case ')':
			if !inQuote {
				depth--
				if depth == 0 {
					return s[open+1 : i], i + 1
				}
			}
		}
	}
	return "", -1
}

// exprCols is every column an expression reads (identifiers that are not
// keywords or function names), without repeats.
func exprCols(expr string) []string {
	expr = sqlLiteralRe.ReplaceAllString(expr, " ")
	var out []string
	seen := map[string]bool{}
	for _, id := range sqlIdentRe.FindAllString(expr, -1) {
		low := strings.ToLower(id)
		if sqlKeywords[strings.ToUpper(id)] || seen[low] {
			continue
		}
		if m, _ := regexp.MatchString(`(?i)\b`+regexp.QuoteMeta(id)+`\s*\(`, expr); m {
			continue
		}
		seen[low] = true
		out = append(out, low)
	}
	return out
}

// DataFlowColumns parses the derive, aggregate and join transformations of an
// ADF data flow script. A transformation reads the previous stream and writes
// the stream named after ~>, so the edges chain through the flow.
func (g *ColumnGraph) DataFlowColumns(script, flow string) int {
	n := 0
	last := "source"
	key := func(stream, col string) string { return "df:" + flow + "/" + stream + ":" + col }
	for _, loc := range dfTransformRe.FindAllStringSubmatchIndex(script, -1) {
		kind := strings.ToLower(script[loc[2]:loc[3]])
		inside, end := balanced(script, loc[1]-1)
		if end < 0 {
			continue
		}
		out := kind
		if m := dfStreamRe.FindStringSubmatch(script[end:]); m != nil {
			out = m[1]
		}
		in := last
		for _, as := range splitTop(sqlLiteralRe.ReplaceAllString(inside, " ")) {
			lhs, rhs, ok := strings.Cut(as, "=")
			if !ok {
				continue
			}
			tgt := normCol(lhs)
			if tgt == "" {
				continue
			}
			k := ColExpr
			switch {
			case kind == "aggregate" && aggFnRe.MatchString(rhs):
				k = ColAgg
			case kind == "join":
				k = ColFilter
			}
			for _, sc := range exprCols(rhs) {
				g.AddEdge(ColEdge{From: key(in, sc), To: key(out, tgt), Kind: k, Expr: cutStr(strings.TrimSpace(rhs), 120), Src: "def", Conf: "high"})
				n++
			}
		}
		if kind == "aggregate" {
			if m := groupByRe.FindStringSubmatch(inside); m != nil {
				for _, gc := range exprCols(m[1]) {
					g.AddEdge(ColEdge{From: key(in, gc), To: key(out, gc), Kind: ColCopy, Src: "def", Conf: "high"})
					n++
				}
			}
		}
		if kind == "join" {
			for _, part := range splitTop(sqlLiteralRe.ReplaceAllString(inside, " ")) {
				if !strings.Contains(part, "==") {
					continue
				}
				seenSide := map[string]bool{}
				for _, side := range strings.Split(part, "==") {
					sc := sourceCol(side)
					if sc == "" || seenSide[sc] {
						continue
					}
					seenSide[sc] = true
					g.AddEdge(ColEdge{From: key(in, sc), To: key(out, sc), Kind: ColFilter, Src: "def", Conf: "high"})
					n++
				}
			}
		}
		last = out
	}
	return n
}

// ---- dbt manifest + catalog (src=dbt) ----

// dbtManifest is the part of manifest.json the column map needs.
type dbtManifest struct {
	Nodes map[string]struct {
		Name         string `json:"name"`
		ResourceType string `json:"resource_type"`
		Schema       string `json:"schema"`
		Database     string `json:"database"`
		DependsOn    struct {
			Nodes []string `json:"nodes"`
		} `json:"depends_on"`
	} `json:"nodes"`
}

// dbtCatalog is the part of catalog.json the column map needs.
type dbtCatalog struct {
	Nodes map[string]struct {
		Metadata struct {
			Schema   string `json:"schema"`
			Name     string `json:"name"`
			Database string `json:"database"`
		} `json:"metadata"`
		Columns map[string]struct {
			Name string `json:"name"`
		} `json:"columns"`
	} `json:"nodes"`
}

// DBTColumns parses a dbt manifest and catalog into column edges. dbt does not
// store column lineage itself, so a column a parent model also has is a copy
// edge (src=dbt, conf=medium): the best signal without the compiled SQL.
func (g *ColumnGraph) DBTColumns(manifest, catalog []byte) (int, error) {
	var m dbtManifest
	var cat dbtCatalog
	if err := json.Unmarshal(manifest, &m); err != nil {
		return 0, fmt.Errorf("manifest.json: %w", err)
	}
	if err := json.Unmarshal(catalog, &cat); err != nil {
		return 0, fmt.Errorf("catalog.json: %w", err)
	}
	tableOf := map[string]string{}
	colsOf := map[string][]string{}
	for id, n := range cat.Nodes {
		sch := n.Metadata.Schema
		if sch == "" {
			sch = m.Nodes[id].Schema
		}
		name := n.Metadata.Name
		if name == "" {
			name = m.Nodes[id].Name
		}
		if sch == "" || name == "" {
			continue
		}
		key := strings.ToLower(sch + "." + name)
		tableOf[id] = key
		seen := map[string]bool{}
		for _, col := range n.Columns {
			cl := strings.ToLower(col.Name)
			if cl == "" || seen[cl] {
				continue
			}
			seen[cl] = true
			colsOf[id] = append(colsOf[id], cl)
			g.AddColumn(Column{ID: key + ":" + cl, DS: key, Name: cl, Kind: ColKindColumn})
		}
		sort.Strings(colsOf[id])
	}
	n := 0
	for id, node := range m.Nodes {
		child := tableOf[id]
		if child == "" {
			continue
		}
		for _, dep := range node.DependsOn.Nodes {
			parent := tableOf[dep]
			if parent == "" {
				continue
			}
			for _, col := range colsOf[id] {
				for _, pc := range colsOf[dep] {
					if pc != col {
						continue
					}
					g.AddEdge(ColEdge{From: parent + ":" + col, To: child + ":" + col, Kind: ColCopy, Src: "dbt", Conf: "medium"})
					n++
				}
			}
		}
	}
	return n, nil
}

// ---- Unity Catalog lineage (src=uc) ----

// UCLineageRow is one row of Unity Catalog column lineage
// (system.access.column_lineage, or the lineage API's column rows).
type UCLineageRow struct {
	SourceTable  string `json:"source_table"`
	SourceColumn string `json:"source_column"`
	TargetTable  string `json:"target_table"`
	TargetColumn string `json:"target_column"`
	EntityType   string `json:"entity_type,omitempty"` // NOTEBOOK, VIEW, FUNCTION, ...
}

// UCColumns adds typed column edges from Unity Catalog lineage rows: the most
// complete source when UC is on (docs/plan-radar.md 6.13). A same-name step is
// a copy, anything else an expression.
func (g *ColumnGraph) UCColumns(rows []UCLineageRow) int {
	n := 0
	for _, r := range rows {
		st, tt := normTable(r.SourceTable), normTable(r.TargetTable)
		sc, tc := normCol(r.SourceColumn), normCol(r.TargetColumn)
		if st == "" || tt == "" || sc == "" || tc == "" {
			continue
		}
		kind := ColExpr
		if sc == tc {
			kind = ColCopy
		}
		g.AddColumn(Column{ID: st + ":" + sc, DS: st, Name: sc, Kind: ColKindColumn})
		g.AddColumn(Column{ID: tt + ":" + tc, DS: tt, Name: tc, Kind: ColKindColumn})
		g.AddEdge(ColEdge{From: st + ":" + sc, To: tt + ":" + tc, Kind: kind, Src: "uc", Conf: "high"})
		n++
	}
	return n
}

// copyOrExpr is copy when the expression is just the column (maybe qualified).
func copyOrExpr(expr, col string) string {
	e := strings.ToLower(strings.TrimSpace(expr))
	e = strings.NewReplacer("[", "", "]", "", `"`, "").Replace(e)
	if e == col || strings.HasSuffix(e, "."+col) {
		return ColCopy
	}
	return ColExpr
}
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
