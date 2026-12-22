package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"goui/internal/jobs"
)

// The shell tools run goui's own "remote az|adf|sql|ps|job|ctx" commands with -json,
// so the link, the hub, the host-side checks and the helper's allowlists are exactly
// the command line's. They return the helper's columnar reply as it is
// ({"cols":[...],"rows":[[...]],"n":N,"more":true,"job":7}): the fewest tokens, and
// the model can see from "more" and "job" that it should filter or page instead of
// asking for everything.

// runRemoteShell runs `goui remote <sub> -json <flags> -- <positional...>`.
func runRemoteShell(sub string, flags, positional []string, secs int) (any, error) {
	return runRemoteShellStream(sub, flags, positional, secs, nil)
}

// runRemoteShellStream is runRemoteShell with stdin: when in is non-nil the
// child's stdin is fed from it and closed at the end, so `goui remote` can
// forward the lines to the running command.
func runRemoteShellStream(sub string, flags, positional []string, secs int, in <-chan jobs.Input) (any, error) {
	secs = max(10, min(secs, 1800))
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	argv := []string{"remote", sub, "-json", "-stats=false", "-timeout", fmt.Sprintf("%ds", secs)}
	argv = append(argv, flags...)
	argv = append(argv, "--")
	argv = append(argv, positional...)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(secs+30)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, argv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	var runErr error
	if in == nil {
		runErr = cmd.Run()
	} else {
		stdin, perr := cmd.StdinPipe()
		if perr != nil {
			return nil, perr
		}
		if serr := cmd.Start(); serr != nil {
			return nil, serr
		}
		go func() {
			defer stdin.Close()
			for v := range in {
				if _, werr := io.WriteString(stdin, v.Data+"\n"); werr != nil {
					return
				}
			}
		}()
		runErr = cmd.Wait()
	}
	out := bytes.TrimSpace(stdout.Bytes())
	if runErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if i := strings.LastIndexByte(msg, '\n'); i >= 0 {
			msg = msg[i+1:]
		}
		return nil, fmt.Errorf("remote %s: %s", sub, msg)
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	if dec.Decode(&v) != nil {
		if len(out) > 64<<10 {
			out = append(out[:64<<10], "\n[truncated]"...)
		}
		return map[string]any{"output": string(out)}, nil
	}
	return v, nil
}

// shellOptionProps are the reply options every query tool accepts.
func shellOptionProps(p map[string]any) map[string]any {
	p["max_rows"] = desc(pInt, "Rows to return (default 200 within a 6 KB budget). Prefer cols, a query or job filters to a bigger number: every byte crosses a slow screen link.")
	p["max_bytes"] = desc(pInt, "Size budget of the reply in bytes (default 6144, at most 262144).")
	p["cols"] = map[string]any{"type": "array", "items": pStr, "description": "Only these columns, in this order (saves bytes)."}
	p["cell"] = desc(pInt, "Longest text cell in characters (default 160).")
	p["wait"] = desc(pInt, "Seconds to wait before the call goes on as a background job (default 15, at most 100). A reply with job and state means it is still running: fetch it with goui_remote_job action=get, wait=90.")
	p["timeout_seconds"] = desc(pNum, "Total time to wait for the helper (default 150, at most 1800).")
	return p
}

// shellOptionFlags turns the option arguments into command line flags.
func shellOptionFlags(a args) []string {
	var f []string
	for _, o := range []struct{ arg, flag string }{{"max_rows", "-max-rows"}, {"max_bytes", "-max-bytes"}, {"cell", "-cell"}, {"wait", "-wait"}} {
		if n := int(a.num(o.arg, 0)); n > 0 {
			f = append(f, o.flag, strconv.Itoa(n))
		}
	}
	if cols := a.strs("cols"); len(cols) > 0 {
		f = append(f, "-cols", strings.Join(cols, ","))
	}
	return f
}

func shellSecs(a args) int { return int(a.num("timeout_seconds", 150)) }

