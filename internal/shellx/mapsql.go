package shellx

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// map.sql: for the stored procedures the pipelines call, sql.refs says which
// tables they read and write, and the result is one compact edge row each:
//
//	from, to, kind, src, conf, run
//
// The rows have the same shape as map.observed, so the host lands them through
// the hub's map ingest. The procedure is a node (sql:<alias>/proc:<schema.name>),
// a read edge goes table -> proc and a write edge proc -> table.
func mapSQL(ctx context.Context, c *recipeCall) (*Table, error) {
	data, err := c.call(ctx, armReq{Method: "GET", Path: c.fpath() + "/pipelines"},
		append([]string{"datafactory", "pipeline", "list"}, c.factoryArgs()...)...)
	if err != nil {
		return nil, err
	}
	rows, _, err := azRows(data)
	if err != nil {
		return nil, err
	}
	procs := map[string]bool{}
	for _, o := range rows {
		acts, _ := firstPath(o, "activities", "properties.activities").([]any)
		for _, e := range acts {
			a, ok := e.(*obj)
			if !ok || str(a.vals["type"]) != "StoredProcedure" {
				continue
			}
			if n := findString(a, "storedProcedureName", 3); n != "" {
				procs[n] = true
			}
		}
	}
	names := make([]string, 0, len(procs))
	for n := range procs {
		names = append(names, n)
	}
	sort.Strings(names)

	alias := c.p["host"]
	if alias == "" {
		alias, _ = c.s.ctx.Get("sql")
	}
	t := &Table{Cols: []string{"from", "to", "kind", "src", "conf", "run"}, Rows: [][]any{}}
	seen := map[string]bool{}
	add := func(from, to, kind, proc string) {
		key := from + "|" + kind + "|" + to
		if seen[key] {
			return
		}
		seen[key] = true
		t.Rows = append(t.Rows, []any{from, to, kind, "sqldep", "high", proc})
	}
	for i, name := range names {
		if i >= 20 { // keep a big factory from turning into a storm of queries
			c.more = true
			break
		}
		ref := name
		if parts := strings.Split(name, "."); len(parts) > 1 {
			ref = strings.Join(parts[len(parts)-2:], ".")
		}
		res, err := c.sql(ctx, "SELECT referenced_schema_name AS sch, referenced_entity_name AS name, "+
			"MAX(CASE WHEN is_selected = 1 THEN 1 ELSE 0 END) AS rd, "+
			"MAX(CASE WHEN is_updated = 1 THEN 1 ELSE 0 END) AS wr, "+
			"MAX(CASE WHEN is_insert_all = 1 THEN 1 ELSE 0 END) AS ins "+
			"FROM sys.dm_sql_referenced_entities(@p1, 'OBJECT') "+
			"WHERE referenced_entity_name IS NOT NULL "+
			"GROUP BY referenced_schema_name, referenced_entity_name", []string{ref})
		if err != nil {
			continue // one unreadable procedure must not cost the harvest
		}
		procKey := "sql:" + alias + "/proc:" + ref
		for _, row := range res.Rows {
			sch, tbl := fmt.Sprint(row[0]), fmt.Sprint(row[1])
			tableKey := "sql:" + alias + "/" + sch + "." + tbl
			if fmt.Sprint(row[2]) == "1" {
				add(tableKey, procKey, "reads", ref)
			}
			if fmt.Sprint(row[3]) == "1" || fmt.Sprint(row[4]) == "1" {
				add(procKey, tableKey, "writes", ref)
			}
		}
	}
	return t, nil
}
