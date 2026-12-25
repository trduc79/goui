package shellx

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"goui/internal/shellreq"
)

// Recipes are prepared, read-only explorations ("adf.runs since=24h status=Failed")
// built from az calls. The host sends a name and a few parameters (a handful of
// bytes); the helper builds the az commands, which still pass the az allowlist
// one by one, and shapes the result. A recipe is never a way around the
// allowlist: it only calls the same checked path as the az operation.

var (
	durRe  = regexp.MustCompile(`^([0-9]{1,4})([mhd])$`)
	nameRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_ .()\-]{0,127}$`)
	// recipe values that name a run: a short id or a GUID
	runIDRe = regexp.MustCompile(`^(#[0-9a-fA-F]{8,32}|[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})$`)
)

const (
	maxSince       = 720 * time.Hour
	maxRecipePages = 10
	maxRecipeRows  = 5000
)

type recipeParam struct {
	Name       string
	Kind       string // dur, enum, name, id
	Default    string
	Values     []string // enum
	Positional bool     // may be given without "name="
	Required   bool
}

type recipe struct {
	Name   string
	Doc    string
	Needs  []string // "rg", "df": from the context or rg=/df= arguments
	Params []recipeParam
	Write  bool // changes something: needs -shell-adf-write and a confirmation
	run    func(ctx context.Context, c *recipeCall) (*Table, error)
}

// recipeCall is what a recipe sees: checked parameters and a way to call az.
type recipeCall struct {
	s   *Service
	ent *auditEntry
	p   map[string]string
	rg  string
	df  string
	now time.Time
	// more is set by a recipe that knows the source had more rows than it read.
	more bool
}

// az runs one allowlisted az command and returns its raw JSON output.
func (c *recipeCall) az(ctx context.Context, tokens ...string) ([]byte, error) {
	return c.s.azRaw(ctx, tokens, c.ent)
}

// fpath is the ARM path of the factory (with {sub} for the subscription id).
func (c *recipeCall) fpath() string {
	return "/subscriptions/{sub}/resourceGroups/" + url.PathEscape(c.rg) + "/providers/Microsoft.DataFactory/factories/" + url.PathEscape(c.df)
}

