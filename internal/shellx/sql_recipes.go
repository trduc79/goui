package shellx

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// SQL recipes for triage (docs/plan-radar.md 5.9). Each builds one fixed SELECT
// from a template: identifiers are validated and bracketed, values are bound
// parameters, and the query passes the read-only guard like any other.

// sqlColumn validates a single column name and returns its bracketed form.
func sqlColumn(v string) (string, error) {
	if strings.Contains(v, ".") || !sqlIdentRe.MatchString(v) {
		return "", fmt.Errorf("%q is not a plain column name", shorten(v, 40))
	}
	return "[" + strings.ReplaceAll(v, "]", "]]") + "]", nil
}

// parseKeyList splits "a,b,c" into validated column names.
func parseKeyList(v string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, p := range strings.Split(v, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			return nil, fmt.Errorf("keys: an empty column in %q", shorten(v, 40))
		}
		if strings.Contains(p, ".") || !sqlIdentRe.MatchString(p) {
			return nil, fmt.Errorf("keys: %q is not a plain column name", shorten(p, 40))
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("keys: give at least one column")
	}
	return out, nil
}

// sqlPK lists the key columns of a table's primary key and unique indexes.
func sqlPK(ctx context.Context, c *recipeCall) (*Table, error) {
	if _, err := sqlIdent(c.p["table"]); err != nil {
		return nil, err
	}
	return c.sql(ctx, "SELECT i.name AS idx, CASE WHEN i.is_primary_key = 1 THEN 'pk' ELSE 'unique' END AS kind, "+
		"c.name AS col, ic.key_ordinal AS ord "+
		"FROM sys.indexes i "+
		"JOIN sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id AND ic.is_included_column = 0 "+
		"JOIN sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id "+
		"WHERE i.object_id = OBJECT_ID(@p1) AND (i.is_primary_key = 1 OR i.is_unique = 1) "+
		"ORDER BY i.name, ic.key_ordinal", []string{c.p["table"]})
}

// sqlDups counts duplicate key groups in a table. It returns counts only: the
// key values themselves are data and stay on the server.
func sqlDups(ctx context.Context, c *recipeCall) (*Table, error) {
	ident, err := sqlIdent(c.p["table"])
	if err != nil {
		return nil, err
	}
	keys, err := parseKeyList(c.p["keys"])
	if err != nil {
		return nil, err
	}
	cols := make([]string, len(keys))
	for i, k := range keys {
		if cols[i], err = sqlColumn(k); err != nil {
			return nil, err
		}
	}
	where := ""
	if w := strings.TrimSpace(c.p["where"]); w != "" {
		where = "WHERE (" + w + ") "
	}
	query := fmt.Sprintf("SELECT COUNT(*) AS dup_groups, COALESCE(SUM(n), 0) AS dup_rows, MAX(n) AS worst FROM ("+
		"SELECT %s, COUNT(*) AS n FROM %s %sGROUP BY %s HAVING COUNT(*) > 1) d",
		strings.Join(cols, ", "), ident, where, strings.Join(cols, ", "))
	return c.sql(ctx, query, nil)
}

// sqlRefs lists what a stored procedure or view reads and writes.
func sqlRefs(ctx context.Context, c *recipeCall) (*Table, error) {
	name := c.p["name"]
	if _, err := sqlIdent(name); err != nil {
		return nil, err
	}
	parts := strings.Split(name, ".")
	if len(parts) > 1 {
		name = strings.Join(parts[len(parts)-2:], ".")
	}
	return c.sql(ctx, "SELECT referenced_schema_name AS sch, referenced_entity_name AS name, "+
		"MAX(CASE WHEN is_selected = 1 THEN 1 ELSE 0 END) AS rd, "+
		"MAX(CASE WHEN is_updated = 1 THEN 1 ELSE 0 END) AS wr, "+
		"MAX(CASE WHEN is_insert_all = 1 THEN 1 ELSE 0 END) AS ins "+
		"FROM sys.dm_sql_referenced_entities(@p1, 'OBJECT') "+
		"WHERE referenced_entity_name IS NOT NULL "+
		"GROUP BY referenced_schema_name, referenced_entity_name ORDER BY 1, 2", []string{name})
}

// sqlFresh says how old a table's data is: the newest value of a column, the rows
// of the last day and the total.
func sqlFresh(ctx context.Context, c *recipeCall) (*Table, error) {
	ident, err := sqlIdent(c.p["table"])
	if err != nil {
		return nil, err
	}
	col, err := sqlColumn(c.p["col"])
	if err != nil {
		return nil, err
	}
	return c.sql(ctx, fmt.Sprintf("SELECT (SELECT MAX(%s) FROM %s) AS latest, "+
		"COALESCE(SUM(CASE WHEN %s >= DATEADD(day, -1, GETDATE()) THEN 1 ELSE 0 END), 0) AS last_day, "+
		"COUNT(*) AS total FROM %s", col, ident, col, ident), nil)
}

// numIDRe is a numeric id (an SSIS execution id, a job history id).
var numIDRe = regexp.MustCompile(`^[0-9]{1,19}$`)

// ssisErrors reads the errors of one SSIS execution from the SSISDB catalog. The
// server alias must point at SSISDB (or its database must be set).
func ssisErrors(ctx context.Context, c *recipeCall) (*Table, error) {
	return c.sql(ctx, "SELECT TOP 50 em.message_time AS time, em.package_name AS pkg, "+
		"em.message_source_name AS component, em.event_name AS event, em.message AS msg "+
		"FROM catalog.event_messages em "+
		"WHERE em.operation_id = @p1 AND em.event_name IN ('OnError', 'OnTaskFailed') "+
		"ORDER BY em.message_time", []string{c.p["id"]})
}

const ssisStatusQuery = "SELECT TOP 1 e.execution_id AS id, e.folder_name AS folder, e.project_name AS project, e.package_name AS pkg, " +
	"CASE e.status WHEN 1 THEN 'created' WHEN 2 THEN 'running' WHEN 3 THEN 'cancelled' " +
	"WHEN 4 THEN 'failed' WHEN 5 THEN 'pending' WHEN 6 THEN 'unexpected' " +
	"WHEN 7 THEN 'succeeded' WHEN 8 THEN 'stopping' WHEN 9 THEN 'completed' ELSE 'other' END AS state, " +
	"e.start_time AS start, e.end_time AS end FROM catalog.executions e WHERE e.execution_id = @p1"

func ssisStatus(ctx context.Context, c *recipeCall) (*Table, error) {
	return c.sql(ctx, ssisStatusQuery, []string{c.p["id"]})
}

// ssisRecent lists recent SSIS executions.
func ssisRecent(ctx context.Context, c *recipeCall) (*Table, error) {
	from := c.now.Add(-c.sinceDur()).UTC().Format("2006-01-02T15:04:05")
	pkg := c.p["package"]
	like := ""
	if pkg != "" {
		like = "%" + pkg + "%"
	}
	return c.sql(ctx, "SELECT TOP 50 e.execution_id AS id, e.package_name AS pkg, "+
		"CASE e.status WHEN 4 THEN 'failed' WHEN 7 THEN 'succeeded' WHEN 2 THEN 'running' "+
		"WHEN 3 THEN 'cancelled' WHEN 6 THEN 'unexpected' ELSE CAST(e.status AS varchar(3)) END AS state, "+
		"e.start_time AS start, e.end_time AS end, e.caller_name AS caller "+
		"FROM catalog.executions e "+
		"WHERE e.start_time >= @p1 AND (@p2 = '' OR e.package_name LIKE @p2) "+
		"ORDER BY e.execution_id DESC", []string{from, like})
}
