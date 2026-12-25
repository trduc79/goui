# Shell commands: Azure CLI and PowerShell in the remote session

The helper can run the Azure CLI (read-only) and, if you switch it on, PowerShell
in the remote session, and send back small, structured results over the screen
link. The main use is exploring **Azure Data Factory** (pipelines, runs, activity
runs, triggers, linked services) with `az`. The design and the phases still to
come (ADF and SQL recipes, background jobs, a script cache) are in
[plan-powershell-helper.md](plan-powershell-helper.md).

```
# on the remote, in the session where az is logged in
goui helper serve -shell az                 # read-only Azure CLI
goui helper serve -shell az,ps              # ... and free PowerShell scripts (high risk, below)

# on the host
goui remote ctx set rg=rg-data df=adf-prod
goui remote az datafactory pipeline list -g @rg --factory-name @df --query "[].name"
goui remote ps -c "Get-Service | Where-Object Status -eq Running | Select-Object -First 5 Name,Status" -as table
```
`GOUI_SHELL=az` in the `.env` next to `goui.exe` does the same as `-shell az`
(the flag wins).

## Why it looks the way it does
The link types text into the remote at about 60-80 bytes a second and reads
results from screen codes at a few hundred bytes a second. So:

- **Requests are tiny.** The helper keeps *context* (`@rg`, `@df`, `@sub`...), so
  you do not send the resource group and factory name with every call. Common az
  words become one byte each. A `datafactory pipeline list` request is **12
  bytes** on the link instead of 76 of JSON.
- **Replies are columns and rows with a budget.** Keys appear once, times, ids
  and long text are shortened, and rows are added only while they fit the budget
  (6 KB and 200 rows by default). Measured with the real code on 50 synthetic ADF
  runs: az prints **41,911 bytes**; the reply is **782 bytes** on the link with
  the useful columns picked.
- **Use `--query`.** A JMESPath query runs *inside* az on the remote, so only
  what you ask for is ever returned. It is the cheapest saving there is.