// call answers a recipe's question over the REST fast path, and with the az
// command when the fast path cannot (no token, a refusal, no network).
func (c *recipeCall) call(ctx context.Context, r armReq, azTokens ...string) ([]byte, error) {
	if !c.s.cfg.NoRest && c.s.cfg.Has("az") {
		if b, err := c.s.arm(ctx, r); err == nil {
			c.ent.Via = "rest"
			return b, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return c.az(ctx, azTokens...)
}

// factoryArgs are the -g/--factory-name pair almost every ADF command takes.
func (c *recipeCall) factoryArgs() []string {
	return []string{"-g", c.rg, "--factory-name", c.df}
}

func (c *recipeCall) since() (from, to string) {
	d := c.sinceDur()
	return c.now.Add(-d).UTC().Format("2006-01-02T15:04:05Z"), c.now.UTC().Format("2006-01-02T15:04:05Z")
}

func (c *recipeCall) sinceDur() time.Duration {
	d, _ := parseDur(c.p["since"])
	return d
}

func parseDur(s string) (time.Duration, error) {
	m := durRe.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("%q is not a duration (examples: 90m, 24h, 7d)", s)
	}
	n, _ := strconv.Atoi(m[1])
	unit := map[string]time.Duration{"m": time.Minute, "h": time.Hour, "d": 24 * time.Hour}[m[2]]
	d := time.Duration(n) * unit
	if d <= 0 || d > maxSince {
		return 0, fmt.Errorf("%q is outside 1m..30d", s)
	}
	return d, nil
}

var adfStatuses = []string{"Succeeded", "Failed", "InProgress", "Cancelled", "Queued", "Cancelling"}

func sinceParam() recipeParam {
	return recipeParam{Name: "since", Kind: "dur", Default: "24h", Positional: true}
}

var factoryNeeds = []string{"rg", "df"}

// recipeList is the built-in set, in the order the list shows them.
func recipeList() []*recipe {
	return []*recipe{
		{Name: "sql.hosts", Doc: "the configured server aliases and their default database (no server names)", run: sqlHosts},
		{Name: "sql.dbs", Doc: "databases on the server: host=<alias>", Params: sqlHostParams(), run: sqlRecipe(
			"SELECT name, state_desc AS state FROM sys.databases ORDER BY name", nil)},
		{Name: "sql.tables", Doc: "tables and views, optionally filtered: sql.tables <like>", Params: append(sqlHostParams(), recipeParam{Name: "like", Kind: "like", Positional: true}),
			run: sqlTables},
		{Name: "sql.cols", Doc: "columns of a table: sql.cols <schema.table>", Params: append(sqlHostParams(), recipeParam{Name: "table", Kind: "ident", Positional: true, Required: true}),
			run: sqlCols},
		{Name: "sql.count", Doc: "approximate row count of a table (from the partition statistics, fast): sql.count <schema.table>",
			Params: append(sqlHostParams(), recipeParam{Name: "table", Kind: "ident", Positional: true, Required: true}), run: sqlCount},
		{Name: "sql.top", Doc: "the first rows of a table: sql.top <schema.table> [n=10]",
			Params: append(sqlHostParams(), recipeParam{Name: "table", Kind: "ident", Positional: true, Required: true}, recipeParam{Name: "n", Kind: "int", Default: "10", Positional: true}),
			run:    sqlTop},
		{Name: "sql.pk", Doc: "the key columns of a table's primary key and unique indexes: sql.pk <schema.table>",
			Params: append(sqlHostParams(), recipeParam{Name: "table", Kind: "ident", Positional: true, Required: true}), run: sqlPK},
		{Name: "sql.dups", Doc: "counts of duplicate key groups (no key values): sql.dups <schema.table> keys=a,b [where=predicate]",
			Params: append(sqlHostParams(), recipeParam{Name: "table", Kind: "ident", Positional: true, Required: true},
				recipeParam{Name: "keys", Kind: "keys", Positional: true, Required: true}, recipeParam{Name: "where", Kind: "text"}), run: sqlDups},
		{Name: "sql.refs", Doc: "what a procedure or view reads and writes: sql.refs <schema.name>",
			Params: append(sqlHostParams(), recipeParam{Name: "name", Kind: "ident", Positional: true, Required: true}), run: sqlRefs},
		{Name: "sql.fresh", Doc: "how old a table's data is: sql.fresh <schema.table> col=<date column>",
			Params: append(sqlHostParams(), recipeParam{Name: "table", Kind: "ident", Positional: true, Required: true},
				recipeParam{Name: "col", Kind: "col", Positional: true, Required: true}), run: sqlFresh},
		{Name: "ssis.errors", Doc: "the OnError and OnTaskFailed messages of one SSIS execution: ssis.errors <execution id>",
			Params: append(sqlHostParams(), recipeParam{Name: "id", Kind: "idnum", Positional: true, Required: true}), run: ssisErrors},
		{Name: "ssis.status", Doc: "one SSISDB execution's package and status: ssis.status <execution id> [host=alias]",
			Params: append(sqlHostParams(), recipeParam{Name: "id", Kind: "idnum", Positional: true, Required: true}), run: ssisStatus},
		{Name: "ssis.recent", Doc: "recent SSIS executions: ssis.recent [package] [since=24h]",
			Params: append([]recipeParam{{Name: "package", Kind: "like", Positional: true}, sinceParam()}, sqlHostParams()...), run: ssisRecent},
		{Name: "adf.factories", Doc: "data factories you can see (rg= limits to one group)", run: adfFactories},
		{Name: "adf.pipelines", Doc: "pipelines: name, folder, activity count, parameters", Needs: factoryNeeds,
			run: adfList([]string{"datafactory", "pipeline", "list"}, "/pipelines", []colSpec{
				{"name", []string{"name"}, ""},
				{"folder", []string{"folder.name", "properties.folder.name"}, ""},
				{"acts", []string{"activities", "properties.activities"}, "count"},
				{"params", []string{"parameters", "properties.parameters"}, "keys"},
			})},
		{Name: "adf.pipeline", Doc: "one pipeline, one row per activity: adf.pipeline <name>", Needs: factoryNeeds,
			Params: []recipeParam{{Name: "name", Kind: "name", Positional: true, Required: true}}, run: adfPipeline},
		{Name: "adf.runs", Doc: "pipeline runs: since=24h status=Failed pipeline=<name>", Needs: factoryNeeds,
			Params: []recipeParam{sinceParam(), {Name: "status", Kind: "enum", Values: adfStatuses}, {Name: "pipeline", Kind: "name"}},
			run:    adfRuns},
		{Name: "adf.run", Doc: "one run, key and value: adf.run <run id or #short id>", Needs: factoryNeeds,
			Params: []recipeParam{{Name: "id", Kind: "id", Positional: true, Required: true}}, run: adfRun},
		{Name: "adf.acts", Doc: "activity runs of one pipeline run: adf.acts <run id> [status=Failed]", Needs: factoryNeeds,
			Params: []recipeParam{{Name: "id", Kind: "id", Positional: true, Required: true}, {Name: "status", Kind: "enum", Values: adfStatuses}},
			run:    adfActs},
		{Name: "adf.ssis", Doc: "SSIS activities in one ADF run, their packages and exact SSISDB execution statuses: adf.ssis <run id>", Needs: factoryNeeds,
			Params: []recipeParam{{Name: "id", Kind: "id", Positional: true, Required: true}}, run: adfSSIS},
		{Name: "adf.ssis-outputs", Doc: "read-only SSIS output/lease candidates from ADF metadata and a reviewed component/package map: adf.ssis-outputs <run id> [activity]", Needs: factoryNeeds,
			Params: []recipeParam{{Name: "id", Kind: "id", Positional: true, Required: true}, {Name: "activity", Kind: "name", Positional: true}}, run: adfSSISOutputs},
		{Name: "adf.why", Doc: "the failure chain of a run, from the top pipeline down to the root activity: adf.why <run id>", Needs: factoryNeeds,
			Params: []recipeParam{{Name: "id", Kind: "id", Positional: true, Required: true}}, run: adfWhy},
		{Name: "adf.copy", Doc: "what a copy activity read and wrote: adf.copy <run id> [activity]", Needs: factoryNeeds,
			Params: []recipeParam{{Name: "id", Kind: "id", Positional: true, Required: true}, {Name: "activity", Kind: "name", Positional: true}}, run: adfCopy},
		{Name: "adf.deps", Doc: "why a dependency check stopped a pipeline: adf.deps <pipeline> [run id]", Needs: factoryNeeds,
			Params: []recipeParam{{Name: "pipeline", Kind: "name", Positional: true, Required: true}, {Name: "run", Kind: "id", Positional: true}}, run: adfDeps},
		{Name: "dbx.run", Doc: "the failed task(s) of a Databricks run, with error and trace: dbx.run <run id> [ws=alias]",
			Params: []recipeParam{{Name: "id", Kind: "name", Positional: true, Required: true}, {Name: "ws", Kind: "alias"}}, run: dbxRunRecipe},
		{Name: "dbx.runs", Doc: "Databricks runs: since=24h state=FAILED ws=alias",
			Params: []recipeParam{sinceParam(), {Name: "state", Kind: "name"}, {Name: "ws", Kind: "alias"}}, run: dbxRunsRecipe},
		{Name: "dbx.jobs", Doc: "Databricks jobs: id, name, schedule, task count [ws=alias]",
			Params: []recipeParam{{Name: "ws", Kind: "alias"}}, run: dbxJobsRecipe},
		{Name: "dbx.job", Doc: "the tasks of one Databricks job: dbx.job <job id> [ws=alias]",
			Params: []recipeParam{{Name: "id", Kind: "name", Positional: true, Required: true}, {Name: "ws", Kind: "alias"}}, run: dbxJobRecipe},
		{Name: "dbx.status", Doc: "each Databricks profile: ok or needs-login, CLI version [ws=alias]",
			Params: []recipeParam{{Name: "ws", Kind: "alias"}}, run: dbxStatusRecipe},
		{Name: "dbx.health", Doc: "per Databricks job: ok, failed, last failure: since=24h [ws=alias]",
			Params: []recipeParam{sinceParam(), {Name: "ws", Kind: "alias"}}, run: dbxHealthRecipe},
		{Name: "blob.show", Doc: "one blob's size, times, lease and type: blob.show <account/container/path>",
			Params: []recipeParam{{Name: "path", Kind: "path", Positional: true, Required: true}}, run: blobShow},
		{Name: "blob.leased", Doc: "blobs under a prefix whose lease is locked: blob.leased <account/container> [prefix]",
			Params: []recipeParam{{Name: "path", Kind: "path", Positional: true, Required: true}, {Name: "prefix", Kind: "path"}}, run: blobLeased},
		{Name: "blob.ls", Doc: "recent blobs under a prefix: blob.ls <account/container> [prefix] [since=24h]",
			Params: []recipeParam{{Name: "path", Kind: "path", Positional: true, Required: true}, {Name: "prefix", Kind: "path"}, sinceParam()}, run: blobLS},
		{Name: "radar.control", Doc: "pause, resume or force the running Radar watch once: radar.control <pause|resume|now>",
			Params: []recipeParam{{Name: "op", Kind: "enum", Values: []string{"pause", "resume", "now"}, Positional: true, Required: true}}, run: radarControl},
		{Name: "radar.probe-test", Doc: "read-only test of an approved probe in the running Radar watch: radar.probe-test <id>",
			Params: []recipeParam{{Name: "id", Kind: "name", Positional: true, Required: true}}, run: radarProbeTest},
		{Name: "fix.lease", Doc: "break a stuck blob lease (a WRITE: preview first, then confirm=<token>): fix.lease <account/container/path> [confirm]",
			Params: []recipeParam{{Name: "path", Kind: "path", Positional: true, Required: true}, {Name: "confirm", Kind: "token"}}, run: fixLease},
		{Name: "fix.theobald-recover", Doc: "break one exact reviewed SSIS component blob lease and rerun the root pipeline from failure (a WRITE: preview first, then confirm=<token>)", Write: true, Needs: factoryNeeds,
			Params: []recipeParam{{Name: "id", Kind: "id", Positional: true, Required: true}, {Name: "activity", Kind: "name", Positional: true}, confirmParam()},
			run:    fixTheobaldRecover},
		{Name: "adf.triggers", Doc: "triggers: name, type, state", Needs: factoryNeeds,
			run: adfList([]string{"datafactory", "trigger", "list"}, "/triggers", []colSpec{
				{"name", []string{"name"}, ""},
				{"type", []string{"properties.type", "type"}, "type"},
				{"state", []string{"properties.runtimeState", "runtimeState"}, ""},
			})},
		{Name: "adf.trigger-runs", Doc: "trigger runs: since=24h", Needs: factoryNeeds,
			Params: []recipeParam{sinceParam()}, run: adfTriggerRuns},
		{Name: "adf.linked", Doc: "linked services: name, type, integration runtime", Needs: factoryNeeds,
			run: adfList([]string{"datafactory", "linked-service", "list"}, "/linkedservices", []colSpec{
				{"name", []string{"name"}, ""},
				{"type", []string{"properties.type", "type"}, "type"},
				{"ir", []string{"properties.connectVia.referenceName", "connectVia.referenceName"}, ""},
			})},
		{Name: "adf.datasets", Doc: "datasets: name, type, linked service", Needs: factoryNeeds,
			run: adfList([]string{"datafactory", "dataset", "list"}, "/datasets", []colSpec{
				{"name", []string{"name"}, ""},
				{"type", []string{"properties.type", "type"}, "type"},
				{"linked", []string{"properties.linkedServiceName.referenceName", "linkedServiceName.referenceName"}, ""},
			})},
		{Name: "adf.ir", Doc: "integration runtimes: name, type, state", Needs: factoryNeeds,
			run: adfList([]string{"datafactory", "integration-runtime", "list"}, "/integrationRuntimes", []colSpec{
				{"name", []string{"name"}, ""},
				{"type", []string{"properties.type", "type"}, "type"},
				{"state", []string{"properties.state", "state"}, ""},
			})},
		{Name: "adf.rerun", Doc: "rerun a run (a WRITE: first call previews, repeat with confirm=<token>): adf.rerun <run id> [from=failure|start]", Write: true, Needs: factoryNeeds,
			Params: []recipeParam{{Name: "id", Kind: "id", Positional: true, Required: true}, {Name: "from", Kind: "enum", Values: []string{"failure", "start"}, Default: "failure"}, confirmParam()},
			run:    adfRerun},
		{Name: "adf.cancel", Doc: "cancel a running run (a WRITE: first call previews, repeat with confirm=<token>): adf.cancel <run id> [recursive=true|false]", Write: true, Needs: factoryNeeds,
			Params: []recipeParam{{Name: "id", Kind: "id", Positional: true, Required: true}, {Name: "recursive", Kind: "enum", Values: []string{"true", "false"}, Default: "true"}, confirmParam()},
			run:    adfCancel},
		{Name: "adf.health", Doc: "per pipeline: ok, failed, running, last failure: since=24h", Needs: factoryNeeds,
			Params: []recipeParam{sinceParam()}, run: adfHealth},
		{Name: "adf.failures", Doc: "the top-level failures of the window with their root cause and whether they recovered: adf.failures [since=24h]", Needs: factoryNeeds,
			Params: []recipeParam{sinceParam()}, run: adfFailures},
		{Name: "map.adf", Doc: "ADF objects as compact records with a hash (with -changed, only what changed): kind, name, node, hash, calls, datasets", Needs: factoryNeeds,
			run: mapADF},
		{Name: "map.observed", Doc: "resolved data edges from the window's activity runs, deduplicated: since=24h", Needs: factoryNeeds,
			Params: []recipeParam{sinceParam()}, run: mapObserved},
		{Name: "map.sql", Doc: "reads/writes edges of the procedures the pipelines call (sql.refs), one row per edge", Needs: factoryNeeds,
			Params: sqlHostParams(), run: mapSQL},
		{Name: "map.pbi", Doc: "Power BI workspaces, models, reports and their lineage rows (a datasource feeds a model, a model serves a report)", run: mapPBI},
		{Name: "map.dbx", Doc: "one explicitly selected Databricks job and its task dependencies: map.dbx <job id> [ws=alias]",
			Params: []recipeParam{{Name: "id", Kind: "name", Positional: true, Required: true}, {Name: "ws", Kind: "alias"}}, run: mapDbx},
	}
}

// RecipeNames lists the built-in recipes with a line of help, for -list.
func RecipeNames() []string {
	var out []string
	for _, r := range recipeList() {
		out = append(out, r.Name+"\t"+r.Doc)
	}
	return out
}

func findRecipe(name string) *recipe {
	for _, r := range recipeList() {
		if r.Name == name {
			return r
		}
	}
	return nil
}

// CheckRecipe validates a recipe name and its arguments without running
// anything. The host calls it to refuse a bad request before typing it.
func CheckRecipe(name string, args []string) error {
	r := findRecipe(name)
	if r == nil {
		return unknownRecipe(name)
	}
	_, err := bindRecipe(r, args)
	return err
}

func unknownRecipe(name string) error {
	var names []string
	for _, r := range recipeList() {
		names = append(names, r.Name)
	}
	return fmt.Errorf("unknown recipe %q (have: %s)", name, strings.Join(names, ", "))
}

// bindRecipe maps "name=value" and positional arguments to parameters and checks
// each value. rg and df are always accepted.
func bindRecipe(r *recipe, args []string) (map[string]string, error) {
	byName := map[string]recipeParam{}
	var positional []recipeParam
	for _, p := range r.Params {
		byName[p.Name] = p
		if p.Positional {
			positional = append(positional, p)
		}
	}
	vals := map[string]string{}
	for _, a := range args {
		key, val, named := strings.Cut(a, "=")
		if named {
			if _, ok := byName[key]; !ok && key != "rg" && key != "df" && !(strings.HasPrefix(r.Name, "sql.") && (key == "host" || key == "db")) {
				named = false // an "=" inside a positional value
			}
		}
		if !named {
			if len(positional) == 0 {
				return nil, fmt.Errorf("%s: unexpected argument %q", r.Name, shorten(a, 40))
			}
			key, val, positional = positional[0].Name, a, positional[1:]
		}
		if _, dup := vals[key]; dup {
			return nil, fmt.Errorf("%s: %s given twice", r.Name, key)
		}
		if key == "host" || key == "db" {
			if _, declared := byName[key]; !declared {
				return nil, fmt.Errorf("%s: unexpected argument %q", r.Name, key+"=")
			}
		}
		if key == "rg" || key == "df" {
			if !nameRe.MatchString(val) {
				return nil, fmt.Errorf("%s: %s=%q is not a valid name", r.Name, key, shorten(val, 40))
			}
			vals[key] = val
			continue
		}
		v, err := checkParam(byName[key], val)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", r.Name, err)
		}
		vals[key] = v
	}
	for _, p := range r.Params {
		if _, ok := vals[p.Name]; !ok && p.Default != "" {
			vals[p.Name] = p.Default
		}
		if _, ok := vals[p.Name]; !ok && p.Required {
			return nil, fmt.Errorf("%s: %s is required (usage: %s)", r.Name, p.Name, r.Doc)
		}
	}
	return vals, nil
}

