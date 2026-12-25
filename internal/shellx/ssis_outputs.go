package shellx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
)

type ssisOutputFile struct {
	Packages   map[string][]string            `json:"packages,omitempty"`
	Components map[string]map[string][]string `json:"components,omitempty"`
}

func blobCandidate(raw string, scopes []BlobScope) (string, bool) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "https://") {
		u, err := url.Parse(raw)
		if err != nil || u.User != nil || !strings.HasSuffix(strings.ToLower(u.Hostname()), ".blob.core.windows.net") {
			return "", false
		}
		raw = strings.TrimSuffix(strings.ToLower(u.Hostname()), ".blob.core.windows.net") + u.EscapedPath()
	}
	parts := strings.SplitN(strings.TrimPrefix(raw, "/"), "/", 3)
	if len(parts) != 3 || !blobAccountRe.MatchString(parts[0]) || !blobContainerRe.MatchString(parts[1]) ||
		parts[2] == "" || !blobPathRe.MatchString(parts[2]) {
		return "", false
	}
	if _, ok := FindBlobScope(scopes, parts[0], parts[1], strings.TrimSuffix(parts[2], "/")); !ok {
		return "", false
	}
	return strings.Join(parts, "/"), true
}

func validateSSISOutputPaths(owner string, paths []string, scopes []BlobScope) error {
	if len(paths) < 1 || len(paths) > 3 {
		return fmt.Errorf("%s needs 1-3 output paths or prefixes", owner)
	}
	seen := map[string]bool{}
	for i, path := range paths {
		clean, ok := blobCandidate(path, scopes)
		if !ok || clean != path || seen[path] {
			return fmt.Errorf("%s output %d is duplicate or outside GOUI_BLOB_ALLOW", owner, i+1)
		}
		seen[path] = true
	}
	return nil
}

func loadSSISOutputs(path string, scopes []BlobScope) (map[string][]string, map[string]map[string][]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	if len(data) > 64<<10 {
		return nil, nil, fmt.Errorf("mapping exceeds 64 KiB")
	}
	var file ssisOutputFile
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&file); err != nil {
		return nil, nil, err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, nil, fmt.Errorf("mapping has trailing content")
	}
	if len(file.Packages) == 0 && len(file.Components) == 0 {
		return nil, nil, fmt.Errorf("mapping needs packages or components")
	}
	for pkg, paths := range file.Packages {
		if strings.TrimSpace(pkg) == "" || len(pkg) > 200 {
			return nil, nil, fmt.Errorf("each SSIS package needs a name of at most 200 characters")
		}
		if err := validateSSISOutputPaths(fmt.Sprintf("package %q", shorten(pkg, 60)), paths, scopes); err != nil {
			return nil, nil, err
		}
	}
	for pipeline, activities := range file.Components {
		if strings.TrimSpace(pipeline) == "" || len(pipeline) > 200 || len(activities) == 0 {
			return nil, nil, fmt.Errorf("each component mapping needs a pipeline name and activity")
		}
		for activity, paths := range activities {
			if strings.TrimSpace(activity) == "" || len(activity) > 200 {
				return nil, nil, fmt.Errorf("pipeline %q has an invalid SSIS component name", shorten(pipeline, 60))
			}
			owner := fmt.Sprintf("pipeline %q component %q", shorten(pipeline, 60), shorten(activity, 60))
			if err := validateSSISOutputPaths(owner, paths, scopes); err != nil {
				return nil, nil, err
			}
		}
	}
	return file.Packages, file.Components, nil
}

type ssisBlobCandidate struct {
	path, source string
}

func inferSSISBlobs(a whyActivity, mapped []ssisBlobCandidate, scopes []BlobScope) []ssisBlobCandidate {
	seen := map[string]bool{}
	var out []ssisBlobCandidate
	add := func(raw, source string) {
		if path, ok := blobCandidate(raw, scopes); ok && !seen[path] {
			seen[path] = true
			out = append(out, ssisBlobCandidate{path: path, source: source})
		}
	}
	for _, candidate := range mapped {
		add(candidate.path, candidate.source)
	}
	var walk func(any, string, bool, int)
	walk = func(v any, source string, target bool, depth int) {
		if depth > 6 {
			return
		}
		switch x := v.(type) {
		case *obj:
			if x == nil {
				return
			}
			for _, k := range x.keys {
				name := strings.ToLower(k)
				output := target || strings.Contains(name, "output") || strings.Contains(name, "destination") ||
					strings.Contains(name, "sink") || strings.Contains(name, "target")
				walk(x.vals[k], source, output, depth+1)
			}
		case []any:
			for _, item := range x {
				walk(item, source, target, depth+1)
			}
		case string:
			if target {
				add(x, source)
			}
		}
	}
	walk(a.Output, "ADF output", false, 0)
	walk(a.Input, "ADF input output parameter", false, 0)
	if strings.Contains(strings.ToLower(a.ErrorMessage), "lease") {
		for _, raw := range urlTextRe.FindAllString(a.ErrorMessage, 3) {
			add(raw, "ADF lease error")
		}
	}
	return out
}

