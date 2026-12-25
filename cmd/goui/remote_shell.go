//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"goui/internal/rdpbridge"
	"goui/internal/shellreq"
	"goui/internal/shellx"
)

// goui remote az | ps | ctx | adf | sql | recipe | job: shell commands run by the helper in the remote
// session (the helper must have been started with -shell; see docs/shell.md).
//
//	goui remote ctx show | set rg=rg-data df=adf-prod | unset df
//	goui remote az [options] <az arguments>        e.g. datafactory pipeline list -g @rg --factory-name @df
//	goui remote adf runs since=24h status=Failed   (recipes: adf -list)
//	goui remote sql [-host rpt] "SELECT TOP 5 * FROM dbo.Txs"   |   sql tables orders   (read-only)
//	goui remote job list | get [id] -wait 90 -where status=Failed -sort -start | wait <id> | cancel [id] | drop [id]
//	goui remote ps [options] -c "<script>" | -f script.ps1 [-p name=value ...]
//
// Requests are kept as small as possible (the screen link is slow): "@rg" is a
// context value the helper holds, "#a1b2c3d4" a short id it handed out, and the
// reply is columns and rows with a size budget.

// shellCLI holds the options of az and ps.
type shellCLI struct {
	maxBytes string
	maxRows  int
	cols     string
	raw      bool
	fullIDs  bool
	cell     int
	changed  bool
	fmtName  string
	to       string // sql: "disk" sends the whole result over the disk path

	asJSON bool
	asCSV  bool
	out    string

	wait     int // seconds before the call becomes a job
	where    []string
	sort     string
	from     int
	sum      string
	host     string // sql: server alias
	db       string
	timeout  int    // sql: seconds
	query    string // az
	list     bool   // az: print the allowlist and stop
	script   string // ps
	file     string
	as       string
	params   []string
	diskRecv string // job wait: the host's receive area
	stream   bool   // ps: serve stdin lines to the script (ExecPSStream)
	diskDir  string // disk put: the share on this machine
	ns       string // disk put: the helper namespace folder
	install  string // disk put: goui or plugin:<name>

	// goui remote update
	check  bool          // only compare the helper's build with this goui's
	force  bool          // install even when the helper runs that build
	target string        // goui or plugin:<name>
	upWait time.Duration // how long the restarted helper may take to answer
}

// parseSize reads 6144, 6k, 6K, 1m.
func parseSize(s string) (int, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return 0, nil
	}
	mult := 1
	switch {
	case strings.HasSuffix(s, "k"):
		mult, s = 1<<10, strings.TrimSuffix(s, "k")
	case strings.HasSuffix(s, "m"):
		mult, s = 1<<20, strings.TrimSuffix(s, "m")
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("-max-bytes: %q is not a size (examples: 6144, 6k, 1m)", s)
	}
	return n * mult, nil
}

// optFmt is the export format that rides in the request options: only a call
// that sends its result to the disk carries one.
func (c shellCLI) optFmt() string {
	if c.to != "" {
		return c.fmtName
	}
	return ""
}

func (c shellCLI) opts() (shellreq.Opts, error) {
	n, err := parseSize(c.maxBytes)
	if err != nil {
		return shellreq.Opts{}, err
	}
	o := shellreq.Opts{MaxBytes: n, MaxRows: c.maxRows, Raw: c.raw, FullIDs: c.fullIDs, Cell: c.cell, As: c.as, Wait: c.wait, Changed: c.changed, To: c.to, Fmt: c.optFmt()}
	if o.To != "" && o.To != shellreq.ToDisk {
		return o, fmt.Errorf("-to: %q is not a destination (disk)", o.To)
	}
	if o.MaxRows < 0 || o.Cell < 0 || o.Wait < 0 || o.Wait > 100 {
		return o, errors.New("-max-rows and -cell cannot be negative, and -wait is 0..100 seconds")
	}
	if c.cols != "" {
		for _, col := range strings.Split(c.cols, ",") {
			if col = strings.TrimSpace(col); col != "" {
				o.Cols = append(o.Cols, col)
			}
		}
		if len(o.Cols) > shellreq.MaxCols {
			return o, fmt.Errorf("-cols: at most %d columns", shellreq.MaxCols)
		}
	}
	return o, nil
}