func checkParam(p recipeParam, v string) (string, error) {
	switch p.Kind {
	case "dur":
		if _, err := parseDur(v); err != nil {
			return "", fmt.Errorf("%s: %w", p.Name, err)
		}
	case "enum":
		for _, ok := range p.Values {
			if strings.EqualFold(ok, v) {
				return ok, nil
			}
		}
		return "", fmt.Errorf("%s=%q is not one of %s", p.Name, shorten(v, 30), strings.Join(p.Values, ", "))
	case "name":
		if !nameRe.MatchString(v) {
			return "", fmt.Errorf("%s=%q is not a valid name", p.Name, shorten(v, 40))
		}
	case "alias":
		if !sqlAliasRe.MatchString(v) {
			return "", fmt.Errorf("%s=%q is not a server alias", p.Name, shorten(v, 30))
		}
	case "dbname":
		if !sqlDBRe.MatchString(v) {
			return "", fmt.Errorf("%s=%q is not a valid database name", p.Name, shorten(v, 40))
		}
	case "ident":
		if _, err := sqlIdent(v); err != nil {
			return "", fmt.Errorf("%s: %w", p.Name, err)
		}
	case "like":
		if len(v) > 100 || strings.ContainsAny(v, "\x00\r\n") {
			return "", fmt.Errorf("%s: at most 100 characters, one line", p.Name)
		}
	case "text":
		if len(v) > 500 || strings.ContainsAny(v, "\x00\r\n") {
			return "", fmt.Errorf("%s: at most 500 characters, one line", p.Name)
		}
	case "keys":
		if _, err := parseKeyList(v); err != nil {
			return "", err
		}
	case "col":
		if _, err := sqlColumn(v); err != nil {
			return "", err
		}
	case "path":
		if v == "" || !blobPathRe.MatchString(v) {
			return "", fmt.Errorf("%s=%q: use letters, digits and . _ - / ~", p.Name, shorten(v, 40))
		}
	case "idnum":
		if !numIDRe.MatchString(v) {
			return "", fmt.Errorf("%s=%q is not a number", p.Name, shorten(v, 20))
		}
	case "int":
		if n, err := strconv.Atoi(v); err != nil || n < 1 || n > 1000 {
			return "", fmt.Errorf("%s=%q is not a number from 1 to 1000", p.Name, shorten(v, 20))
		}
	case "token":
		if !confirmTokenRe.MatchString(v) {
			return "", fmt.Errorf("%s=%q is not a confirmation token (8 hex digits, from the preview)", p.Name, shorten(v, 20))
		}
	case "id":
		if !runIDRe.MatchString(v) {
			return "", fmt.Errorf("%s=%q is not a run id (a GUID or a #short id)", p.Name, shorten(v, 40))
		}
	}
	return v, nil
}