`goui remote az` and `ps` print the size of each request on stderr ("request 12
bytes on the link (JSON 76), about 0.4s of typing") so you can see what a command
costs.

## Context
```
goui remote ctx show
goui remote ctx set rg=rg-data df=adf-prod sub="My Subscription"
goui remote ctx unset df
```
Kept on the remote in `~/goui/shell/ctx.json`, so they survive a helper restart.
`sub`, `rg`, `df`, `sql`, `db` and `tz` are the well-known keys (`sql` and `db` are the defaults of `goui remote sql`); any other name made of lower-case
letters, digits and `_` is your own variable. In an az argument, `@name` is
replaced by its value (in a whole word or after `=`). `sub` is also added as
`--subscription` to every az call that accepts it, unless the call has its own.
Values may contain letters, digits, space and `_ . ( ) / + : , -` (at most 128,
first character a letter or digit).

**Short ids.** A GUID in a reply (a pipeline run id) is shown as `#a1b2c3d4`; the
helper remembers the full id (the last 5,000) and expands it when you use it:

```
goui remote az datafactory pipeline-run show -g @rg --factory-name @df --run-id #a1b2c3d4
```
If two ids share the first 8 characters the later one is shown longer; a prefix
that matches more than one id is refused. `-full-ids` keeps GUIDs whole.

## `goui remote az`
```
goui remote az [options] <az arguments>      # options come first
goui remote az -list                          # the commands the helper allows
```
| Option | Meaning |
|---|---|
| `-query <jmespath>` | run this query in az (same as `--query` in the arguments) |
| `-max-bytes 6k`, `-max-rows 200` | size budget of the reply (helper default 6 KB / 200 rows, hard limit 256 KB / 5000 rows) |
| `-cols a,b` | only these columns, in this order (names match without regard to case) |
| `-raw` | no shortening of times, ids or long text |
| `-full-ids`, `-cell N` | keep GUIDs whole; longest text cell (default 160) |
| `-json`, `-csv`, `-o file` | print the reply as JSON or CSV; write to a file |
| `-timeout`, `-direct`, `-stats`, `-type-delay`, `-strict`, `-code-resistance` | as for the other `goui remote` commands (`GOUI_STRICT` and `GOUI_CODE_RESISTANCE` are the defaults of the last two) |

**Allowed:** `version`, `account show|list`, `group list|show`, `resource
list|show`, `datafactory list|show`, `datafactory pipeline list|show`,
`pipeline-run show|query-by-factory`, `activity-run query-by-pipeline-run`,
`trigger list|show|query-by-factory`, `trigger-run query-by-factory`, `dataset`,
`linked-service` and `data-flow` `list|show`, `integration-runtime
list|show|get-status|get-monitoring-data`, `monitor activity-log list`, `sql
server|db list|show`, `storage account list|show`. `goui remote az -list` is the
authoritative list.

**Refused, by the host before anything is typed and again by the helper:**
- anything not on the list, and every write verb (`create`, `update`, `delete`,
  `start`, `stop`, `cancel`, `create-run`, `set`...);
- `rest`, `login`, `logout`, `configure`, `extension`, `keyvault`, `ad`, `role`;
- any command word or flag name containing `key`, `keys`, `secret`, `token`,
  `credential`, `password`, `sas`, `connection-string` (so `get-access-token`,
  `list-keys`, `generate-sas` are out);
- the flags `-o/--output` (the helper owns the format), `--debug`, `--verbose`,
  `--help`, `--yes`, `--no-wait`;
- an argument that starts with `@` unless it is a context value (az would read a
  file); control characters; more than 64 arguments.

The output of az is always JSON. An array of objects becomes columns (in the
order of the objects, or of your `--query` projection), a single object becomes
`key`/`value` rows, `{"value":[...]}` is unwrapped.

az is started as its own Python (`<CLI2>\python.exe -IBm azure.cli`), **not**
through `az.cmd` and cmd.exe, so a JMESPath query with quotes or `|` arrives
intact. An install without that layout falls back to cmd.exe and then refuses
arguments containing `& | < > ^ % " ` !`. Telemetry, colour and the "install this
extension?" prompt are switched off (a missing `datafactory` extension is an
error that says how to add it).

## `goui remote adf` (recipes)
Ready-made, read-only Azure Data Factory explorations. They need `-shell az`. By
default they call the ADF REST API directly from the helper (see "Fast path" below),
and when that fails they fall back to the `datafactory` az extension on the remote
(`az extension add --name datafactory`); every az command they run passes the same
allowlist. The request is a name and a few parameters; the usual call
`adf runs since=24h status=Failed` is about 5 bytes on the link.

```
goui remote ctx set rg=rg-data df=adf-prod       # once
goui remote adf runs since=24h status=Failed     # newest first, run ids as #short ids
goui remote adf acts #a1b2c3d4 status=Failed     # activity runs of that run
goui remote adf health since=7d                  # per pipeline: ok, failed, running, last failure
goui remote adf -list                            # all recipes
```

| Recipe | Shows |
|---|---|
| `adf.factories [rg=]` | data factories: name, rg, location |
| `adf.pipelines` | name, folder, activity count, parameter names |
| `adf.pipeline <name>` | one row per activity: type, what it runs after, datasets/linked services it uses |
| `adf.runs [since=24h] [status=] [pipeline=]` | pipeline, status, start, s, run, msg (follows continuation tokens, up to 10 pages) |
| `adf.run <id>` | one run as key/value |
| `adf.acts <id> [status=]` | activity runs; the time window comes from the run itself |
| `adf.triggers`, `adf.trigger-runs [since=]` | triggers and their runs |
| `adf.linked`, `adf.datasets`, `adf.ir` | linked services, datasets, integration runtimes |
| `adf.health [since=]` | failures first; a last row says when more runs existed than were read |
| `adf.failures [since=]` | the top-level failures of the window with their root cause and whether they recovered |
| `adf.why <id>` | the failure chain of a run, from the top pipeline down to the root activity |
| `adf.copy <id> [activity]` | what a copy activity read and wrote |
| `adf.deps <pipeline> [run id]` | why a dependency check stopped a pipeline |

`rg=` and `df=` on any call replace the context for that call. `since` is `90m`,
`24h` or `7d` (at most 30 days). A run id is a GUID or a `#short id` from an earlier
reply. All the usual options work (`-cols`, `-max-rows`, `-json`...).

More recipes exist for the other families and for Radar ([plan-radar.md](plan-radar.md)); `goui remote
adf -list` shows the recipes: `sql.*` (`hosts`, `dbs`, `tables`, `cols`, `count`, `top`, `pk`, `dups`,
`refs`, `fresh`; they need `-shell sql`), `ssis.errors` and `ssis.recent`, `dbx.*` (Databricks:
`run`, `runs`, `jobs`, `job`, `status`, `health`), `blob.*` (`show`, `leased`, `ls`), `map.*`
(`adf`, `observed`, `sql`, `pbi`), `radar.control` and the one write `fix.lease` (needs `-fix lease`,
preview then `confirm=<token>`). The `adf`, `blob` and `map` recipes need `-shell az`.

### Write actions: rerun and cancel
Off unless the helper runs with `-shell-adf-write` (and az, and the REST fast path). The
az identity needs a role that may run pipelines (Data Factory Contributor or more).

```
goui remote adf rerun #a1b2c3d4                  # preview of a rerun from the failed activity
goui remote adf rerun #a1b2c3d4 from=start       # preview of a rerun of the whole pipeline
goui remote adf rerun #a1b2c3d4 confirm=3f9a07c1 # do it
goui remote adf cancel #a1b2c3d4 [recursive=false]   # preview; then again with confirm=<token>
```
The first call changes **nothing**: the helper reads the run and shows the pipeline, its status,
start, message and parameters, what the action would do, and a one-time token (8 hex digits, valid
5 minutes, in the helper's memory, bound to the action, factory, run and options). The same
request with `confirm=<token>` does it. A token cannot be reused or used for another run or option.
A rerun is a new run grouped with the old one (`referencePipelineRunId`, `isRecovery`), with the
original run's parameters; `from=failure` (the default) starts at the failed activity and needs a
`Failed` run, `from=start` runs everything again. A running or queued run cannot be rerun, and
only a running or queued run can be cancelled. Both go through REST only: the az allowlist still
refuses `create-run` and `cancel`. The audit record carries the pipeline, run and new run id.

The MCP tool `goui_remote_adf` says that a model must show the preview to the user and confirm
only after an explicit approval in the conversation.

### Watching: `-changed`
`goui remote adf runs since=2h -changed` sends only the rows that are new or different since the
last identical call (same recipe, parameters and context) and says how many it left out
(`-- 2 changed or new rows, 48 unchanged`). The first call, and the first after a helper
restart, sends everything. A row is the same when all its cells are the same; rows are matched
by the first of the columns `run`, `id`, `name`, `activity`, `pipeline`, `trigger`, `key`
(else the first column). Rows that disappeared are not reported. The state is in the helper's
memory (32 calls at most).

### Fast path (REST)
The helper asks az once for an ARM token (`account get-access-token`, an internal call
that is not available to the host), keeps it **in memory only** until 5 minutes before
it expires, and calls `management.azure.com` itself for the calls above. That saves the
1-3 s start of az per call and needs no extension. Only fixed read endpoints of the
`Microsoft.DataFactory` provider are reachable (GET lists and shows, and the three
POST `query...` calls, which only read); the host cannot choose a path, a method or a
header, and a `nextLink` is followed only on the same host. The token is never put in a
reply, a log line or the audit log. If anything goes wrong (no token, 401/403, a
network error, an unexpected answer) the recipe runs through az instead, so the
reply is the same; the audit record says `via: rest` when the fast path answered.
`-shell-adf-rest=false` turns it off. The subscription comes from the context (`sub=`)
or from `az account show`.

The field names (az path) come from the Azure CLI `datafactory` extension. They have been
checked against synthetic output, **not** yet against a real factory (plan Phase 0),
so a column may come back empty until they are; `goui remote az datafactory
pipeline-run show ... ` with `-raw` shows what the CLI really prints.

## `goui remote sql` (read-only SQL Server)
Start the helper with `-shell sql` and give it the servers in the `.env` next to
`goui.exe` (the server name never crosses the link; the host says only the alias):

```dotenv
GOUI_SQL_RPT_SERVER=sqlprod01.corp.local     # alias "rpt"; host\instance and host,port work
GOUI_SQL_RPT_DATABASE=Reporting              # default database (optional)
GOUI_SQL_RPT_AUTH=windows                    # windows (default) | aad | sql
GOUI_SQL_RPT_TRUST_CERT=no                   # yes: accept the server certificate unchecked
# only for AUTH=sql (avoid if you can):
GOUI_SQL_RPT_USER=...
GOUI_SQL_RPT_PASSWORD=...
```

```
goui remote ctx set sql=rpt db=Reporting
goui remote sql "SELECT TOP 20 * FROM dbo.Txs WHERE status = @p1 ORDER BY id DESC" -p FAILED
goui remote sql tables orders        # recipes: hosts, dbs, tables, cols, count, top, pk, dups, refs, fresh
goui remote sql cols sales.orders
goui remote sql top sales.orders 5
```

How it stays read-only: (1) the guard accepts exactly one `SELECT`/`WITH` statement and
refuses every write, DDL, exec and session keyword (comments and string literals are
masked first; a few column names are reserved, so put them in `[brackets]`); the host
checks first, the helper checks again before anything starts; (2) the connection says
`ApplicationIntent=ReadOnly`; (3) the query runs in a transaction that is always rolled
back, never committed; (4) the login should only have read permissions. (4) is the
real boundary: a guard on text is never complete. Use a read-only login or group.

`windows` uses the Windows user of the helper's session. `aad` asks `az` for a token
for `database.windows.net` (kept in the helper's memory until 5 minutes before it
expires, never logged or sent). `sql` passes the password to the query process in its
environment only. No child process the helper starts (az, ps scripts, the SQL query)
inherits `GOUI_SQL_*` or `GOUI_LINK_KEY` except the one SQL variable its own call needs.

Limits: 20 KB of SQL, 100 parameters (bound as `@p1`... text), 60 s default timeout
(`-t`, at most 100 s), 2000 rows read from the server (`-max-rows` up to 5000; the reply
is cut to the byte budget as usual and says `more`). Results go through the same shaping
as `az`, and card numbers and e-mail addresses are masked (`-shell-redact`, on by default).
Error text has the server name and login replaced by the alias and `<login>`.

Not verified against a real SQL Server on the development machine (none is installed):
the template's value conversion was tested with real PowerShell on a `DataTable`, and the
connection path up to a refused connection. Check with `goui remote sql "SELECT 1"` first.

## Jobs: long calls and big results
`az`, `sql`, `ps` and the recipes wait up to 15 seconds for the answer (`-wait N`, at most
100; helper flag `-shell-wait`). A call that takes longer goes on in the background and
the reply is just `job 7 is run on the helper`, so the screen link is not blocked:

```
goui remote adf runs since=30d               # slow: "job 7 is run"
goui remote job get 7 -wait 90               # waits on the helper (one round trip), then shows it
goui remote job list                         # the last 20 jobs: id, state, verb, age, rows
goui remote job cancel 7                     # stops it (the whole process tree)
```

A result that did not fit the reply budget is kept too, and the summary line says so
(`-- 13 of 50 rows [job 8]: ... goui remote job get 8 -from 13`). Reading it again
costs no new az or SQL call: the helper filters the stored result.

```
goui remote job get 8 -from 13 -max-rows 40
goui remote job get 8 -where status=Failed -where s>60 -sort -start -cols pipeline,start,msg
goui remote job get 8 -sum s -where status=Succeeded
```
`-where` takes `col=value` (case-insensitive), `col!=value`, `col~text` (contains), `col>n`,
`col<n`; `-sort col` or `-sort -col`; `-sum col`; for a text result only `-from` (a line number)
applies. `job get` with no number means the latest job; `job drop` removes one.

When the result is bigger than that (more than 5000 rows, or a few hundred KB), do not widen the
reply: add `-to disk` and the whole result goes over the redirected drive (see [disk.md](disk.md)).

Details: a job runs with the large budget (256 KB, 5000 rows) and its reply is stored in
`<shell-dir>\jobs\<id>`; at most 2 run at once (`-shell-jobs`, the rest queue as `wait`), a
job is stopped after 30 minutes (`-shell-job-timeout`), finished jobs are removed after 24
hours or when the folder passes 500 MB (`-shell-keep`). Rows past the large budget are not
stored: the result says `more`, and big data needs a narrower query. A restart of the helper
marks running jobs `lost`. The result is stored on the remote only, never sent unasked, and
the audit log hashes the request as the host sent it.

## `goui remote ps` (free PowerShell, high risk)
```
goui remote ps -c "<script>" [-p name=value ...] [-as text|table|json] [options]
goui remote ps -f script.ps1 ...
goui remote ps -stream -c "<script>"   # stdin lines readable with [Console]::In.ReadLine()
```
`-as text` (default) returns what a console would print; `table` returns objects
as columns (the helper runs `ConvertTo-Csv`); `json` uses `ConvertTo-Json`.
`-stream` serves stdin lines to the script (`[Console]::In.ReadLine()`); it
needs the hub (it forwards stdin) and is rejected with `-direct`. Piped stdin is
forwarded; with no piped stdin the remote stdin gets EOF at once, so a
`ReadLine()` never blocks. The audit entry for a stream call records the stdin
line count and a SHA-256 over each line plus CRLF (`stdin_lines`,
`stdin_sha256`; both omitted when no line was sent) and uses the
`script-stdin` verb (`script-stdin#` only for a custom client that sends a
cached script hash, which the CLI never does). Stream calls never use the
script cache to shorten the script, and the `-EncodedCommand` retry does not
apply to `-stream` (it would consume stdin twice). A line may be delivered more
than once (a retried request after a lost reply), and queued lines can be
dropped when the call ends or is refused, so scripts must tolerate both.
Parameters reach the script as `$P.name` through an environment variable, **never
pasted into the script text**, so a value cannot inject code. Names are
lower-case letters, digits and `_`. The script is run from a private temp file
(deleted afterwards) with `-NoProfile -NonInteractive -ExecutionPolicy Bypass`;
if group policy still refuses script files the helper retries with
`-EncodedCommand` (scripts up to about 10 KB; the command line limit).

**Script cache.** A script of 60 bytes or more is sent with `keep` the first time; the hub
remembers that, and every later call with the same script sends only its 16-digit hash plus the
options and parameters (a 285-byte script: 158 bytes on the link the first time, 45 after). The
helper keeps up to 32 scripts (`-shell-script-cache`, 0 = off, 2 MB in all, oldest out) **in
memory only**: nothing the host sent is written to disk, the audit log still has hashes only
(`script#` marks a call by hash), and a helper restart empties it. When the helper does not hold
a hash it answers `need-script` and the hub sends the text again by itself; the caller sees
only a slower first call. Calls made with `goui remote -direct` always send the text.

**There is no safe subset of PowerShell.** Whoever holds the link key can run
anything the remote user can. So the family is opt-in (`-shell ps`), prints a
warning at start, **switches itself off 60 minutes after the helper starts**
(`-shell-ps-ttl`, 0 = never), and every call is in the audit log. Options:
`-shell-ps-clm` runs scripts in ConstrainedLanguage mode; `-shell-pwsh` or
`-shell-exe <path>` choose pwsh 7 or another PowerShell. Output is masked by
default (`-shell-redact`): card-like numbers (13-19 digits that pass the Luhn
check) become `****1234` and e-mail addresses `a***@domain`. This is a safety
net, not a guarantee.

The host also writes the remote profile folder (`X:\Users\<name>`) as `~` in
every error reply of the helper and in plugin output. The output of a command
that succeeded keeps its paths, so they can be used again.

## `goui remote cmd` (free cmd.exe, high risk)
A fallback for a session where PowerShell is missing or blocked. It runs **one line** with
`cmd.exe /d /s /c` as the helper's user (code page switched to UTF-8), for example
`goui remote cmd -c "ipconfig /all"`. A line break is refused rather than run half; join commands
with `&`. A non-zero exit code is an error, stderr is appended after `[stderr]`.

It has exactly the safeguards of `ps`: opt-in (`-shell cmd`), a warning at start, it switches itself
off 60 minutes after the helper starts (`-shell-cmd-ttl`, 0 = never), the audit log has hashes
only (full text only with `-shell-audit full`), and output is masked and budgeted like every other
reply. **There is no safe subset of cmd either**, and turning it on bypasses a deliberate block of
PowerShell, so it is a decision for whoever owns the VM's policy. The MCP tool is `goui_remote_cmd`.
Git Bash is planned the same way but not implemented: [plan-gitbash-shell.md](plan-gitbash-shell.md).

## MCP tools
`goui mcp` offers the same operations to an AI client: `goui_remote_adf`, `goui_remote_az`,
`goui_remote_sql`, `goui_remote_ps`, `goui_remote_cmd`, `goui_remote_job`, `goui_remote_ctx`, `goui_remote_dbx`, `goui_remote_blob` and `goui_remote_update` (plus the disk tools in
[disk.md](disk.md)). `adf`, `az` and `sql` take `changed` (the `-changed` mode). Each one runs
`goui remote <sub> -json ...`, so the hub, the host-side checks and the helper's allowlists are
exactly those of the command line, and a helper without the family answers that it does not
serve it. The reply is the helper's columnar JSON as it is (`cols`, `rows`, `n`, `more`, `job`)
so the model can see that more exists and should filter with `goui_remote_job` (`where`, `sort`,
`cols`, `sum`, `from`) instead of asking for more rows. The descriptions tell the model to prefer
recipes over free `az`, `az` over `ps`, and never to ask for customer data it does not need. The
`goui_remote_ps` tool exists but is useless unless the person running the helper chose
`-shell ps`; whether to expose it to an AI client at all is a compliance question (plan section 13).

## Helper flags
| Flag | Default | Meaning |
|---|---|---|
| `-shell az,sql,ps,cmd` | none (env `GOUI_SHELL`) | families to serve; `adf` is refused (its recipes are part of `az`) |
| `-az-exe <path>` | PATH | path of `az.cmd` (or `az`) |
| `-shell-exe <path>` (or `GOUI_PS_EXE`), `-shell-pwsh` | powershell.exe | the PowerShell for `ps` |
| `-shell-max-bytes`, `-shell-max-rows` | 6144, 200 | default reply budget |
| `-shell-ps-ttl` | 60m | `ps` switches off this long after start (0 = never) |
| `-shell-cmd-ttl` | 60m | `cmd` switches off this long after start (0 = never) |
| `-shell-ps-clm` | off | ConstrainedLanguage for `ps` scripts |
| `-shell-audit full\|hash\|off` | full | what the audit log records |
| `-shell-adf-write` | off | allow the adf write actions (rerun, cancel), see "Write actions" |
| `-shell-redact` | true | mask card numbers and e-mail addresses in `ps` and `sql` output |
| `-shell-script-cache` | 32 | ps scripts kept in memory to run again by hash (0 = none) |
| `-shell-adf-rest` | true | ADF recipes call the REST API directly (token kept in memory), az as the fallback |
| `-shell-wait`, `-shell-jobs`, `-shell-job-timeout`, `-shell-keep` | 15s, 2, 30m, 24h | background jobs, see "Jobs" |
| `-fix lease` | off | enable the `fix.lease` recipe (break a blob lease) |
| `-shell-dir` | `~/goui/shell` | context, audit log, temp scripts |

At start the helper logs, per family, what is on and whether az and PowerShell
were found. The helper tells the host it serves shell commands in its hello, so a
host talking to a helper without `-shell` (or an older build) gets *"the helper
does not serve shell commands: start it with -shell az"* before anything is typed.

## `-debug`: everything on

`goui helper serve -debug` turns on every optional capability of the helper, so
whoever holds the link key can run any PowerShell and cmd.exe command in the
session and, with the disk path, replace goui.exe. Use it only where that is
acceptable. `GOUI_DEBUG=1` alone does **not** do this: it only turns the logging
on, so a variable left in a `.env` cannot open free PowerShell.

| Turned on | When |
|---|---|
| `-shell az,sql,ps,cmd` | `-shell` and `GOUI_SHELL` are unset; `sql` only with a `GOUI_SQL_<ALIAS>_SERVER` |
| `-shell-adf-write` | `az` is on and `-shell-adf-rest` is not off |
| `-fix lease` | `az` is on and `GOUI_FIX_LEASE_ALLOW` is set |
| every plugin capability (`edge:eval`, `edge:clone`, `edge:screenshot`, `godisktalk:write`, and those of added manifests) | always |
| `-disk-update`, `-disk-queue` | `-disk` or `GOUI_DISK` names the shared folder |
| `-radar radar.json` | a `radar.json` is next to goui.exe and the shell is on |
| `-radar-rules rules.json` | a valid `rules.json` is next to goui.exe and the shell is on |

- A flag or setting you give wins: `-shell az`, `-shell-adf-write=false`,
  `-disk-update=false`, `-disk-queue=false`, `-fix ""`, `-radar ""`,
  `-edge-eval=false`, `-edge-clone=false`.
- It never makes up a value. The shared folder, `-ssis-outputs` and the
  allowlists (`GOUI_SQL_*`, `GOUI_BLOB_ALLOW`, `GOUI_DBX_*`,
  `GOUI_FIX_LEASE_ALLOW`) stay as configured. `-disk-raw` is never turned on.
- Unchanged: preview and confirm steps, the `ps` and `cmd` TTLs, redaction,
  the audit log, the link key and the lease allowlist.
- At start the helper logs one `WARNING: -debug ...` line saying what is on,
  what stayed off and why. A restart (button, `goui remote restart`, update)
  keeps the command line, so `-debug` stays.

## Limits and behavior to know about
- A command that runs longer than the helper's `-task-timeout` (2 minutes by
  default) is stopped, with its whole process tree (a Windows Job Object kills
  `powershell.exe`, az's Python and anything they started). Raise `-task-timeout`
  and the host's `-timeout` for slow calls. Background jobs that outlive the call
  come with the next phase.
- The shell commands leave the billboard code black: they drive no window, so the
  host may type the next line while one runs, and the helper can run up to
  `-max-parallel` (default 2) of them at once. The hub still sends one command at a
  time; sending two at once is the next step (plan-stealth-input.md, 13.9). A command
  that counts as driving windows (app, Teams, plugin) turns the code yellow and runs
  alone. A script that opens a program with
  a window of its own turns the code red until the billboard takes focus back.
- At most 8 MB of a command's output is read; an az or `-as table|json` result
  over that is an error ("narrow it with --query"), text is cut.
- az errors are short and secret-free: "az is not logged in on the remote (run az
  login there)", the last three message lines otherwise, with any line that looks
  like a credential dropped.
- **az output is not redacted.** `linked-service show` and similar commands can
  print connection details stored as plain text in the factory, and run reports
  can contain user names. Use an identity with the **Reader / Data Factory
  Reader** role on the remote, and treat the host PC's terminal as holding what
  the remote user can see.

## Audit log
`~/goui/shell/audit.jsonl` on the remote, one line per call, rotated at 10 MB:
```json
{"t":"2026-12-19T03:12:44Z","op":"az","family":"az","verb":"datafactory pipeline-run query-by-factory","args_sha256":"...","exit":0,"ms":2140,"rows":50,"bytes_out":812}
```
It never holds results. The default is `full` (the environment is production and
already monitored, decision of the owner): the az arguments, the SQL text and its
parameters, the script text and its parameters, and what a write did (`detail`) are
written next to the SHA-256 of the request JSON, so a reviewer can also recompute
that hash. They can contain whatever was typed, so keep the file under the same
rules as the other logs of the machine. `-shell-audit hash` writes hashes only,
`off` writes nothing. Refused calls are logged with the reason.
The helper's console log (and the billboard `-debug` lines) never show arguments
or error text of shell calls.