// marshalArg encodes a request without HTML escaping, so "<" and "&" are one byte.
func marshalArg(v any) (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// planShellCall builds the helper call for az, ps or ctx. It checks everything
// the host can check (the az allowlist, ctx values, sizes) so a refusal costs no
// link time; the helper checks again.
func planShellCall(sub string, args []string, c shellCLI) (remoteCall, error) {
	render := c.renderer()
	switch sub {
	case "ctx":
		req := shellreq.CtxReq{Op: shellreq.CtxShow}
		if len(args) > 0 {
			req.Op = args[0]
		}
		switch req.Op {
		case shellreq.CtxShow:
			if len(args) > 1 {
				return remoteCall{}, errors.New("usage: goui remote ctx show")
			}
		case shellreq.CtxSet:
			if len(args) < 2 {
				return remoteCall{}, errors.New("usage: goui remote ctx set <key>=<value> ...   (keys: sub rg df sql db tz, or any name of your own)")
			}
			req.KV = map[string]string{}
			for _, a := range args[1:] {
				k, v, ok := strings.Cut(a, "=")
				if !ok {
					return remoteCall{}, fmt.Errorf("ctx set: %q is not key=value", a)
				}
				req.KV[k] = v
			}
			if err := shellx.CheckCtxKV(req.KV); err != nil {
				return remoteCall{}, err
			}
		case shellreq.CtxUnset:
			if len(args) < 2 {
				return remoteCall{}, errors.New("usage: goui remote ctx unset <key> ...")
			}
			req.Keys = args[1:]
		default:
			return remoteCall{}, fmt.Errorf("ctx: unknown action %q (show, set, unset)", req.Op)
		}
		arg, err := marshalArg(req)
		return remoteCall{op: rdpbridge.ExecCtx, arg: arg, render: render}, err

	case "az":
		if len(args) == 0 {
			return remoteCall{}, errors.New("usage: goui remote az [options] <az arguments>   e.g. goui remote az datafactory pipeline list -g @rg --factory-name @df   (goui remote az -list shows what is allowed)")
		}
		opts, err := c.opts()
		if err != nil {
			return remoteCall{}, err
		}
		opts.As = "" // not an az option
		check := append([]string(nil), args...)
		if c.query != "" {
			check = append(check, "--query", c.query)
		}
		if err := shellx.CheckAz(check); err != nil {
			return remoteCall{}, err
		}
		arg, err := marshalArg(shellreq.AzReq{Args: args, Query: c.query, Opts: opts})
		return remoteCall{op: rdpbridge.ExecAz, arg: arg, render: render}, err

	case "adf", "dbx", "blob", "radar", "fix", "recipe":
		if len(args) == 0 {
			return remoteCall{}, errors.New("usage: goui remote adf|dbx <recipe> [name=value ...]   e.g. goui remote adf runs since=24h status=Failed   (goui remote adf -list shows the recipes)")
		}
		name := args[0]
		if !strings.Contains(name, ".") {
			if sub == "adf" {
				name = "adf." + name
			}
			if sub == "dbx" {
				name = "dbx." + name
			}
			if sub == "blob" {
				name = "blob." + name
			}
			if sub == "radar" {
				switch name {
				case "pause", "resume", "now":
					args = append([]string{name}, args[1:]...)
					name = "radar.control"
				default:
					name = "radar." + name
				}
			}
			if sub == "fix" {
				switch name {
				case "lease":
					name = "fix.lease"
				case "theobald-recover":
					name = "fix.theobald-recover"
				default:
					return remoteCall{}, errors.New("usage: goui remote fix lease <account/container/blob> | theobald-recover <run-id> [activity]")
				}
			}
		}
		if err := shellx.CheckRecipe(name, args[1:]); err != nil {
			return remoteCall{}, err
		}
		opts, err := c.opts()
		if err != nil {
			return remoteCall{}, err
		}
		opts.As = ""
		arg, err := marshalArg(shellreq.RecipeReq{Name: name, Args: args[1:], Opts: opts})
		return remoteCall{op: rdpbridge.ExecRecipe, arg: arg, render: render}, err

	case "disk":
		return planDiskCall(args, c)

	case "job":
		if len(args) > 0 && args[0] == "export" {
			return planDiskCall(args, c)
		}
		req := shellreq.JobReq{Op: shellreq.JobList}
		if len(args) > 0 {
			req.Op = args[0]
		}
		switch req.Op {
		case shellreq.JobList:
			if len(args) > 1 {
				return remoteCall{}, errors.New("usage: goui remote job list")
			}
		case shellreq.JobStatus, shellreq.JobGet, shellreq.JobCancel, shellreq.JobDrop:
			if len(args) > 2 {
				return remoteCall{}, fmt.Errorf("usage: goui remote job %s [id]   (no id: the latest job)", req.Op)
			}
			if len(args) == 2 {
				id, err := strconv.Atoi(strings.TrimPrefix(args[1], "#"))
				if err != nil || id < 1 || id > 65535 {
					return remoteCall{}, fmt.Errorf("job: %q is not a job number", args[1])
				}
				req.ID = id
			}
		default:
			return remoteCall{}, fmt.Errorf("job: unknown action %q (list, status, get, cancel, drop)", req.Op)
		}
		opts, err := c.opts()
		if err != nil {
			return remoteCall{}, err
		}
		opts.As = ""
		req.Opts, req.Where, req.Sort, req.From, req.Sum = opts, c.where, c.sort, c.from, c.sum
		if c.from < 0 {
			return remoteCall{}, errors.New("-from cannot be negative")
		}
		arg, err := marshalArg(req)
		return remoteCall{op: rdpbridge.ExecJob, arg: arg, render: render}, err

	case "sql":
		opts, err := c.opts()
		if err != nil {
			return remoteCall{}, err
		}
		opts.As = ""
		if len(args) > 0 && sqlRecipeNames[args[0]] {
			rargs := append([]string(nil), args[1:]...)
			if c.host != "" {
				rargs = append(rargs, "host="+c.host)
			}
			if c.db != "" {
				rargs = append(rargs, "db="+c.db)
			}
			name := args[0]
			if !strings.HasPrefix(name, "ssis.") {
				name = "sql." + name
			}
			if err := shellx.CheckRecipe(name, rargs); err != nil {
				return remoteCall{}, err
			}
			arg, err := marshalArg(shellreq.RecipeReq{Name: name, Args: rargs, Opts: opts})
			return remoteCall{op: rdpbridge.ExecRecipe, arg: arg, render: render}, err
		}
		query := strings.Join(args, " ")
		var fileRef string
		if c.file != "" {
			if query != "" {
				return remoteCall{}, errors.New("sql: give the query as arguments or with -f, not both")
			}
			if isUploadRef(c.file) {
				// An upload on the remote: the helper reads it, nothing crosses
				// the link.
				fileRef = strings.TrimPrefix(c.file, "@")
			} else {
				b, err := os.ReadFile(c.file)
				if err != nil {
					return remoteCall{}, err
				}
				if !utf8.Valid(b) {
					return remoteCall{}, fmt.Errorf("sql: %s is not UTF-8", c.file)
				}
				query = string(b)
			}
		}
		if strings.TrimSpace(query) == "" && fileRef == "" {
			return remoteCall{}, errors.New("usage: goui remote sql [-host alias] [-db name] \"SELECT ...\"   or   goui remote sql hosts|dbs|tables|cols|count|top ...   (-p value binds @p1, @p2...)")
		}
		req := shellreq.SQLReq{Host: c.host, DB: c.db, Query: query, Params: c.params, Timeout: c.timeout, FileRef: fileRef, Opts: opts}
		if err := shellx.CheckSQLRequest(req); err != nil {
			return remoteCall{}, err
		}
		arg, err := marshalArg(req)
		return remoteCall{op: rdpbridge.ExecSQL, arg: arg, render: render}, err

	case "cmd":
		if len(args) > 0 {
			return remoteCall{}, fmt.Errorf("cmd: unexpected argument %q (give the command with -c)", args[0])
		}
		command := strings.TrimSpace(c.script)
		if command == "" {
			return remoteCall{}, errors.New("usage: goui remote cmd -c \"<command>\"   (one line for cmd.exe, e.g. -c \"ipconfig /all\")")
		}
		if len(command) > shellreq.MaxScript {
			return remoteCall{}, fmt.Errorf("cmd: the command is %d bytes; the limit is %d", len(command), shellreq.MaxScript)
		}
		if strings.ContainsAny(command, "\x00\r\n") {
			return remoteCall{}, errors.New("cmd: the command must be one line (no line breaks); join commands with &")
		}
		opts, err := c.opts()
		if err != nil {
			return remoteCall{}, err
		}
		opts.As = ""
		arg, err := marshalArg(shellreq.CmdReq{Command: command, Opts: opts})
		return remoteCall{op: rdpbridge.ExecCmd, arg: arg, render: render}, err

	case "ps":
		if len(args) > 0 {
			return remoteCall{}, fmt.Errorf("ps: unexpected argument %q (give the script with -c or -f)", args[0])
		}
		script := c.script
		var fileRef string
		if c.file != "" {
			if script != "" {
				return remoteCall{}, errors.New("ps: give -c or -f, not both")
			}
			if isUploadRef(c.file) {
				fileRef = strings.TrimPrefix(c.file, "@") // an upload on the remote
			} else {
				b, err := os.ReadFile(c.file)
				if err != nil {
					return remoteCall{}, err
				}
				if !utf8.Valid(b) {
					return remoteCall{}, fmt.Errorf("ps: %s is not UTF-8", c.file)
				}
				script = string(b)
			}
		}
		if strings.TrimSpace(script) == "" && fileRef == "" {
			return remoteCall{}, errors.New("usage: goui remote ps -c \"<script>\"  or  -f script.ps1  [-p name=value ...] [-as text|table|json]")
		}
		if len(script) > shellreq.MaxScript {
			return remoteCall{}, fmt.Errorf("ps: the script is %d bytes; the limit is %d", len(script), shellreq.MaxScript)
		}
		opts, err := c.opts()
		if err != nil {
			return remoteCall{}, err
		}
		switch opts.As {
		case "", shellreq.AsText, shellreq.AsTable, shellreq.AsJSON:
		default:
			return remoteCall{}, fmt.Errorf("-as must be text, table or json, not %q", opts.As)
		}
		req := shellreq.PSReq{Script: script, FileRef: fileRef, Opts: opts}
		for _, p := range c.params {
			k, v, ok := strings.Cut(p, "=")
			if !ok || k == "" {
				return remoteCall{}, fmt.Errorf("-p wants name=value, got %q", p)
			}
			if req.Params == nil {
				req.Params = map[string]string{}
			}
			req.Params[k] = v
		}
		arg, err := marshalArg(req)
		op := rdpbridge.ExecPS
		if c.stream {
			op = rdpbridge.ExecPSStream
		}
		return remoteCall{op: op, arg: arg, render: render}, err
	}
	return remoteCall{}, fmt.Errorf("unknown shell command %q", sub)
}

var sqlRecipeNames = map[string]bool{"hosts": true, "dbs": true, "tables": true, "cols": true, "count": true, "top": true, "pk": true, "dups": true, "refs": true, "fresh": true, "ssis.errors": true, "ssis.status": true, "ssis.recent": true}

// renderer prints a reply as a table, CSV or JSON, to stdout or to the -o file,
// with a one-line summary on stderr.
func (c shellCLI) renderer() func(res []byte, session uintptr) error {
	return func(res []byte, _ uintptr) error {
		if c.asJSON {
			var v any
			if err := json.Unmarshal(res, &v); err != nil {
				return err
			}
			return printJSON(v)
		}
		view, err := shellx.ParseReply(res)
		if err != nil {
			return err
		}
		w := os.Stdout
		if c.out != "" {
			f, err := os.OpenFile(c.out, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				return err
			}
			defer f.Close()
			w = f
		}
		if c.asCSV {
			err = view.WriteCSV(w)
		} else {
			err = view.WriteTable(w)
		}
		if err != nil {
			return err
		}
		note := view.Summary()
		if c.out != "" {
			note += " -> " + c.out
		}
		fmt.Fprintln(os.Stderr, note)
		return nil
	}
}

// requestPreview says how big the request is on the link and about how long it
// takes to type, so tuning a command is a matter of reading one line.
func requestPreview(call remoteCall, typeDelay time.Duration) string {
	wire := len(rdpbridge.Pack(rdpbridge.Exec{ID: 1, Op: call.op, Arg: call.arg}.Encode()))
	// Typed as base32 (5 bits a character) inside a frame of about 20 bytes more.
	chars := ((wire+20)*8 + 4) / 5
	return fmt.Sprintf("goui: request %d bytes on the link (JSON %d), about %.1fs of typing", wire, len(call.arg), float64(chars)*typeDelay.Seconds())
}

func cmdRemoteShell(sub string, args []string) error {
	fs := newFlagSet("remote " + sub)
	var cli shellCLI
	var c remoteConn
	var stopKey string
	fs.BoolVar(&c.direct, "direct", false, "connect to the helper from this process instead of through the hub (no session reuse)")
	fs.BoolVar(&c.showStats, "stats", true, "print the request size and a performance summary")
	fs.StringVar(&stopKey, "stop-key", "insert", "press this key five times quickly to stop goui at once")
	fs.DurationVar(&c.typeDelay, "type-delay", 8*time.Millisecond, "pause after each character typed into the session")
	fs.Uint64Var(&c.hwnd, "hwnd", 0, "remote desktop session window (default: first visible session)")
	fs.DurationVar(&c.timeout, "timeout", 3*time.Minute, "how long to wait for the helper (it stops a command at its own -task-timeout, 2m by default)")
	fs.IntVar(&c.module, "module", defaultCodeModule, "code module size in px; must match the helper")
	fs.IntVar(&c.quiet, "quiet", defaultCodeQuiet, "code quiet zone in modules; must match the helper")
	applyLinkFlags := addLinkFlags(fs)
	inputOptions := addInputFlags(fs)
	fs.BoolVar(&cli.asJSON, "json", false, "print the helper's reply as JSON")
	if sub != "ctx" {
		fs.StringVar(&cli.maxBytes, "max-bytes", "", "size budget of the reply, e.g. 6k (helper default 6k, at most 256k); rows are added while they fit")
		fs.IntVar(&cli.maxRows, "max-rows", 0, "row limit of the reply (helper default 200)")
		fs.StringVar(&cli.cols, "cols", "", "only these columns, comma separated, in this order")
		fs.BoolVar(&cli.raw, "raw", false, "do not shorten times, ids or long text")
		fs.BoolVar(&cli.fullIDs, "full-ids", false, "keep GUIDs whole instead of #short ids")
		fs.IntVar(&cli.cell, "cell", 0, "longest text cell in characters (default 160)")
		fs.IntVar(&cli.wait, "wait", 0, "seconds to wait for the answer before the call goes on as a background job (helper default 15, at most 100); job get -wait waits for a running job")
		fs.BoolVar(&cli.asCSV, "csv", false, "print CSV")
		fs.StringVar(&cli.out, "o", "", "write the output to this file instead of the screen")
	}
	if sub == "adf" || sub == "dbx" || sub == "blob" || sub == "recipe" || sub == "sql" {
		fs.BoolVar(&cli.changed, "changed", false, "send only the rows that are new or different since the last identical call (watching runs)")
		fs.BoolVar(&cli.list, "list", false, "print the recipes and stop")
	}
	if sub == "sql" || sub == "az" || sub == "adf" || sub == "dbx" || sub == "blob" || sub == "recipe" || sub == "ps" {
		fs.StringVar(&cli.to, "to", "", "disk: send the whole result over the disk path (no row cap; see docs/disk.md) instead of back in the reply")
	}
	if sub == "job" || sub == "disk" || sub == "sql" || sub == "az" || sub == "adf" || sub == "dbx" || sub == "blob" || sub == "recipe" || sub == "ps" {
		fs.StringVar(&cli.fmtName, "fmt", "", "export format: csv (default for tables), jsonl or text")
	}
	if sub == "job" {
		fs.StringVar(&cli.diskRecv, "disk-recv", "", "where received results are kept, for job wait (default %LOCALAPPDATA%\\goui\\disk\\recv)")
	}
	if sub == "disk" || sub == "update" {
		fs.StringVar(&cli.diskDir, "disk-dir", os.Getenv("GOUI_DISK_DIR"), "the shared folder on this machine (disk put, update); env GOUI_DISK_DIR")
		fs.StringVar(&cli.ns, "ns", "", "disk put, update: the helper namespace folder (8 hex) when the share holds more than one")
	}
	if sub == "disk" {
		fs.StringVar(&cli.install, "install", "", "disk put: install the upload as goui or plugin:<name> (the helper needs -disk-update)")
	}
	if sub == "update" {
		fs.BoolVar(&cli.check, "check", false, "only show the helper's goui build next to this goui's; install nothing")
		fs.BoolVar(&cli.force, "force", false, "install even when the helper already runs that build")
		fs.StringVar(&cli.target, "target", "goui", "what to replace: goui (the helper itself) or plugin:<name>")
		fs.DurationVar(&cli.upWait, "restart-wait", 2*time.Minute, "how long the restarted helper may take to answer on the new build")
	}
	if sub == "job" {
		fs.Func("where", "keep rows where column=value, column!=value, column~text, column>n or column<n; repeatable", func(v string) error {
			cli.where = append(cli.where, v)
			return nil
		})
		fs.StringVar(&cli.sort, "sort", "", "order by this column (-column for descending)")
		fs.IntVar(&cli.from, "from", 0, "skip this many rows (or lines of a text result)")
		fs.StringVar(&cli.sum, "sum", "", "add up this column")
	}
	if sub == "sql" {
		fs.StringVar(&cli.host, "host", "", "server alias (default: the context value sql)")
		fs.StringVar(&cli.db, "db", "", "database (default: the context value db, else the alias's own)")
		fs.IntVar(&cli.timeout, "t", 0, "query timeout in seconds (default 60, at most 100)")
		fs.StringVar(&cli.file, "f", "", "run the query in this file (UTF-8)")
		fs.Func("p", "a value bound as @p1, @p2... in order; repeatable", func(v string) error {
			cli.params = append(cli.params, v)
			return nil
		})
	}
	if sub == "az" {
		fs.StringVar(&cli.query, "query", "", "JMESPath query run by az on the remote, to return only what you need (the cheapest way to save bytes)")
		fs.BoolVar(&cli.list, "list", false, "print the az commands the helper allows and stop")
	}
	if sub == "cmd" {
		fs.StringVar(&cli.script, "c", "", "the command line cmd.exe runs on the remote (one line; join commands with &)")
	}
	if sub == "ps" {
		fs.StringVar(&cli.script, "c", "", "the PowerShell script to run")
		fs.StringVar(&cli.file, "f", "", "run the script in this file (UTF-8)")
		fs.StringVar(&cli.as, "as", "", "how the output comes back: text (default), table (objects as columns) or json")
		fs.BoolVar(&cli.stream, "stream", false, "read stdin lines in the script with [Console]::In.ReadLine()")
		fs.Func("p", "a parameter, name=value; the script reads it as $P.name; repeatable", func(v string) error {
			cli.params = append(cli.params, v)
			return nil
		})
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "timeout" {
			c.timeoutSet = true
		}
	})
	if cli.list {
		if sub == "adf" || sub == "dbx" || sub == "blob" || sub == "recipe" || sub == "sql" {
			for _, l := range shellx.RecipeNames() {
				if sub == "sql" && !strings.HasPrefix(l, "sql.") {
					continue
				}
				fmt.Println(l)
			}
			return nil
		}
		for _, l := range shellx.AzAllowList() {
			fmt.Println(l)
		}
		return nil
	}
	resistance, err := applyLinkFlags()
	if err != nil {
		return err
	}
	c.resistance = resistance
	stopVK, err := parseStopKey(stopKey)
	if err != nil {
		return err
	}
	c.stopVK = stopVK
	if c.input, err = inputOptions(); err != nil {
		return err
	}
	// goui remote job wait <id>: follow the job, then its transfer, then say
	// where the result is. It is a loop of ordinary calls, not one request.
	if sub == "job" && len(fs.Args()) > 0 && fs.Args()[0] == "wait" {
		if len(fs.Args()) != 2 {
			return errors.New("usage: goui remote job [options] wait <id>  (options before wait)")
		}
		return waitJob(fs.Args()[1], cli, c)
	}
	if sub == "update" {
		return remoteUpdate(fs.Args(), cli, c)
	}
	if sub == "disk" && len(fs.Args()) > 0 && fs.Args()[0] == "put" {
		return putUpload(fs.Args()[1:], cli, c)
	}
	if sub == "disk" && len(fs.Args()) > 0 && fs.Args()[0] == "queue" {
		return queueRequest(fs.Args()[1:], cli, c)
	}
	if sub == "disk" && len(fs.Args()) > 0 && fs.Args()[0] == "unzip" && !c.timeoutSet {
		// Expanding a large archive on a loaded VM can take several minutes; the
		// host does not know the staged size, so use a generous default.
		if t := 15 * time.Minute; t > c.timeout {
			c.timeout = t
		}
	}
	call, err := planShellCall(sub, fs.Args(), cli)
	if err != nil {
		return err
	}
	if c.showStats {
		fmt.Fprintln(os.Stderr, requestPreview(call, c.typeDelay))
	}
	return executeRemote(call, c)
}