func (c *recipeCall) ssisBlobMetadata(ctx context.Context, path string) (lease, modified string, err error) {
	account, container, blob, err := c.blobScope(path)
	if err != nil {
		return "", "", err
	}
	data, err := c.az(ctx, "storage", "blob", "show", "--account-name", account, "--container-name", container,
		"--name", blob, "--auth-mode", "login", "--query", blobShowQuery)
	if err != nil {
		return "", "", err
	}
	rows, _, err := azRows(data)
	if err != nil {
		return "", "", err
	}
	if len(rows) == 0 {
		return "", "", fmt.Errorf("blob metadata for a candidate was empty")
	}
	return str(rows[0].vals["lease"]), str(rows[0].vals["modified"]), nil
}

func adfSSISOutputs(ctx context.Context, c *recipeCall) (*Table, error) {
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
	t := &Table{Cols: []string{"activity", "package", "blob", "source", "lease", "modified", "note"}, Rows: [][]any{}}
	var defActs []any
	defLoaded := false
	for _, a := range acts {
		if a.Type != "ExecuteSSISPackage" || (c.p["activity"] != "" && a.Activity != c.p["activity"]) {
			continue
		}
		pkgKey := firstString(a.Input, "packageLocation.packagePath", "typeProperties.packageLocation.packagePath")
		if strings.HasPrefix(strings.TrimSpace(pkgKey), "@") {
			pkgKey = ""
		}
		pkg := ssisPackage(a)
		if pkgKey == "" && len(c.s.ssisOutputs) > 0 {
			if !defLoaded {
				defLoaded = true
				if pipeline := str(run.vals["pipelineName"]); pipeline != "" {
					def, err := c.showPipeline(ctx, pipeline)
					if err != nil {
						return nil, err
					}
					defActs, _ = firstPath(def, "activities", "properties.activities").([]any)
				}
			}
			for _, item := range defActs {
				if o, ok := item.(*obj); ok && str(o.vals["name"]) == a.Activity {
					pkgKey = firstString(o, "packageLocation.packagePath", "typeProperties.packageLocation.packagePath")
					if strings.HasPrefix(strings.TrimSpace(pkgKey), "@") {
						pkgKey = ""
					} else {
						pkg = shorten(Redact(pkgKey), 120)
					}
					break
				}
			}
		}
		pipeline := str(run.vals["pipelineName"])
		var mapped []ssisBlobCandidate
		for _, path := range c.s.ssisComponentOutputs[pipeline][a.Activity] {
			mapped = append(mapped, ssisBlobCandidate{path: path, source: "reviewed component map"})
		}
		for _, path := range c.s.ssisOutputs[pkgKey] {
			mapped = append(mapped, ssisBlobCandidate{path: path, source: "reviewed package map"})
		}
		candidates := inferSSISBlobs(a, mapped, c.s.cfg.BlobAllow)
		if len(candidates) == 0 {
			t.Rows = append(t.Rows, []any{a.Activity, pkg, nil, nil, nil, nil, "no allowlisted output evidence; add a reviewed component or package mapping"})
			continue
		}
		activityRows := 0
		for _, candidate := range candidates {
			if activityRows >= 3 {
				c.more = true
				break
			}
			if len(t.Rows) >= 20 {
				c.more = true
				return t, nil
			}
			account, container, blob, err := c.blobScope(candidate.path)
			if err != nil {
				return nil, err
			}
			if strings.HasSuffix(candidate.path, "/") {
				prefix := blob + "/"
				rows, err := c.blobList(ctx, account, container, prefix)
				if err != nil {
					return nil, err
				}
				if len(rows) >= 5000 {
					c.more = true
				}
				found := 0
				for _, o := range rows {
					if str(o.vals["lease"]) != "locked" {
						continue
					}
					name := str(o.vals["name"])
					if !strings.HasPrefix(name, prefix) {
						continue
					}
					if activityRows >= 3 || len(t.Rows) >= 20 {
						c.more = true
						break
					}
					t.Rows = append(t.Rows, []any{a.Activity, pkg, account + "/" + container + "/" + name,
						candidate.source + " prefix", "locked", str(o.vals["modified"]), "candidate; confirm before any lease break"})
					found++
					activityRows++
				}
				if found == 0 {
					t.Rows = append(t.Rows, []any{a.Activity, pkg, candidate.path, candidate.source + " prefix",
						nil, nil, "no locked blob found under this prefix"})
					activityRows++
				}
				continue
			}
			lease, modified, err := c.ssisBlobMetadata(ctx, candidate.path)
			if err != nil {
				return nil, err
			}
			t.Rows = append(t.Rows, []any{a.Activity, pkg, candidate.path, candidate.source, lease, modified,
				"candidate; confirm before any lease break"})
			activityRows++
		}
	}
	return t, nil
}
