package shellx

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// map.pbi: the Power BI side of the map. It calls the Power BI REST API with an
// AAD token the helper takes from az itself (never on the link, and az's
// read-only allowlist is not involved because this is an internal call), lists
// workspaces, datasets, datasources, reports and dashboards, and emits compact
// rows for the hub's map ingest:
//
//	kind=node  from=<node key>  name, type
//	kind=reads from=<sql alias/db> to=<model>   (a datasource feeds the model)
//	kind=serves from=<model> to=<report>
//
// A datasource server is mapped to the configured SQL alias; a server that is
// not an alias is skipped, so no server name ever crosses the link.

// pbiGet reads one Power BI REST path.
func (s *Service) pbiGet(ctx context.Context, path string) ([]byte, error) {
	tok, err := s.azToken(ctx, "https://analysis.windows.net/powerbi/api")
	if err != nil {
		return nil, err
	}
	base := s.pbiBase
	if base == "" {
		base = "https://api.powerbi.com"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	resp, err := armClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("power bi answered %d", resp.StatusCode)
	}
	return b, nil
}

// pbiList reads a {"value":[...]} answer.
func (s *Service) pbiList(ctx context.Context, path string) ([]*obj, error) {
	b, err := s.pbiGet(ctx, path)
	if err != nil {
		return nil, err
	}
	v, err := decodeOrdered(b)
	if err != nil {
		return nil, err
	}
	o, ok := v.(*obj)
	if !ok {
		return nil, fmt.Errorf("power bi printed no list")
	}
	arr, _ := o.vals["value"].([]any)
	var out []*obj
	for _, e := range arr {
		if x, ok := e.(*obj); ok {
			out = append(out, x)
		}
	}
	return out, nil
}

// listStrings is a JSON array cell as text.
func listStrings(v any) []string {
	arr, _ := v.([]any)
	out := make([]string, 0, len(arr))
	for _, e := range arr {
		out = append(out, fmt.Sprint(e))
	}
	return out
}

// sqlAliasFor maps a datasource server to the configured SQL alias.
func (c *recipeCall) sqlAliasFor(server string) (string, bool) {
	for alias, h := range c.s.cfg.SQLHosts {
		if h.Server != "" && strings.EqualFold(h.Server, server) {
			return alias, true
		}
	}
	return "", false
}

func capMore(c *recipeCall, n, max int) bool {
	if n >= max {
		c.more = true
		return true
	}
	return false
}

// mapPBI is the recipe.
func mapPBI(ctx context.Context, c *recipeCall) (*Table, error) {
	const capWS, capItems = 20, 100
	t := &Table{Cols: []string{"from", "to", "kind", "src", "conf", "run", "name", "type", "meta"}, Rows: [][]any{}}
	node := func(key, name, typ string, meta map[string]string) {
		m := ""
		if len(meta) > 0 {
			if b, err := json.Marshal(meta); err == nil {
				m = string(b)
			}
		}
		t.Rows = append(t.Rows, []any{key, "", "node", "pbi", "high", "", name, typ, m})
	}
	edge := func(from, to, kind string) {
		t.Rows = append(t.Rows, []any{from, to, kind, "pbi", "high", "", "", "", ""})
	}
	groups, err := c.s.pbiList(ctx, "/v1.0/myorg/groups")
	if err != nil {
		return nil, err
	}
	models := map[string]string{} // dataset id -> model node
	for i, w := range groups {
		if capMore(c, i, capWS) {
			break
		}
		wname, wid := str(w.vals["name"]), str(w.vals["id"])
		if wname == "" || wid == "" {
			continue
		}
		node("pbi:ws:"+wname, wname, "workspace", nil)
		wsPath := "/v1.0/myorg/groups/" + url.PathEscape(wid)

		datasets, err := c.s.pbiList(ctx, wsPath+"/datasets")
		if err != nil {
			continue // one workspace that cannot be read must not cost the rest
		}
		for j, d := range datasets {
			if capMore(c, j, capItems) {
				break
			}
			name, id := str(d.vals["name"]), str(d.vals["id"])
			if name == "" || id == "" {
				continue
			}
			key := "pbi:model:" + wname + "/" + name
			models[id] = key
			// The refresh is a fact about the model, not an edge: it rides on
			// the node row.
			meta := map[string]string{}
			if b, err := c.s.pbiGet(ctx, wsPath+"/datasets/"+url.PathEscape(id)+"/refreshSchedule"); err == nil {
				if v, derr := decodeOrdered(b); derr == nil {
					if o, ok := v.(*obj); ok {
						if en, _ := o.vals["enabled"].(bool); en {
							meta["schedule"] = strings.TrimSpace(strings.Join(listStrings(o.vals["days"]), ",") + " " + strings.Join(listStrings(o.vals["times"]), ","))
						} else {
							meta["schedule"] = "disabled"
						}
					}
				}
			}
			if refs, err := c.s.pbiList(ctx, wsPath+"/datasets/"+url.PathEscape(id)+"/refreshes?$top=1"); err == nil && len(refs) > 0 {
				meta["refresh_end"] = str(refs[0].vals["endTime"])
				meta["refresh_status"] = str(refs[0].vals["status"])
			}
			node(key, name, "model", meta)
			srcs, err := c.s.pbiList(ctx, wsPath+"/datasets/"+url.PathEscape(id)+"/datasources")
			if err != nil {
				continue
			}
			for _, ds := range srcs {
				server := str(getPath(ds, "connectionDetails.server"))
				db := str(getPath(ds, "connectionDetails.database"))
				alias, ok := c.sqlAliasFor(server)
				if !ok {
					continue // never send a server name that is not an alias
				}
				edge("sql:"+alias+"/"+db, key, "reads")
			}
		}
		reports, err := c.s.pbiList(ctx, wsPath+"/reports")
		if err != nil {
			continue
		}
		for j, rp := range reports {
			if capMore(c, j, capItems) {
				break
			}
			rname := str(rp.vals["name"])
			if rname == "" {
				continue
			}
			rkey := "pbi:report:" + wname + "/" + rname
			node(rkey, rname, "report", nil)
			if mk := models[str(rp.vals["datasetId"])]; mk != "" {
				edge(mk, rkey, "serves")
			}
		}
		if dash, err := c.s.pbiList(ctx, wsPath+"/dashboards"); err == nil {
			for j, d := range dash {
				if capMore(c, j, capItems) {
					break
				}
				name, id := str(d.vals["displayName"]), str(d.vals["id"])
				if name == "" {
					continue
				}
				key := "pbi:dashboard:" + wname + "/" + id
				if id == "" {
					key = "pbi:dashboard:" + wname + "/" + name
				}
				node(key, name, "dashboard", nil)
				edge("pbi:ws:"+wname, key, "serves") // so the dashboard is reachable in the graph
			}
		}
	}
	return t, nil
}