// psCall builds the flags of a goui_remote_ps call.
func psCall(a args, stream bool) ([]string, error) {
	s := a.str("script")
	if strings.TrimSpace(s) == "" {
		return nil, fmt.Errorf("script: give the PowerShell script")
	}
	fl := shellOptionFlags(a)
	if stream {
		fl = append(fl, "-stream")
	}
	if as := a.str("as"); as != "" {
		fl = append(fl, "-as", as)
	}
	if m, ok := a["params"].(map[string]any); ok {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if v, ok := m[k].(string); ok {
				fl = append(fl, "-p", k+"="+v)
			}
		}
	}
	return append(fl, "-c", s), nil
}

// cmdCall builds the flags of a goui_remote_cmd call.
func cmdCall(a args) ([]string, error) {
	c := strings.TrimSpace(a.str("command"))
	if c == "" {
		return nil, fmt.Errorf("command: give the cmd.exe command line")
	}
	if strings.ContainsAny(c, "\x00\r\n") {
		return nil, fmt.Errorf("command: one line only (no line breaks); join commands with &")
	}
	return append(shellOptionFlags(a), "-c", c), nil
}

func remoteShellTools() []tool {
	return []tool{
		{
			Name: "goui_remote_adf",
			Description: "Explore Azure Data Factory in the remote session through the goui helper, with a ready-made read-only recipe (the helper needs -shell az, and the remote's az logged in). " +
				"Recipes: factories, pipelines, pipeline <name>, runs [since=24h] [status=Failed] [pipeline=<name>], run <id>, acts <run id> [status=], why <run id> (the failure chain to the root), copy <run id> [activity], deps <pipeline> [run id] (why a check stopped it), failures [since=] (top-level failures with roots and recovered), triggers, trigger-runs [since=], linked, datasets, ir, health [since=]. " +
				"Set the factory once with goui_remote_ctx (rg, df) or pass rg=/df= in args. Run ids come back as short ids like #a1b2c3d4 that you can pass back. " +
				"Prefer adf health, then runs status=Failed, then acts <id> to find a failure. " +
				"WRITES (only if the helper was started with -shell-adf-write): rerun <run id> [from=failure|start] and cancel <run id> [recursive=true|false]. They take two calls: the first only returns a PREVIEW and a confirm token and changes nothing; " +
				"show that preview to the user and repeat the call with confirm=<token> ONLY after the user has explicitly approved it in this conversation. Never confirm on your own. Replies are tables; if \"more\" is true use cols, a smaller since, or goui_remote_job get with where/sort.",
			InputSchema: schema(shellQueryProps(map[string]any{
				"recipe": desc(pStr, "Recipe name, e.g. \"runs\" or \"adf.runs\"."),
				"args":   map[string]any{"type": "array", "items": pStr, "description": `Recipe arguments, e.g. ["since=24h","status=Failed"] or ["#a1b2c3d4"].`},
			}), "recipe"),
			run: func(a args) (any, error) {
				r := a.str("recipe")
				if r == "" {
					return nil, fmt.Errorf("recipe: give a recipe name, e.g. \"runs\"")
				}
				return runRemoteShell("adf", shellQueryFlags(a), append([]string{r}, a.strs("args")...), shellSecs(a))
			},
		},
		{
			Name: "goui_remote_dbx",
			Description: "Read Databricks in the remote session through the goui helper's Databricks CLI recipes (the helper needs a workspace: GOUI_DBX_<ALIAS>_PROFILE set on the remote, and a person logged in there with `databricks auth login`). " +
				"Read-only: only jobs, clusters, workspace export, current-user and api get run; auth, secrets, tokens and every write are refused. The helper injects the login profile; never ask for or pass a token. " +
				"Recipes: run <run id> [ws=alias] (failed task, error, trace tail), runs [since=24h] [state=FAILED] [ws=], jobs [ws=], job <job id> [ws=], status [ws=] (ok or needs-login), health [since=24h] [ws=]. " +
				"If the answer says the profile needs a login on the remote, tell the user to run `databricks auth login --profile <name>` in the remote session; do not retry.",
			InputSchema: schema(shellQueryProps(map[string]any{
				"recipe": desc(pStr, `Recipe name, e.g. "run" or "dbx.run".`),
				"args":   map[string]any{"type": "array", "items": pStr, "description": `Recipe arguments, e.g. ["555"] or ["since=24h","state=FAILED","ws=prod"].`},
			}), "recipe"),
			run: func(a args) (any, error) {
				r := a.str("recipe")
				if r == "" {
					return nil, fmt.Errorf("recipe: give a recipe name, e.g. \"run\"")
				}
				if !strings.Contains(r, ".") {
					r = "dbx." + r
				}
				return runRemoteShell("dbx", shellQueryFlags(a), append([]string{r}, a.strs("args")...), shellSecs(a))
			},
		},
		{
			Name: "goui_remote_blob",
			Description: "Read blob metadata in the remote session through the goui helper's blob recipes (needs -shell az with az logged in, and the storage allowlist set on the remote: GOUI_BLOB_ALLOW). It never reads blob contents. " +
				"Recipes: show <account/container/path> (size, times, lease state, type), leased <account/container> [prefix] (blobs whose lease is locked), ls <account/container> [prefix] [since=24h] (recent files). " +
				"Only the accounts, containers and prefixes the remote's operator allowed can be named; anything else is refused.",
			InputSchema: schema(shellQueryProps(map[string]any{
				"recipe": desc(pStr, `Recipe name, e.g. "leased" or "blob.show".`),
				"args":   map[string]any{"type": "array", "items": pStr, "description": `Recipe arguments, e.g. ["myacct/raw/orders"] or ["myacct/raw","prefix=orders/2026"].`},
			}), "recipe"),
			run: func(a args) (any, error) {
				r := a.str("recipe")
				if r == "" {
					return nil, fmt.Errorf("recipe: give a recipe name, e.g. \"leased\"")
				}
				if !strings.Contains(r, ".") {
					r = "blob." + r
				}
				return runRemoteShell("blob", shellQueryFlags(a), append([]string{r}, a.strs("args")...), shellSecs(a))
			},
		},
		{
			Name: "goui_remote_az",
			Description: "Run one READ-ONLY Azure CLI command in the remote session through the goui helper (needs -shell az; the remote's az login is used). " +
				"Only an allowlist runs (account/group/resource list and show, datafactory list/show/query commands, storage account list...); writes, tokens, keys, login and secrets are refused. " +
				"Give the arguments after `az`, one per element; \"@rg\"/\"@df\" are context values (goui_remote_ctx). Use `query` (JMESPath) so az returns only what you need. Prefer goui_remote_adf for Data Factory.",
			InputSchema: schema(shellQueryProps(map[string]any{
				"args":  map[string]any{"type": "array", "items": pStr, "description": `az arguments, e.g. ["datafactory","pipeline","list","-g","@rg","--factory-name","@df"].`},
				"query": desc(pStr, "JMESPath query run by az, e.g. \"[].{name:name,state:properties.runtimeState}\"."),
			}), "args"),
			run: func(a args) (any, error) {
				av := a.strs("args")
				if len(av) == 0 {
					return nil, fmt.Errorf("args: give the az command, e.g. [\"account\",\"list\"]")
				}
				fl := shellQueryFlags(a)
				if q := a.str("query"); q != "" {
					fl = append(fl, "-query", q)
				}
				return runRemoteShell("az", fl, av, shellSecs(a))
			},
		},
		{
			Name: "goui_remote_sql",
			Description: "Run one read-only SQL SELECT (or a recipe) on a SQL Server the remote helper is configured for (needs -shell sql; servers are aliases set on the remote, the server name is never shown). " +
				"Only a single SELECT/WITH statement is accepted; writes are refused and the query runs read-only and rolled back. Bind values with params (@p1, @p2...), never paste them into the text. " +
				"Recipes: hosts, dbs, tables [like], cols <schema.table>, count <schema.table> (fast, approximate), top <schema.table> [n], pk <schema.table>, dups <schema.table> keys=a,b [where=], refs <schema.proc>, fresh <schema.table> <date column>, ssis.errors <execution id>, ssis.recent [package] [since=]. Start with a recipe to learn the schema, select only the columns you need, and add TOP/WHERE. " +
				"Card numbers and e-mail addresses in results are masked. Never ask for customer data you do not need.",
			InputSchema: schema(shellQueryProps(map[string]any{
				"query":   desc(pStr, "The SELECT statement."),
				"recipe":  desc(pStr, "Instead of query: hosts, dbs, tables, cols, count or top."),
				"args":    map[string]any{"type": "array", "items": pStr, "description": `Recipe arguments, e.g. ["sales.orders","5"].`},
				"params":  map[string]any{"type": "array", "items": pStr, "description": "Values bound as @p1, @p2... in order."},
				"host":    desc(pStr, "Server alias (default: the context value sql)."),
				"db":      desc(pStr, "Database (default: the context value db, else the alias's own)."),
				"timeout": desc(pInt, "Query timeout in seconds (default 60, at most 100)."),
			})),
			run: func(a args) (any, error) {
				fl := shellQueryFlags(a)
				if h := a.str("host"); h != "" {
					fl = append(fl, "-host", h)
				}
				if d := a.str("db"); d != "" {
					fl = append(fl, "-db", d)
				}
				if t := int(a.num("timeout", 0)); t > 0 {
					fl = append(fl, "-t", strconv.Itoa(t))
				}
				if rcp := a.str("recipe"); rcp != "" {
					return runRemoteShell("sql", fl, append([]string{rcp}, a.strs("args")...), shellSecs(a))
				}
				q := a.str("query")
				if strings.TrimSpace(q) == "" {
					return nil, fmt.Errorf("give query (a SELECT) or recipe")
				}
				for _, p := range a.strs("params") {
					fl = append(fl, "-p", p)
				}
				return runRemoteShell("sql", fl, []string{q}, shellSecs(a))
			},
		},
		{
			Name: "goui_remote_ps",
			Description: "Run a PowerShell script in the remote session through the goui helper. HIGH RISK: it only works when the person running the helper started it with -shell ps, it runs as their user, " +
				"and it is time-limited and audited. Do not use it for anything a recipe, goui_remote_az or goui_remote_sql can do. Read-only intent only; never print secrets, tokens or customer data. " +
				"Pass values in params and read them as $P.name (never paste them into the script). as=table or json returns columns and rows; text returns the formatted output.",
			InputSchema: schema(shellOptionProps(map[string]any{
				"script": desc(pStr, "PowerShell script."),
				"params": map[string]any{"type": "object", "additionalProperties": pStr, "description": "Name/value strings, read in the script as $P.name."},
				"as":     map[string]any{"type": "string", "enum": []string{"text", "table", "json"}, "description": "How output comes back (default text)."},
			}), "script"),
			run: func(a args) (any, error) {
				fl, err := psCall(a, false)
				if err != nil {
					return nil, err
				}
				return runRemoteShell("ps", fl, nil, shellSecs(a))
			},
			runInput: func(a args, in <-chan jobs.Input) (any, error) {
				fl, err := psCall(a, true)
				if err != nil {
					return nil, err
				}
				return runRemoteShellStream("ps", fl, nil, shellSecs(a), in)
			},
		},
		{
			Name: "goui_remote_cmd",
			Description: "Run one cmd.exe command line in the remote session through the goui helper, for a session where PowerShell is missing or blocked (e.g. \"ipconfig /all\", \"hostname\", \"whoami\"). HIGH RISK: it only works when the person running the helper started it with -shell cmd, it runs as their user, " +
				"and it is time-limited and audited. Use goui_remote_az, goui_remote_sql or goui_remote_ps first when they can do the job; use this only when they cannot. Read-only intent only: never run a command that changes, deletes or sends anything, and never print secrets, tokens or customer data. " +
				"One line only; join commands with &. The reply is the text the command printed (stderr after a [stderr] line).",
			InputSchema: schema(shellOptionProps(map[string]any{
				"command": desc(pStr, "The cmd.exe command line, one line."),
			}), "command"),
			run: func(a args) (any, error) {
				fl, err := cmdCall(a)
				if err != nil {
					return nil, err
				}
				return runRemoteShell("cmd", fl, nil, shellSecs(a))
			},
		},
		{
			Name: "goui_remote_job",
			Description: "Work with the helper's background jobs: a shell call that took longer than its wait, or whose result was cut (\"more\":true with a \"job\" id). " +
				"get returns the stored result WITHOUT running the call again, so use where, sort, cols, from and sum to read exactly what you need instead of asking for more rows. " +
				"where entries look like status=Failed, msg~timeout (contains), s>60, s<5, status!=Succeeded. sum adds a numeric column. With wait (up to 100) a get on a running job waits on the helper.",
			InputSchema: schema(shellOptionProps(map[string]any{
				"action": map[string]any{"type": "string", "enum": []string{"list", "status", "get", "cancel", "drop"}},
				"job":    desc(pInt, "Job number (default: the latest job)."),
				"where":  map[string]any{"type": "array", "items": pStr, "description": `Conditions, e.g. ["status=Failed","s>60"].`},
				"sort":   desc(pStr, "Column to order by; -column for descending."),
				"from":   desc(pInt, "Skip this many rows (or lines of a text result)."),
				"sum":    desc(pStr, "Add up this column."),
			}), "action"),
			run: func(a args) (any, error) {
				act := a.str("action")
				fl := shellOptionFlags(a)
				for _, w := range a.strs("where") {
					fl = append(fl, "-where", w)
				}
				if s := a.str("sort"); s != "" {
					fl = append(fl, "-sort", s)
				}
				if n := int(a.num("from", 0)); n > 0 {
					fl = append(fl, "-from", strconv.Itoa(n))
				}
				if s := a.str("sum"); s != "" {
					fl = append(fl, "-sum", s)
				}
				pos := []string{act}
				if id := int(a.num("job", 0)); id > 0 {
					pos = append(pos, strconv.Itoa(id))
				}
				return runRemoteShell("job", fl, pos, shellSecs(a))
			},
		},
		{
			Name: "goui_remote_ctx",
			Description: "Show or set the helper's saved context so later calls stay short: sub (Azure subscription), rg (resource group), df (data factory), sql (SQL server alias), db (database), tz, or any name of your own. " +
				"\"@rg\" in an az argument is replaced by the saved value. Set once, then call goui_remote_adf without repeating them. Values are names, never secrets.",
			InputSchema: schema(map[string]any{
				"action":          map[string]any{"type": "string", "enum": []string{"show", "set", "unset"}},
				"values":          map[string]any{"type": "object", "additionalProperties": pStr, "description": `For set: {"rg":"rg-data","df":"adf-prod"}.`},
				"keys":            map[string]any{"type": "array", "items": pStr, "description": "For unset: the keys to remove."},
				"timeout_seconds": desc(pNum, "Total time to wait (default 150)."),
			}, "action"),
			run: func(a args) (any, error) {
				act := a.str("action")
				pos := []string{act}
				switch act {
				case "set":
					m, _ := a["values"].(map[string]any)
					keys := make([]string, 0, len(m))
					for k := range m {
						keys = append(keys, k)
					}
					sort.Strings(keys)
					for _, k := range keys {
						if v, ok := m[k].(string); ok {
							pos = append(pos, k+"="+v)
						}
					}
				case "unset":
					pos = append(pos, a.strs("keys")...)
				}
				return runRemoteShell("ctx", nil, pos, shellSecs(a))
			},
		},
	}
}

// shellQueryProps adds the options that only make sense for a query that can be
// repeated (adf, az, sql); the job and ps tools do not take them.
func shellQueryProps(p map[string]any) map[string]any {
	p["changed"] = desc(pBool, "Repeat-call mode for watching: the helper sends only the rows that are new or different since the last identical call (the reply says \"same\" when nothing changed). Use it when you poll the same query.")
	p["to"] = map[string]any{"type": "string", "enum": []string{"disk"}, "description": "disk: send the WHOLE result (no row limit) over the redirected drive instead of the screen link, for results too big for a reply. The reply is one small row about the transfer; the data is not returned. Check it with goui_remote_disk action=status and get the file path with goui_disk_received. Needs the helper started with -disk."}
	p["fmt"] = map[string]any{"type": "string", "enum": []string{"csv", "jsonl"}, "description": "With to=disk: the file format (default csv)."}
	return shellOptionProps(p)
}

func shellQueryFlags(a args) []string {
	f := shellOptionFlags(a)
	if a.boolean("changed") {
		f = append(f, "-changed")
	}
	if a.str("to") != "" {
		f = append(f, "-to", a.str("to"))
		if v := a.str("fmt"); v != "" {
			f = append(f, "-fmt", v)
		}
	}
	return f
}