// Recipe runs one built-in recipe.
func (s *Service) Recipe(ctx context.Context, arg string) ([]byte, error) {
	t0 := time.Now()
	ent := auditEntry{Op: "recipe", Family: "az", ArgsSHA: argSHA(ctx, arg)}
	rep, err := s.recipe(ctx, arg, &ent, t0)
	ent.MS = time.Since(t0).Milliseconds()
	if err != nil {
		ent.Err = shorten(err.Error(), 200)
	}
	s.audit.write(ent)
	return rep, err
}

func (s *Service) recipe(ctx context.Context, arg string, ent *auditEntry, t0 time.Time) ([]byte, error) {
	var req shellreq.RecipeReq
	if err := strictDecode(arg, &req); err != nil {
		return nil, fmt.Errorf("recipe request: %w", err)
	}
	r := findRecipe(req.Name)
	if r == nil {
		return nil, unknownRecipe(req.Name)
	}
	ent.Verb = r.Name
	if s.cfg.Audit == "full" {
		ent.Args = req.Args
	}
	if strings.HasPrefix(r.Name, "adf.") && !s.cfg.Has("az") {
		return nil, errors.New("the adf recipes need the az family: start the helper with -shell az")
	}
	if strings.HasPrefix(r.Name, "sql.") && !s.cfg.Has("sql") {
		return nil, errors.New("the sql recipes need the sql family: start the helper with -shell sql")
	}
	if strings.HasPrefix(r.Name, "blob.") && !s.cfg.Has("az") {
		return nil, errors.New("the blob recipes need the az family: start the helper with -shell az")
	}
	if strings.HasPrefix(r.Name, "map.") && !s.cfg.Has("az") {
		return nil, errors.New("the map recipes need the az family: start the helper with -shell az")
	}
	if r.Name == "map.sql" && !s.cfg.Has("sql") {
		return nil, errors.New("map.sql needs the sql family too: start the helper with -shell az,sql")
	}
	if r.Write {
		if !s.cfg.ADFWrite {
			return nil, errors.New(r.Name + " is a write action and is off: start the helper with -shell-adf-write")
		}
		if s.cfg.NoRest {
			return nil, errors.New(r.Name + " needs the REST path (-shell-adf-rest) and az to be logged in with a role that may write")
		}
	}
	p, err := bindRecipe(r, req.Args)
	if err != nil {
		return nil, err
	}
	c := &recipeCall{s: s, ent: ent, p: p, now: s.clock()}
	for _, need := range r.Needs {
		v := p[need]
		if v == "" {
			v, _ = s.ctx.Get(need)
		}
		if v == "" {
			return nil, fmt.Errorf("%s needs %s: give %s=<name> or set it once with: goui remote ctx set %s=<name>", r.Name, need, need, need)
		}
		if need == "rg" {
			c.rg = v
		} else {
			c.df = v
		}
	}
	if id, ok := p["id"]; ok && strings.HasPrefix(id, "#") {
		full, err := s.ctx.expandID(id)
		if err != nil {
			return nil, err
		}
		c.p["id"] = full
	}
	t, err := r.run(ctx, c)
	if err != nil {
		return nil, err
	}
	same := 0
	if req.Changed {
		t, same = s.changed.diff(recipeSig(r.Name, req.Args, c.rg, c.df), t)
	}
	if req.To != "" {
		if r.Write || req.Changed {
			return nil, errors.New(r.Name + ": to=disk does not apply to a write action or to -changed")
		}
		return s.exportTable(ctx, t, "recipe", r.Name, req.Opts, s.diskRedact(strings.HasPrefix(r.Name, "sql.") && s.cfg.Redact), ent, t0)
	}
	cfg := s.shape(req.Opts, strings.HasPrefix(r.Name, "sql.") && s.cfg.Redact)
	out, err := buildTableReply(t, cfg)
	if err != nil {
		return nil, err
	}
	out.Same = same
	out.More = out.More || c.more
	out.MS = time.Since(t0).Milliseconds()
	ent.Rows = out.N
	s.ctx.save()
	b, err := marshalNoEscape(out)
	ent.Bytes = len(b)
	return b, err
}

