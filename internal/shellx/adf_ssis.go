package shellx

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"goui/internal/shellreq"
)

type ssisProfile struct {
	alias string
	db    string
	key   [32]byte
}

func ssisProfileKey(server, db string) [32]byte {
	return sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(server)) + "\x00" + strings.ToLower(strings.TrimSpace(db))))
}

func ssisProfiles(s *Service) ([]ssisProfile, error) {
	if !s.cfg.Has("sql") {
		return nil, fmt.Errorf("SSIS status needs the sql family on the helper")
	}
	seen := map[[32]byte]string{}
	var profiles []ssisProfile
	for _, alias := range s.sqlAliases() {
		h := s.cfg.SQLHosts[alias]
		if !strings.EqualFold(h.Database, "SSISDB") {
			continue
		}
		key := ssisProfileKey(h.Server, h.Database)
		if prior := seen[key]; prior != "" {
			return nil, fmt.Errorf("SSISDB profiles %q and %q have the same host/database; select one in the helper configuration", prior, alias)
		}
		seen[key] = alias
		profiles = append(profiles, ssisProfile{alias: alias, db: h.Database, key: key})
	}
	if len(profiles) == 0 {
		return nil, fmt.Errorf("no configured SQL profile has SSISDB as its database")
	}
	return profiles, nil
}

func ssisSourceProfile(a whyActivity, profiles []ssisProfile) ([]ssisProfile, error) {
	server := firstString(a.Input, "packageLocation.serverName", "ssisdb.serverName")
	db := firstString(a.Input, "packageLocation.databaseName", "ssisdb.databaseName")
	if server == "" && db == "" {
		if len(profiles) > 4 {
			return nil, fmt.Errorf("ADF omitted the SSIS host/database and more than four SSISDB profiles are configured")
		}
		return profiles, nil
	}
	if server == "" || db == "" {
		return nil, fmt.Errorf("ADF SSIS host/database metadata is incomplete")
	}
	key := ssisProfileKey(server, db)
	for _, profile := range profiles {
		if profile.key == key {
			return []ssisProfile{profile}, nil
		}
	}
	return nil, fmt.Errorf("no configured SQL profile matches the ADF SSIS host/database")
}

func ssisRunID(a whyActivity) (string, error) {
	var id string
	for _, path := range []string{"executionId", "executionID", "execution_id", "ssisExecutionId", "operationId"} {
		if v := getPath(a.Output, path); v != nil {
			switch x := v.(type) {
			case string:
				id = x
			case json.Number:
				id = x.String()
			default:
				return "", fmt.Errorf("SSIS execution id in ADF output is not numeric")
			}
			break
		}
	}
	if id == "" {
		if m := ssisExecutionID.FindStringSubmatch(a.ErrorMessage); m != nil {
			id = m[1]
		}
	}
	if id != "" && !numIDRe.MatchString(id) {
		return "", fmt.Errorf("SSIS execution id in ADF output is invalid")
	}
	return id, nil
}

func ssisPackage(a whyActivity) string {
	p := firstString(a.Input, "packageLocation.packagePath", "typeProperties.packageLocation.packagePath")
	if strings.HasPrefix(strings.TrimSpace(p), "@") {
		return "(dynamic package path)"
	}
	return shorten(Redact(p), 120)
}

func ssisDefinitionPackage(a *obj) string {
	if str(a.vals["type"]) != "ExecuteSSISPackage" {
		return ""
	}
	p := firstString(a, "packageLocation.packagePath", "typeProperties.packageLocation.packagePath")
	if strings.HasPrefix(strings.TrimSpace(p), "@") {
		return "(dynamic package path)"
	}
	return shorten(Redact(p), 120)
}

func ssisCell(t *Table, row []any, col string) (string, error) {
	for i, name := range t.Cols {
		if name == col {
			if i >= len(row) {
				break
			}
			switch v := row[i].(type) {
			case nil:
				return "", nil
			case string:
				return v, nil
			default:
				return fmt.Sprint(v), nil
			}
		}
	}
	return "", fmt.Errorf("SSISDB status result has no %s column", col)
}

func adfSSIS(ctx context.Context, c *recipeCall) (*Table, error) {
	run, err := c.showRun(ctx)
	if err != nil {
		return nil, err
	}
	f := newArmWhyFetcher(c, c.p["id"], run)
	from, to, err := f.Run(ctx, c.p["id"])
	if err != nil {
		return nil, err
	}
	acts, err := f.Activities(ctx, c.p["id"], from, to)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(acts, func(i, j int) bool { return acts[i].Start.Before(acts[j].Start) })
	t := &Table{Cols: []string{"activity", "adf_state", "package", "execution", "ssis_state", "profile", "start", "end"}, Rows: [][]any{}}
	var profiles []ssisProfile
	for _, a := range acts {
		if a.Type != "ExecuteSSISPackage" {
			continue
		}
		if len(t.Rows) >= 20 {
			c.more = true
			break
		}
		id, err := ssisRunID(a)
		if err != nil {
			return nil, err
		}
		pkg := ssisPackage(a)
		if id == "" {
			t.Rows = append(t.Rows, []any{a.Activity, a.Status, pkg, nil, "execution id unavailable", nil, nil, nil})
			continue
		}
		if profiles == nil {
			profiles, err = ssisProfiles(c.s)
			if err != nil {
				return nil, err
			}
		}
		candidates, err := ssisSourceProfile(a, profiles)
		if err != nil {
			return nil, err
		}
		row := []any{a.Activity, a.Status, pkg, id, "not visible in configured SSISDB profiles", nil, nil, nil}
		for _, profile := range candidates {
			result, more, err := c.s.sqlTable(ctx, shellreq.SQLReq{Host: profile.alias, DB: profile.db, Query: ssisStatusQuery, Params: []string{id}}, c.ent)
			if err != nil {
				return nil, fmt.Errorf("SSISDB profile %q: %w", profile.alias, err)
			}
			if more || len(result.Rows) > 1 {
				return nil, fmt.Errorf("SSISDB status for execution %s is not unique", id)
			}
			if len(result.Rows) == 0 {
				continue
			}
			if row[5] != nil {
				return nil, fmt.Errorf("SSIS execution %s is visible in multiple configured profiles", id)
			}
			r := result.Rows[0]
			state, err := ssisCell(result, r, "state")
			if err != nil {
				return nil, err
			}
			name, err := ssisCell(result, r, "pkg")
			if err != nil {
				return nil, err
			}
			folder, err := ssisCell(result, r, "folder")
			if err != nil {
				return nil, err
			}
			project, err := ssisCell(result, r, "project")
			if err != nil {
				return nil, err
			}
			if name != "" {
				var path []string
				for _, part := range []string{folder, project, name} {
					if part != "" {
						path = append(path, part)
					}
				}
				pkg = shorten(Redact(strings.Join(path, "/")), 120)
			}
			start, err := ssisCell(result, r, "start")
			if err != nil {
				return nil, err
			}
			end, err := ssisCell(result, r, "end")
			if err != nil {
				return nil, err
			}
			row = []any{a.Activity, a.Status, pkg, id, state, profile.alias, start, end}
		}
		t.Rows = append(t.Rows, row)
	}
	return t, nil
}