// ---- reading az JSON ----

// colSpec says where a column comes from. paths are tried in order; fn turns the
// value into a cell: "" as is, "count" the length of a list, "keys" the names of
// an object, "type" the last part of a dotted type name.
type colSpec struct {
	Name  string
	Paths []string
	Fn    string
}

func getPath(v any, path string) any {
	for _, part := range strings.Split(path, ".") {
		o, ok := v.(*obj)
		if !ok || o == nil {
			return nil
		}
		v = o.vals[part]
	}
	return v
}

func (cs colSpec) cell(o *obj) any {
	var v any
	for _, p := range cs.Paths {
		if v = getPath(o, p); v != nil {
			break
		}
	}
	if v == nil {
		return nil
	}
	switch cs.Fn {
	case "count":
		if a, ok := v.([]any); ok {
			return int64(len(a))
		}
		return nil
	case "keys":
		if m, ok := v.(*obj); ok {
			return strings.Join(m.keys, ",")
		}
		return nil
	case "type":
		if s, ok := v.(string); ok {
			if i := strings.LastIndexAny(s, "./"); i >= 0 {
				s = s[i+1:]
			}
			return s
		}
	}
	return cellOf(v)
}

// azRows decodes az output into row objects, and the continuation token if any.
func azRows(data []byte) (rows []*obj, token string, err error) {
	v, err := decodeOrdered(data)
	if err != nil {
		return nil, "", fmt.Errorf("the output is not JSON: %v", err)
	}
	if o, ok := v.(*obj); ok {
		if arr, ok := o.vals["value"].([]any); ok {
			if t, ok := o.vals["continuationToken"].(string); ok {
				token = t
			}
			v = arr
		} else {
			return []*obj{o}, "", nil
		}
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, "", errors.New("az printed something other than a list or an object")
	}
	for _, e := range arr {
		if o, ok := e.(*obj); ok {
			rows = append(rows, o)
		}
	}
	return rows, token, nil
}

func tableOf(rows []*obj, cols []colSpec) *Table {
	t := &Table{Cols: make([]string, len(cols)), Rows: make([][]any, 0, len(rows))}
	for i, c := range cols {
		t.Cols[i] = c.Name
	}
	for _, o := range rows {
		row := make([]any, len(cols))
		for i, c := range cols {
			row[i] = c.cell(o)
		}
		t.Rows = append(t.Rows, row)
	}
	return t
}

// sortTable orders rows by a column; a leading "-" means newest/largest first.
// Times are ISO text and sort as text; missing values go last.
func sortTable(t *Table, spec string) {
	desc := strings.HasPrefix(spec, "-")
	col := -1
	for i, c := range t.Cols {
		if c == strings.TrimPrefix(spec, "-") {
			col = i
		}
	}
	if col < 0 {
		return
	}
	key := func(row []any) (string, bool) {
		if s, ok := row[col].(string); ok {
			return s, true
		}
		if row[col] == nil {
			return "", false
		}
		return fmt.Sprint(row[col]), true
	}
	sort.SliceStable(t.Rows, func(i, j int) bool {
		a, aok := key(t.Rows[i])
		b, bok := key(t.Rows[j])
		if aok != bok {
			return aok
		}
		if desc {
			return a > b
		}
		return a < b
	})
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func num(v any) float64 {
	switch x := v.(type) {
	case interface{ Float64() (float64, error) }:
		f, _ := x.Float64()
		return f
	}
	return 0
}

func seconds(v any) any {
	if v == nil {
		return nil
	}
	return int64(math.Round(num(v) / 1000))
}

// ---- the recipes ----

func adfList(cmd []string, rest string, cols []colSpec) func(context.Context, *recipeCall) (*Table, error) {
	return func(ctx context.Context, c *recipeCall) (*Table, error) {
		data, err := c.call(ctx, armReq{Method: "GET", Path: c.fpath() + rest},
			append(append([]string(nil), cmd...), c.factoryArgs()...)...)
		if err != nil {
			return nil, err
		}
		rows, _, err := azRows(data)
		if err != nil {
			return nil, err
		}
		t := tableOf(rows, cols)
		sortTable(t, "name")
		return t, nil
	}
}

func adfFactories(ctx context.Context, c *recipeCall) (*Table, error) {
	args := []string{"datafactory", "list"}
	path := "/subscriptions/{sub}/providers/Microsoft.DataFactory/factories"
	if rg := c.p["rg"]; rg != "" {
		args = append(args, "-g", rg)
		path = "/subscriptions/{sub}/resourceGroups/" + url.PathEscape(rg) + "/providers/Microsoft.DataFactory/factories"
	}
	data, err := c.call(ctx, armReq{Method: "GET", Path: path}, args...)
	if err != nil {
		return nil, err
	}
	rows, _, err := azRows(data)
	if err != nil {
		return nil, err
	}
	t := tableOf(rows, []colSpec{
		{"name", []string{"name"}, ""}, {"rg", []string{"resourceGroup"}, ""}, {"location", []string{"location"}, ""},
	})
	sortTable(t, "name")
	return t, nil
}

func adfPipeline(ctx context.Context, c *recipeCall) (*Table, error) {
	def, err := c.showPipeline(ctx, c.p["name"])
	if err != nil {
		return nil, err
	}
	acts, _ := firstPath(def, "activities", "properties.activities").([]any)
	t := &Table{Cols: []string{"activity", "type", "after", "uses", "package"}, Rows: [][]any{}}
	for _, a := range acts {
		o, ok := a.(*obj)
		if !ok {
			continue
		}
		var after []string
		if deps, ok := o.vals["dependsOn"].([]any); ok {
			for _, d := range deps {
				if do, ok := d.(*obj); ok {
					after = append(after, str(do.vals["activity"]))
				}
			}
		}
		t.Rows = append(t.Rows, []any{
			str(o.vals["name"]), str(o.vals["type"]), strings.Join(after, ","), activityRefs(o), ssisDefinitionPackage(o),
		})
	}
	return t, nil
}

func firstPath(o *obj, paths ...string) any {
	for _, p := range paths {
		if v := getPath(o, p); v != nil {
			return v
		}
	}
	return nil
}

// activityRefs lists the datasets, linked services and pipelines an activity
// refers to (one level, by reference name).
func activityRefs(a *obj) string {
	var refs []string
	seen := map[string]bool{}
	var walk func(v any, depth int)
	walk = func(v any, depth int) {
		if depth > 6 {
			return
		}
		switch x := v.(type) {
		case *obj:
			if n := str(x.vals["referenceName"]); n != "" && !seen[n] {
				seen[n] = true
				refs = append(refs, n)
			}
			for _, k := range x.keys {
				if k != "dependsOn" && k != "userProperties" {
					walk(x.vals[k], depth+1)
				}
			}
		case []any:
			for _, e := range x {
				walk(e, depth+1)
			}
		}
	}
	for _, k := range []string{"inputs", "outputs", "linkedServiceName", "typeProperties"} {
		walk(a.vals[k], 0)
	}
	return strings.Join(refs, ",")
}

// runFilter is one "operand equals value" condition of a run query.
type runFilter struct{ Operand, Value string }

// runs returns the pipeline runs updated in the window, following continuation
// tokens up to maxRecipePages pages.
func (c *recipeCall) runs(ctx context.Context, filters ...runFilter) ([]*obj, bool, error) {
	from, to := c.since()
	azBase := append([]string{"datafactory", "pipeline-run", "query-by-factory"}, c.factoryArgs()...)
	azBase = append(azBase, "--last-updated-after", from, "--last-updated-before", to)
	restFilters := []map[string]any{}
	for _, f := range filters {
		azBase = append(azBase, "--filters", "operand="+f.Operand, "operator=Equals", "values="+f.Value)
		restFilters = append(restFilters, map[string]any{"operand": f.Operand, "operator": "Equals", "values": []string{f.Value}})
	}
	var all []*obj
	token := ""
	for page := 0; page < maxRecipePages; page++ {
		args := azBase
		body := map[string]any{"lastUpdatedAfter": from, "lastUpdatedBefore": to, "filters": restFilters}
		if token != "" {
			args = append(append([]string(nil), azBase...), "--continuation-token", token)
			body["continuationToken"] = token
		}
		data, err := c.call(ctx, armReq{Method: "POST", Path: c.fpath() + "/queryPipelineRuns", Body: body}, args...)
		if err != nil {
			if page > 0 {
				return all, true, nil // keep what the earlier pages gave
			}
			return nil, false, err
		}
		rows, next, err := azRows(data)
		if err != nil {
			return nil, false, err
		}
		all = append(all, rows...)
		if next == "" || len(rows) == 0 {
			return all, false, nil
		}
		if len(all) >= maxRecipeRows {
			return all[:maxRecipeRows], true, nil
		}
		token = next
	}
	return all, true, nil
}

var runCols = []colSpec{
	{"pipeline", []string{"pipelineName"}, ""},
	{"status", []string{"status"}, ""},
	{"start", []string{"runStart"}, ""},
	{"s", []string{"durationInMs"}, "s"},
	{"run", []string{"runId"}, ""},
	{"msg", []string{"message"}, ""},
}

func tableOfRuns(rows []*obj) *Table {
	t := tableOf(rows, runCols)
	for _, r := range t.Rows {
		r[3] = seconds(r[3])
	}
	return t
}

func adfRuns(ctx context.Context, c *recipeCall) (*Table, error) {
	var filters []runFilter
	if s := c.p["status"]; s != "" {
		filters = append(filters, runFilter{"Status", s})
	}
	if p := c.p["pipeline"]; p != "" {
		filters = append(filters, runFilter{"PipelineName", p})
	}
	rows, _, err := c.runs(ctx, filters...)
	if err != nil {
		return nil, err
	}
	t := tableOfRuns(rows)
	sortTable(t, "-start")
	return t, nil
}

func adfRun(ctx context.Context, c *recipeCall) (*Table, error) {
	o, err := c.showRun(ctx)
	if err != nil {
		return nil, err
	}
	t := &Table{Cols: []string{"key", "value"}, Rows: [][]any{}}
	add := func(k string, v any) {
		if v != nil && v != "" {
			t.Rows = append(t.Rows, []any{k, v})
		}
	}
	add("pipeline", getPath(o, "pipelineName"))
	add("status", getPath(o, "status"))
	add("start", getPath(o, "runStart"))
	add("end", getPath(o, "runEnd"))
	add("s", seconds(getPath(o, "durationInMs")))
	add("by", getPath(o, "invokedBy.name"))
	add("msg", getPath(o, "message"))
	if p := getPath(o, "parameters"); p != nil {
		add("params", cellOf(p))
	}
	return t, nil
}

func (c *recipeCall) showRun(ctx context.Context) (*obj, error) {
	return c.showRunID(ctx, c.p["id"])
}

func (c *recipeCall) showRunID(ctx context.Context, id string) (*obj, error) {
	data, err := c.call(ctx, armReq{Method: "GET", Path: c.fpath() + "/pipelineruns/" + url.PathEscape(id)},
		append([]string{"datafactory", "pipeline-run", "show", "--run-id", id}, c.factoryArgs()...)...)
	if err != nil {
		return nil, err
	}
	rows, _, err := azRows(data)
	if err != nil || len(rows) == 0 {
		return nil, errors.New("no such pipeline run")
	}
	return rows[0], nil
}

// adfActs shows the activity runs of one pipeline run. The service wants a time
// window, so the run is read first and the window is its start and end, an hour
// either side.
func adfActs(ctx context.Context, c *recipeCall) (*Table, error) {
	run, err := c.showRun(ctx)
	if err != nil {
		return nil, err
	}
	const layout = "2006-01-02T15:04:05Z"
	start, end := c.now.Add(-24*time.Hour), c.now
	if tm, ok := parseAzTime(str(getPath(run, "runStart"))); ok {
		start = tm
	}
	if tm, ok := parseAzTime(str(getPath(run, "runEnd"))); ok {
		end = tm
	} else if start.After(end) {
		end = start
	}
	after, before := start.Add(-time.Hour).UTC().Format(layout), end.Add(time.Hour).UTC().Format(layout)
	data, err := c.call(ctx, armReq{Method: "POST", Path: c.fpath() + "/pipelineruns/" + url.PathEscape(c.p["id"]) + "/queryActivityruns",
		Body: map[string]any{"lastUpdatedAfter": after, "lastUpdatedBefore": before}},
		append([]string{"datafactory", "activity-run", "query-by-pipeline-run", "--run-id", c.p["id"]},
			append(c.factoryArgs(), "--last-updated-after", after, "--last-updated-before", before)...)...)
	if err != nil {
		return nil, err
	}
	rows, _, err := azRows(data)
	if err != nil {
		return nil, err
	}
	t := tableOf(rows, []colSpec{
		{"activity", []string{"activityName"}, ""},
		{"type", []string{"activityType"}, "type"},
		{"status", []string{"status"}, ""},
		{"start", []string{"activityRunStart"}, ""},
		{"s", []string{"durationInMs"}, "s"},
		{"err", []string{"error.message"}, ""},
	})
	for _, r := range t.Rows {
		r[4] = seconds(r[4])
	}
	if want := c.p["status"]; want != "" {
		kept := t.Rows[:0]
		for _, r := range t.Rows {
			if str(r[2]) == want {
				kept = append(kept, r)
			}
		}
		t.Rows = kept
	}
	sortTable(t, "start")
	return t, nil
}

func parseAzTime(s string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999-07:00", "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func adfTriggerRuns(ctx context.Context, c *recipeCall) (*Table, error) {
	from, to := c.since()
	data, err := c.call(ctx, armReq{Method: "POST", Path: c.fpath() + "/queryTriggerRuns",
		Body: map[string]any{"lastUpdatedAfter": from, "lastUpdatedBefore": to}},
		append([]string{"datafactory", "trigger-run", "query-by-factory"},
			append(c.factoryArgs(), "--last-updated-after", from, "--last-updated-before", to)...)...)
	if err != nil {
		return nil, err
	}
	rows, _, err := azRows(data)
	if err != nil {
		return nil, err
	}
	t := tableOf(rows, []colSpec{
		{"trigger", []string{"triggerName"}, ""},
		{"status", []string{"status"}, ""},
		{"time", []string{"triggerRunTimestamp"}, ""},
		{"run", []string{"triggerRunId"}, ""},
		{"pipelines", []string{"triggeredPipelines"}, "keys"},
	})
	sortTable(t, "-time")
	return t, nil
}

// adfHealth groups the runs of the window by pipeline.
func adfHealth(ctx context.Context, c *recipeCall) (*Table, error) {
	rows, more, err := c.runs(ctx)
	if err != nil {
		return nil, err
	}
	type agg struct {
		ok, failed, running int64
		lastFail, lastMsg   string
	}
	by := map[string]*agg{}
	for _, o := range rows {
		name := str(o.vals["pipelineName"])
		a := by[name]
		if a == nil {
			a = &agg{}
			by[name] = a
		}
		switch str(o.vals["status"]) {
		case "Succeeded":
			a.ok++
		case "Failed":
			a.failed++
			if st := str(o.vals["runStart"]); st >= a.lastFail {
				a.lastFail, a.lastMsg = st, str(o.vals["message"])
			}
		case "InProgress", "Queued":
			a.running++
		}
	}
	t := &Table{Cols: []string{"pipeline", "ok", "failed", "running", "last_fail", "last_msg"}, Rows: [][]any{}}
	for name, a := range by {
		var lf, lm any
		if a.failed > 0 {
			lf, lm = a.lastFail, a.lastMsg
		}
		t.Rows = append(t.Rows, []any{name, a.ok, a.failed, a.running, lf, lm})
	}
	sort.SliceStable(t.Rows, func(i, j int) bool {
		fi, fj := t.Rows[i][2].(int64), t.Rows[j][2].(int64)
		if fi != fj {
			return fi > fj
		}
		return str(t.Rows[i][0]) < str(t.Rows[j][0])
	})
	if more {
		// Counts are a lower bound; say so with a last row the reader cannot miss.
		t.Rows = append(t.Rows, []any{"(more runs than were read)", nil, nil, nil, nil, nil})
	}
	return t, nil
}

// ---- SQL recipes ----
//
// Each builds fixed SQL from a template; identifiers are validated and bracketed,
// everything else is a bound parameter. The SQL passes the guard like any query.

func sqlHostParams() []recipeParam {
	return []recipeParam{{Name: "host", Kind: "alias"}, {Name: "db", Kind: "dbname"}}
}

func sqlHosts(ctx context.Context, c *recipeCall) (*Table, error) {
	t := &Table{Cols: []string{"alias", "db", "auth"}, Rows: [][]any{}}
	for _, a := range c.s.sqlAliases() {
		h := c.s.cfg.SQLHosts[a]
		t.Rows = append(t.Rows, []any{a, h.Database, h.Auth})
	}
	return t, nil
}

func sqlRecipe(query string, params func(c *recipeCall) []string) func(context.Context, *recipeCall) (*Table, error) {
	return func(ctx context.Context, c *recipeCall) (*Table, error) {
		var ps []string
		if params != nil {
			ps = params(c)
		}
		return c.sql(ctx, query, ps)
	}
}

func (c *recipeCall) sql(ctx context.Context, query string, params []string) (*Table, error) {
	t, more, err := c.s.sqlTable(ctx, shellreq.SQLReq{Host: c.p["host"], DB: c.p["db"], Query: query, Params: params}, c.ent)
	c.more = c.more || more
	return t, err
}

// sqlIdent turns "schema.table" (or "table", or "db.schema.table") into the
// bracketed form, with "]" doubled, and returns the parts too.
func sqlIdent(v string) (string, error) {
	parts := strings.Split(v, ".")
	if len(parts) > 3 {
		return "", fmt.Errorf("%q: at most database.schema.table", shorten(v, 40))
	}
	for i, p := range parts {
		if !sqlIdentRe.MatchString(p) {
			return "", fmt.Errorf("%q is not a plain table name (letters, digits, _ $ # @ - and spaces)", shorten(v, 40))
		}
		parts[i] = "[" + strings.ReplaceAll(p, "]", "]]") + "]"
	}
	return strings.Join(parts, "."), nil
}

var sqlIdentRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_ $#@\-]{0,127}$`)

// schemaTable splits "t" or "s.t" for catalog views, defaulting the schema to dbo.
func schemaTable(v string) (schema, table string) {
	parts := strings.Split(v, ".")
	if len(parts) >= 2 {
		return parts[len(parts)-2], parts[len(parts)-1]
	}
	return "dbo", parts[0]
}

func sqlTables(ctx context.Context, c *recipeCall) (*Table, error) {
	like := "%"
	if l := c.p["like"]; l != "" {
		like = "%" + l + "%"
	}
	return c.sql(ctx, "SELECT TABLE_SCHEMA AS s, TABLE_NAME AS t, TABLE_TYPE AS k FROM INFORMATION_SCHEMA.TABLES WHERE TABLE_NAME LIKE @p1 ORDER BY 1, 2", []string{like})
}

func sqlCols(ctx context.Context, c *recipeCall) (*Table, error) {
	schema, table := schemaTable(c.p["table"])
	return c.sql(ctx, "SELECT COLUMN_NAME AS name, DATA_TYPE + CASE WHEN CHARACTER_MAXIMUM_LENGTH IS NULL THEN '' WHEN CHARACTER_MAXIMUM_LENGTH = -1 THEN '(max)' "+
		"ELSE '(' + CAST(CHARACTER_MAXIMUM_LENGTH AS varchar(10)) + ')' END AS type, IS_NULLABLE AS nullable, ORDINAL_POSITION AS pos "+
		"FROM INFORMATION_SCHEMA.COLUMNS WHERE TABLE_SCHEMA = @p1 AND TABLE_NAME = @p2 ORDER BY ORDINAL_POSITION", []string{schema, table})
}

func sqlCount(ctx context.Context, c *recipeCall) (*Table, error) {
	schema, table := schemaTable(c.p["table"])
	return c.sql(ctx, "SELECT SUM(p.rows) AS approx_rows FROM sys.partitions p JOIN sys.tables t ON t.object_id = p.object_id "+
		"JOIN sys.schemas s ON s.schema_id = t.schema_id WHERE p.index_id IN (0, 1) AND s.name = @p1 AND t.name = @p2", []string{schema, table})
}

func sqlTop(ctx context.Context, c *recipeCall) (*Table, error) {
	ident, err := sqlIdent(c.p["table"])
	if err != nil {
		return nil, err
	}
	n, _ := strconv.Atoi(c.p["n"])
	return c.sql(ctx, fmt.Sprintf("SELECT TOP (%d) * FROM %s", n, ident), nil)
}
