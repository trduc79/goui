# Plan: PowerShell, Azure CLI and SQL through the helper

Status: **Phases 1, 2 and 3 are implemented; Phase 4 is partly done.** The
code is in `internal/shellx` (runner, az, sql, recipes, jobs, ctx, audit,
`arm.go` REST fast path, script cache), `internal/rdpbridge` (ops, compact
codecs, dictionaries), `cmd/goui/remote_shell.go` and `remote_plan.go` (host
CLI) and `internal/mcp/remote_shell.go` (MCP tools). User guide:
[shell.md](shell.md); disk path: [disk.md](disk.md). Everything was tested on a
development machine only (loopback link, real PowerShell 5.1, real az); the
"done when" checks and **all of Phase 0 and the section 13 compliance answers**
are still open against the real remote.

Differences from the text below (the design discussion is kept as written):

- Helper families are `-shell az,ps,cmd,sql` (the adf recipes belong to `az`).
  The "phase 2: `adf` and `sql` are refused" deviation under Phase 1 is
  historical. Added beyond this plan: family `cmd` (op `ExecCmd` 0x2E),
  `ExecPSStream` 0x2D (stdin lines for a script), `ExecDisk` 0x2C,
  `ExecProbeFocus` 0x2F, plus dbx, blob, ADF write and Radar recipes in
  `internal/shellx` (`dbx.go`, `blob.go`, `adfwrite.go`, `radar*.go`).
- MCP tools (8.2) as built: `goui_remote_adf`, `goui_remote_az`,
  `goui_remote_sql`, `goui_remote_ps` (with `stream`), `goui_remote_cmd`,
  `goui_remote_job`, `goui_remote_ctx`, and later `goui_remote_dbx`,
  `goui_remote_blob`, `goui_remote_edge`, `goui_remote_disk`,
  `goui_remote_update`. Ops 0x28, 0x29, 0x2A are built, not "reserved".
- Phase 4: the godisktalk plugin manifest exists
  (`internal/plugin/godisktalk_manifest.go`); the bulk path is built as
  [plan-disktalk.md](plan-disktalk.md) (D1 to D4). Not built: file-based JSON
  recipes, `kind: ps` recipes, `get-status` on self-hosted IRs in `adf.ir`.

## 1. Goal

Let the host run PowerShell inside the remote session through the helper and get
the result back over the screen link. The main uses are:

1. **Azure CLI**, mainly to explore Azure Data Factory (ADF): pipelines, runs,
   activity runs, triggers, linked services, datasets, integration runtimes.
2. **SQL Server read-only queries** (SELECT only).
3. A **free PowerShell script** for anything else. This is opt-in and high risk.

Out of scope for now: heavy or batch data transfer. That goes to the later
godisktalk plugin and the shared-drive bulk path (section 11).

## 2. Constraints from the link we have

| Fact | Where | Consequence |
|---|---|---|
| Host -> helper is **typed** base32: 5 bits per char, `-type-delay` 8 ms per char, plus a focus check every 24 chars | protocol.md section 1 | Upper bound about 125 chars/s, so **under about 78 B/s** before frame overhead. Every request byte costs about 15-25 ms. **Requests must be tiny.** |
| Helper -> host is the GVC code: about 100 B per code, 150 ms dwell | protocol.md, WINDOWS_APP_PLAN.md | About 200-500 B/s in practice. A 60 KB `az` JSON reply takes minutes. **Replies must be projected and compact.** |
| Frame overhead: 8 B frame + 12 B GCM tag | protocol.md section 2 | Fixed cost per frame. Small requests are dominated by it, so stay inside one frame when possible. |
| `HelperServe` runs `handle()` inline. One command runs at a time, and the loop reads nothing else until it returns | session.go `HelperServe` | A slow `az` call blocks the session, and the billboard is amber, so the host cannot type. **Long work must detach into a job.** |
| `-task-timeout` defaults to 2m and cancels the command context | remote.go `cmdHelper` | Sync calls must stay short. Jobs need their own limit. |
| Results are cached by exec ID (64 entries) for idempotent resend | session.go `helperState` | A job **start** is idempotent per exec ID. Polling is naturally safe. |
| Plugin output cap is 64 KB | plugin/run.go | Too big for this traffic. Shell replies default to a few KB. |
| goui has **no third-party dependencies** (go.mod) and uses go 1.22 | go.mod | Do not import godisktalk (go 1.26, SQL drivers, Snowflake SDK). Copy the pure-Go parts and run SQL through .NET in PowerShell. |
| `.env` next to goui.exe loads only `GOUI_*` and `EDGEAI_*` | internal/dotenv | SQL settings use the `GOUI_SQL_<ALIAS>_*` names. No loader change is needed. |
| Exec op byte: values below 0x80; the high bit marks a compact argument | codec.go, argcodec.go | New ops 0x26-0x2B, each with its own compact form. |
| `Pack` flag byte: 0 raw, 1 deflate with `flateDict`; both ends run the same build | codec.go | Flag values 2..n can select extra dictionaries (section 6.4). |

Measure the real rates in Phase 0. The numbers above are estimates from the
defaults.

## 3. What we reuse from godisktalk (`Y:\Documents\clone\godisktalk`)

| godisktalk | Reuse how |
|---|---|
| `internal/sqlx/guard.go` + `guard_test.go`: SELECT-only guard (masking, blocked words across engines, single statement, `XP_`/`SP_`, `NEXT VALUE FOR`) | **Copy** to `internal/shellx/sqlguard.go` with its tests. It is pure Go, with no dependencies. Keep a header comment naming the source file, so fixes can be ported back. |
| `internal/ops/powershell.go`: temp `.ps1` with BOM, `-NoProfile -NonInteractive -ExecutionPolicy Bypass -File`, stdout and stderr pumps, tail caps, kill on timeout | Same approach, plus a Job Object so the whole process tree dies (az starts python). |
| `internal/ops/az.go`: `--only-show-errors`, `-o json`, `winCmdline` quoting for `az.cmd`, login-error detection (`az login`, `AADSTS`) | Keep the login detection and the error tail. **Do not go through cmd.exe** (section 5.3). |
| `internal/ops/argchecks.go` `safeText`: blocks cmd metachars and control chars | Use it for free-text az arguments as defense in depth. |
| `internal/sqlx/run.go`: row and byte caps, value conversion (decimal as text, binary as `base64:`, ISO time), always rollback | Port the **behavior** to the PowerShell/.NET SQL template (section 5.4). |
| `internal/sqlx/hosts.go`: per-host `.env` settings; the `.env` is the allowlist | Same idea, with `GOUI_SQL_<ALIAS>_*` names. |
| Approval-gated `powershell.run` | The helper has no approval inbox. Instead there is an opt-in family, a TTL and an audit log (section 7). |

## 4. Design overview

```
host (goui remote az|adf|sql|ps|job|ctx)              helper (goui helper serve -shell az,adf,sql)
  CLI / MCP args
   -> plan: recipe code + positional params            Executor: ops 0x26..0x2B registered only
      (or az token list / sql text / ps hash)           when the family is enabled
   -> compact Exec (tables, ctx refs, short ids)  ---->  decode -> validate (allowlist, guard)
      Pack picks the best dictionary                    -> run (PowerShell / az python / SQL template)
                                                         -> shape: project, columnar, shorten, budget
  <- render table / json / csv / file           <----  Result: jsonb {cols, rows, more, job...}
     (short ids kept for the next call)                 spool full output to ~/goui/shell/jobs/<id>
```

The three ways to cut bytes:

1. **Say less** (uplink). Recipes are named on the helper and called by code. The
   helper holds context (subscription, resource group, factory, SQL alias), so
   requests leave it out. Times are relative (`24h`). IDs are short (`#a1b2c3d4`).
   Scripts are cached by hash.
2. **Return less** (downlink). Project fields at the source (az `--query`,
   `Select-Object`, SQL columns). Send columns plus rows instead of objects. Trim
   times, GUIDs and messages. Enforce a byte budget, with paging and helper-side
   filters over the spooled result. Offer summary recipes (`adf health`).
3. **Encode better**. Use table codes in the requests, jsonb keys for the new
   fields, and extra deflate dictionaries for PowerShell, SQL and az JSON.

### Size estimates (to confirm in Phase 0)

| Request | Naive | Planned | Notes |
|---|---|---|---|
| Failed runs, last 24 h | `az datafactory pipeline-run query-by-factory --resource-group rg-x --factory-name adf-x --last-updated-after 2026-12-19T00:00:00Z --last-updated-before 2026-12-20T00:00:00Z --filters ...`, about 215 chars, deflate about 120 B | `adf runs -s Failed`: op, id, recipe code, nparams, status enum, about **8 B** | rg and factory come from ctx, `since` defaults to 24h |
| Activity runs of one run | about 200 chars with a 36-char GUID | `adf acts #a1b2c3d4`, about **10 B** | short ID resolved on the helper |
| SQL top rows | `SELECT TOP 20 * FROM dbo.Payments WHERE ...`, about 80 B | recipe `sql top Payments 20`, about 12 B; free SQL with the SQL dictionary, about 50-60 B | alias and db from ctx |

| Reply (50 runs) | Size | At about 300 B/s |
|---|---|---|
| az default JSON (indented, all fields) | about 50-75 KB | 3-4 min, over the cap |
| Projected 6 fields, array of objects | about 7-8 KB | about 25 s |
| Columnar + short IDs + trimmed times + deflate | about 1.5-2 KB | **about 5-7 s** |
| `adf health` summary (per pipeline counts) | about 0.3 KB | about 1 s |

## 5. Helper side: package `internal/shellx`

New package, Windows build tags where needed. It is self-contained so it can be
tested without the link.

### 5.1 Families and registration

| Family | Exec op | Default | What it allows |
|---|---|---|---|
| `az` | 0x27 `ExecAz` | off | One **read-only, allowlisted** az command (5.3) |
| `adf` | 0x29 `ExecRecipe` (adf.* recipes) | off | Built-in ADF recipes (section 9); they expand to az argv and pass the az allowlist |
| `sql` | 0x28 `ExecSQL` + sql.* recipes | off | One guarded SELECT on a configured alias (5.4) |
| `ps` | 0x26 `ExecPS` | off, **high risk** | A free PowerShell script (5.2) |
| (always, when any family is on) | 0x2A `ExecJob`, 0x2B `ExecCtx` | | Job control, context |

Each op is registered on the Executor **only** when its family is enabled. That
keeps the current posture: anything not registered is refused (`ErrOpNotAllowed`).
The helper's hello `Caps` gets bit 1 (value 2), "shell ops present", so the host
can give a clear error ("helper started without -shell") before it types anything.

### 5.2 PowerShell runner (`runner.go`, `ps.go`)

- **Executable:** `-shell-exe` if given, else `pwsh.exe` if `-shell-pwsh`, else
  `powershell.exe` (Windows PowerShell 5.1 ships with Windows). Look it up once
  at start and log the path and version.
- **Invocation:**
  `-NoLogo -NoProfile -NonInteractive -ExecutionPolicy Bypass -File <tmp>.ps1`.
  - The temp folder is per user (`%LOCALAPPDATA%\goui\shell\tmp`). The file is
    written UTF-8 with a BOM (5.1 needs it) and deleted afterwards.
  - Fallback when a GPO blocks script files (MachinePolicy `AllSigned` or
    `Restricted`): `-EncodedCommand` (UTF-16LE base64; the limit is the 32K
    command line). Phase 0 checks which one works.
- **Prelude** (put in front of every script):
  ```powershell
  $ErrorActionPreference = 'Stop'; $ProgressPreference = 'SilentlyContinue'
  $InformationPreference = 'SilentlyContinue'; $WarningPreference = 'SilentlyContinue'
  [Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false
  $OutputEncoding = [Console]::OutputEncoding
  $P = if ($env:GOUI_P) { $env:GOUI_P | ConvertFrom-Json } else { $null }   # parameters
  ```
- **Parameters are never string-interpolated into script text.** They go in as
  JSON in the `GOUI_P` environment variable (or on stdin when larger than 16 KB),
  so a value cannot inject PowerShell. Recipe templates read `$P.name`.
- **Output modes** (chosen per call; the wrapper adds the formatter):
  - `text`: `& { <script> } | Out-String -Width 240`. The helper then trims
    trailing spaces, turns CRLF into LF, collapses runs of blank lines and strips
    ANSI escapes.
  - `table`: `& { <script> } | Select-Object <cols?> | ConvertTo-Csv -NoTypeInformation`.
    The helper parses the CSV into columnar form (5.6). CSV is faster and flatter
    than `ConvertTo-Json` in 5.1 (no depth problems).
  - `json`: `ConvertTo-Json -Compress -Depth <d>` (default 4), for nested results.
- **Process control:**
  - Hidden window (`CREATE_NO_WINDOW`; `hide()` already exists in
    `plugin/sysproc_windows.go`).
  - stdin closed (`NonInteractive` plus EOF, so a prompt fails instead of
    hanging).
  - **Job Object** with `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`: on timeout or
    cancel, close the job and the whole tree dies (powershell, cmd, az python).
    Put it in `internal/shellx/procjob_windows.go`; the plugin runner can adopt it
    later.
- **Caps:** stdout keeps the head plus the tail up to `-shell-spool-max` (default
  50 MB) in the spool file. What goes on the wire is set by the budget (5.6).
  stderr keeps the last 8 KB, and only its first 3 lines go on the wire with an
  error.
- **Exit:** non-zero exit or a terminating error gives `ok=false`,
  `{exit, err: first lines}`. stdout may still be fetched from the job.
- **Persistent worker (Phase 3):** one long-lived `powershell.exe` running a small
  loop script. It reads length-prefixed requests on stdin and runs each in a fresh
  `[scriptblock]` in the same runspace, so loaded modules and `Az` contexts stay.
  This saves the 0.5-1.5 s start per call. The worker is restarted on timeout or
  crash. Free scripts (`ps` family) **never** share the worker with recipes, so a
  script cannot redefine a function a recipe uses.

### 5.3 Azure CLI (`az.go`)

- **Do not run `az.cmd` through cmd.exe, and do not call az from PowerShell 5.1.**
  cmd metachars in values, and 5.1's native-argument quoting, both break JMESPath
  `--query` strings that contain quotes. Instead, find the CLI's own Python:
  `az.cmd` lives in `...\CLI2\wbin\`. Run `...\CLI2\python.exe -IBm azure.cli <argv...>`
  directly with an argv array (that is what `az.cmd` does). Fall back to `az.cmd`
  with godisktalk's `winCmdline` + `safeText` when the layout differs.
  `-az-exe` overrides the path.
- **Environment for every az run:**
  `AZURE_CORE_COLLECT_TELEMETRY=false`, `AZURE_CORE_ONLY_SHOW_ERRORS=true`,
  `AZURE_CORE_NO_COLOR=true`, `AZURE_EXTENSION_USE_DYNAMIC_INSTALL=no` (otherwise
  a missing `datafactory` extension asks to be installed and hangs),
  `PYTHONIOENCODING=utf-8`. The helper always appends `-o json` and
  `--only-show-errors`. It refuses `-o`/`--output` from the host; the output
  format belongs to the helper.
- **Allowlist** (helper-enforced, like plugin manifests). Write it as data in
  `az_rules.go` (or a JSON manifest in the same format as plugins) so it can be
  reviewed in one place:
  - Allowed groups and verbs, read only:
    `account show|list`,
    `group list|show`,
    `resource list|show`,
    `datafactory list|show`,
    `datafactory pipeline list|show`,
    `datafactory pipeline-run show|query-by-factory`,
    `datafactory activity-run query-by-pipeline-run`,
    `datafactory trigger list|show|query-by-factory`,
    `datafactory trigger-run query-by-factory`,
    `datafactory dataset list|show`,
    `datafactory linked-service list|show`,
    `datafactory integration-runtime list|show|get-status|get-monitoring-data`,
    `datafactory data-flow list|show`,
    `monitor activity-log list`,
    `sql server list|show`, `sql db list|show`,
    `storage account list|show` (only these: no `keys`).
  - **Denied everywhere,** even if a later rule would allow it:
    `account get-access-token` (token exfiltration), `rest` (arbitrary HTTP,
    including writes), `login`, `logout`, `configure`, `extension`, `upgrade`,
    `keyvault` (all), `ad` (all), `role` (all), and any verb or word matching
    `key|keys|secret|token|credential|password|connection-string|sas|list-keys|regenerate`.
  - Blocked flags: `--debug` (it can print request details),
    `--output`/`-o` (the helper sets it), `--subscription` only through ctx or a
    plain value (no `@file`), and any argument starting with `@` (az reads files
    from `@path`).
  - Write verbs (`create`, `update`, `delete`, `start`, `stop`, `cancel`,
    `create-run`, `rerun`, `set`) are refused with a clear message.
    `adf:run` (section 7) is the **only** planned exception, and it is not in
    Phase 1-3.
- **JMESPath** `--query` is allowed: it is read-only and the best uplink saving.
  Length is capped at 512.
- **Errors:** keep godisktalk's mapping. `az login` / `AADSTS` gives
  `{err:"az not logged in on the remote (run az login there)"}`, with no token
  text. Otherwise send the last 3 non-empty stderr lines, each cut to 200 chars.

### 5.4 SQL (`sqlguard.go`, `sql.go`)

- **Guard:** the copied `ValidateSelect` (ReadOnly mode only; leave `ReadWrite`
  out of the copy). Run it on the helper **before** anything starts. The host
  also runs it, to fail fast without typing.
- **Execution:** a built-in PowerShell template using .NET
  `System.Data.SqlClient` (in the box with Windows PowerShell 5.1 / .NET
  Framework). No Go driver, so goui stays free of dependencies.
  - Connection string: `Server=...;Database=...;ApplicationIntent=ReadOnly;Encrypt=True;TrustServerCertificate=<from env>;Application Name=goui-readonly;Connect Timeout=15`.
  - `BeginTransaction()`, run the command, **always `Rollback()`**, never commit
    (same as godisktalk). `CommandTimeout` comes from the call (default 60 s,
    at most `-shell-job-timeout`).
  - The query text and parameters arrive in `GOUI_P` (JSON), never in script
    text. Parameters are added as `SqlParameter` (`@p1..@pN`), scalars only, at
    most 100.
  - Reader loop: stop at `max_rows` or the spool byte cap. Values: `DBNull` to
    null, `DateTime` to ISO seconds (`yyyy-MM-ddTHH:mm:ss`, keep fractions only
    when non-zero), `decimal` to invariant text, `byte[]` to `base64:` (cut to
    64 B), `Guid` to text. The output is the CSV-like column form the helper
    parses (or tab-separated with escaping), which is cheaper than JSON in 5.1.
- **Hosts (the allowlist):** the `.env` next to goui.exe on the remote holds
  ```dotenv
  GOUI_SQL_RPT_SERVER=sqlprod01.corp.local       # alias "rpt"
  GOUI_SQL_RPT_DATABASE=Reporting                # default db
  GOUI_SQL_RPT_AUTH=windows                      # windows | aad | sql
  GOUI_SQL_RPT_TRUST_CERT=no
  # only for AUTH=sql (avoid if possible):
  GOUI_SQL_RPT_USER=...
  GOUI_SQL_RPT_PASSWORD=...
  ```
  The alias (`rpt`) is what the host sends: short on the wire, and the server
  name never crosses the link. An unknown alias is refused with the list of
  configured aliases.
- **Auth, in order of preference:**
  1. `windows`: `Integrated Security=SSPI` as the remote user. No secret is
     stored.
  2. `aad` (Azure SQL): the helper gets a token itself with
     `az account get-access-token --resource https://database.windows.net/`
     (internal call, **not** reachable through the az allowlist). It keeps the
     token in memory until 5 min before `expiresOn` and passes it to the
     template in an environment variable, which sets `SqlConnection.AccessToken`.
     The token is never logged or sent.
  3. `sql`: the password goes to the child **only** as an environment variable,
     never in script text, the command line, logs or the wire.
- **SQL recipes** (section 9) build their SQL from fixed templates. Identifiers
  must match `^[A-Za-z_][A-Za-z0-9_ $#@.-]{0,127}$`, are split on `.` and wrapped
  in `[...]` with `]` doubled, and the resulting SQL passes the guard again.

### 5.5 Context (`ctx.go`)

Values the host would otherwise send on every call. They are kept on the helper
in memory and in `~/goui/shell/ctx.json`, so they survive helper restarts.

| Key | Code | Meaning |
|---|---|---|
| `sub` | 1 | subscription (ID or name), adds `--subscription` |
| `rg` | 2 | resource group |
| `df` | 3 | data factory name |
| `sql` | 4 | SQL alias |
| `db` | 5 | SQL database (overrides the alias default) |
| `tz` | 6 | display time zone for rendered times (default UTC) |
| `user:<name>` | literal | free variables, referenced as `@name` in az tokens |

- `ctx set rg=X df=Y` checks the values with `safeText` (and the alias against
  `.env`). `ctx show` returns all keys, about 100 B. `ctx unset k`.
- A recipe declares what it `needs` (for example `rg`, `df`). A missing one
  gives `{err:"ctx df is not set", need:["df"]}`.
- **Short IDs:** each reply that contains GUID-like IDs (runId, activityRunId)
  sends only the first 8 hex chars, `#a1b2c3d4`. The helper keeps a map from
  short to full ID (the last 5000, saved in `ctx.json`). Later requests may send
  `#a1b2c3d4` in place of the full ID, and the helper expands it. If two IDs
  share a prefix, the helper refuses and asks for a longer prefix. The host can
  ask for full IDs with `-full-ids`.

### 5.6 Shaping the result (`table.go`)

Every shell reply is one JSON document (jsonb-encoded on the wire), shaped like
this:

```json
{"cols":["pipeline","status","start","s","run","msg"],
 "rows":[["ingest_daily","Failed","12-19T03:12:44",184,"#a1b2c3d4","Copy failed: ..."]],
 "n":50,"more":true,"job":7,"ms":2140}
```

- **Columnar:** keys appear once, in `cols`. Text mode uses `{"text":"...","more":..}`.
- **Projection at the source:** az `--query`, recipe columns, PS `Select-Object`.
  Then, on the helper, `-cols a,b` can pick a subset of columns of the spooled
  result.
- **Shortening** (on by default, `-raw` turns it off; the spool keeps the full
  values):
  - ISO times to `MM-ddTHH:mm:ss` when every row has the same year (the year goes
    in `"y":2026`). Fractions and `Z` are dropped; `"tz":"Z"` goes once.
  - `durationInMs` to whole seconds in column `s`.
  - GUIDs to short IDs (5.5).
  - Text cells cut to `-cell` runes (default 160) with `…`.
  - ARM resource IDs (`/subscriptions/.../providers/...`) to their last segment.
- **Budget:** `max_bytes` (default `-shell-max-bytes` 6 KB, measured on the
  JSON before jsonb and deflate) and `max_rows` (default 200). The helper sends
  whole rows until the budget is used, then sets `"more":true` and `"n"` (the
  total). The rest stays in the spool for `job page`.
- **Summary mode** (`-sum col[,col]`): the helper groups and counts, for example
  status counts per pipeline, and sends only the counts.
- **Changed-only mode** (Phase 3, `-changed`): for a recipe called again with the
  same parameters, send only rows whose key (recipe `key` column) is new or whose
  values differ since the last call. Useful for watching runs.

### 5.7 Jobs (`jobs.go`)

- **Wait or detach:** every az, sql, recipe and ps call carries `wait` (default
  `-shell-wait` 15 s, at most `-task-timeout` minus 10 s). The handler starts the
  work in a goroutine and waits up to `wait`:
  - done in time: the reply is the result, with `job` set so it can be paged;
  - not done: the reply is `{"job":7,"state":"run","ms":15000}`, and the handler
    returns. The billboard leaves amber, the session stays usable, and the work
    goes on.
- **Store:** `~/goui/shell/jobs/<id>/` holds `meta.json` (family, recipe or verb,
  params hash, state, exit, start and end, byte counts) and `out` (the full
  stdout, or the parsed table as JSONL). IDs are small integers, persisted, and
  wrap at 65535. Retention `-shell-keep` 24 h, total cap 500 MB, oldest removed
  first.
- **Limits:** `-shell-jobs` 2 running at once (more are queued, state `wait`).
  `-shell-job-timeout` 30m kills the Job Object.
- **Job ops** (`ExecJob`): `list` (last 20: id, state, verb, age, rows), `status id`,
  `page id from [n]`, `get id -cols -where col=val|col~sub -sort col[-] -limit n -sum col`
  (filters over the spool, **without rerunning**), `cancel id`, `drop id`.
- Jobs survive the end of a host session and a new knock. A helper restart
  marks running jobs `lost`.

### 5.8 Audit log (`audit.go`)

`~/goui/shell/audit.jsonl` on the remote, one line per call:
`{t, conn (4 hex), op, family, recipe|verb, args_sha256, script_sha256?, sql_sha256?, job, exit, ms, rows, bytes_out}`.

- No result data and no credentials.
- Argument values are hashed by default. `-shell-audit full` also stores the az
  argv, the SQL text and the script text (decide with compliance; section 13).
- The file rotates at 10 MB to `.1`. The existing rule stays: the helper console
  log never shows arguments.

## 6. Wire format

### 6.1 Opcodes (`internal/rdpbridge/ops.go`)

```go
ExecPS     uint8 = 0x26 // free PowerShell script (family ps)
ExecAz     uint8 = 0x27 // one allowlisted az command (family az)
ExecSQL    uint8 = 0x28 // one guarded SELECT (family sql)
ExecRecipe uint8 = 0x29 // a named recipe with positional params (families adf, sql, az)
ExecJob    uint8 = 0x2A // job list/status/page/get/cancel/drop
ExecCtx    uint8 = 0x2B // context show/set/unset
```

Each op has a JSON argument (the readable fallback, like the existing ops) **and**
a compact form, chosen by `compactArg`/`expandArg` (put it in a new
`shellcodec.go` next to `argcodec.go`; same rules: append-only tables, verified
round trip, used only when it is shorter).

### 6.2 Common options block

Every shell op except `ExecCtx` starts its compact form with:

```
flags  byte   bit0 has wait, bit1 has max_bytes, bit2 has max_rows, bit3 raw,
              bit4 text mode, bit5 json mode, bit6 has cols, bit7 has more options
[wait      uvarint seconds]
[max_bytes uvarint, in 256 B units]
[max_rows  uvarint]
[cols      uvarint count, then each as str]
[more      uvarint bitset: full-ids, changed, sum(+str), cell(+uvarint)]
```

With all defaults this is **1 byte** (`0x00`).

### 6.3 Per-op compact layouts

```
ExecRecipe: opts | recipe code (uvarint; 0 = name follows as str) | nparams uvarint |
            params in the recipe's declared order, each typed by the recipe:
              dur   -> uvarint minutes (24h = 1440: 2 bytes)
              enum  -> 1 byte index into the recipe's values (0 = unset)
              int   -> uvarint
              id    -> 4 bytes (short ID) | 0xFF + str (full)
              name  -> str (with table code when it is a known word)
            trailing unset params are omitted
ExecAz:     opts | ntokens uvarint | tokens:
              1..0xFC  code from AzWords (groups, verbs, flags, common values)
              0xFD     ctx ref + ctx key code         (e.g. --resource-group @rg)
              0xFE     short ID (4 bytes)
              0xFF     literal str
ExecSQL:    opts | alias str (0 len = ctx sql) | db str (0 len = ctx/default) |
            nparams uvarint, params (type byte + value) | query str
ExecPS:     opts | mode byte (0 inline, 1 by hash, 2 inline+keep) |
            [hash 8 bytes] | [script str] | nparams, (name str, value str)...
ExecJob:    sub byte (1 list, 2 status, 3 page, 4 get, 5 cancel, 6 drop) |
            job uvarint | sub-specific fields (page: from, n; get: where/sort/limit/sum)
ExecCtx:    sub byte (1 show, 2 set, 3 unset) | npairs | (key code | 0xFF+name, value str)
```

`AzWords` (append-only, at most 252): `datafactory`, `pipeline`, `pipeline-run`,
`activity-run`, `trigger`, `trigger-run`, `dataset`, `linked-service`,
`integration-runtime`, `data-flow`, `list`, `show`, `query-by-factory`,
`query-by-pipeline-run`, `get-status`, `get-monitoring-data`, `account`, `group`,
`resource`, `monitor`, `activity-log`, `sql`, `server`, `db`, `storage`,
`--resource-group`, `-g`, `--factory-name`, `--name`, `-n`, `--pipeline-name`,
`--run-id`, `--last-updated-after`, `--last-updated-before`, `--filters`,
`--query`, `--subscription`, `--top`, `--resource-type`, `operand=Status`,
`operator=Equals`, `operand=PipelineName`, `values=Failed`, `values=Succeeded`,
`values=InProgress`, `Failed`, `Succeeded`, `InProgress`, `Cancelled`, `Queued`, ...

### 6.4 More deflate dictionaries (`codec.go`)

`Pack` today tries one dictionary. Change it to try every dictionary and keep the
smallest result, with the flag byte naming the dictionary:

| Flag | Dictionary | Content |
|---|---|---|
| 0 | none (raw) | |
| 1 | `flateDict` (as today) | |
| 2 | `dictPS` | common cmdlets and syntax: `Get-ChildItem`, `Select-Object`, `Where-Object {$_.`, `ForEach-Object`, `Sort-Object -Descending`, `Measure-Object`, `ConvertTo-Json -Depth`, `Get-Content -Tail`, `-ErrorAction SilentlyContinue`, `Get-AzDataFactoryV2PipelineRun`, `Invoke-Sqlcmd`, ... |
| 3 | `dictSQL` | `SELECT TOP`, ` FROM `, ` WHERE `, ` ORDER BY `, ` GROUP BY `, `COUNT(*)`, `WITH (NOLOCK)`, `INFORMATION_SCHEMA.COLUMNS`, `sys.tables`, `CAST(`, `DATEADD(day,`, `GETUTCDATE()`, ` AND `, ` IS NULL`, ... |
| 4 | `dictAzJSON` | for replies: `pipelineName`, `runId`, `runStart`, `runEnd`, `durationInMs`, `activityName`, `activityType`, `Succeeded`, `Failed`, `InProgress`, `Microsoft.DataFactory/factories`, ... |

Trying all of them costs microseconds per message. Both ends run the same build,
so there is no compatibility concern; tests pin round trips for each flag.

### 6.5 jsonb tables (`internal/jsonb`)

Append to `KeyTable`: `cols`, `rows`, `n`, `more`, `job`, `state`, `ms`, `exit`,
`err`, `need`, `y`, `tz`, `s`, `run`, `pipeline`, `activity`, `msg`, `start`,
`end`, `rg`, `df`, `sub`, `sql`, `db`, `alias`, `host`, `rows_total`, `bytes`,
`hash`, `recipe`, `verb`, `age`, `stdout`, `stderr`, `text`.

Append to `ValueTable`: `Succeeded`, `Failed`, `InProgress`, `Cancelled`,
`Queued`, `Cancelling`, `run`, `done`, `lost`, `wait`, `Started`, `Stopped`,
`ScheduleTrigger`, `TumblingWindowTrigger`, `BlobEventsTrigger`, `Copy`,
`ExecutePipeline`, `ExecuteDataFlow`, `Lookup`, `ForEach`, `IfCondition`,
`SqlServerStoredProcedure`, `DatabricksNotebook`, `WebActivity`, `Wait`,
`SetVariable`, `GetMetadata`.

### 6.6 Script cache by hash (Phase 3)

- The host computes `sha256(script)[:8]` and sends mode 1 (by hash).
- The helper looks in `~/goui/shell/scripts/<hex>.ps1`. On a miss it replies
  `ok=false, {"err":"need-script","hash":...}`. The host resends at once with
  mode 2 (inline + keep). That costs one extra round trip only the first time.
- The host keeps `~/goui/shell/sent.json` (per link-key fingerprint) to skip the
  probe for hashes it has already sent.
- With parameters in `GOUI_P`, the script body stays constant, so the hash hits
  across calls.

## 7. Security model

Read with remote-link.md "Security notes". This is a regulated environment;
treat each item as a requirement.

1. **Default off.** `goui helper serve` without `-shell` registers none of the
   new ops.
2. **Families are explicit:** `-shell az,adf,sql` (read-only families).
   `-shell ...,ps` adds free scripts. Starting with `ps` prints a warning on the
   console and the billboard `-debug` line, and logs it.
3. **`ps` is full trust.** Whoever holds the link key can run any code as the
   remote user. A deny list of cmdlets would be easy to get around, so we do not
   pretend to have one. To limit the risk:
   - `-shell-ps-ttl` (default 60m): the `ps` family turns itself off this long
     after helper start (0 = never; it needs an explicit value).
   - optional `-shell-ps-clm`: the prelude sets
     `$ExecutionContext.SessionState.LanguageMode = 'ConstrainedLanguage'` (one
     way) for free scripts. Recipes are unaffected (separate process or worker).
   - audit (5.8) records the hash of every script, and the full text with
     `-shell-audit full`.
4. **az read-only** by allowlist (5.3). Tokens, keys, secrets, `rest`, `login`,
   `--debug` and `@file` are all refused. Use an identity with **Reader / Data
   Factory Reader** RBAC on the remote, so a bug in the allowlist cannot write.
5. **SQL read-only** in four layers: guard, read-only intent, always rollback,
   and a **read-only login** (the real boundary, as godisktalk says).
6. **No secrets on the wire or in logs.** SQL passwords and AAD tokens go to
   child processes through environment variables only. az tokens never leave the
   helper. Error text is filtered: drop any line that contains `Bearer `,
   `Password=`, `AccessToken` or `sig=`.
7. **Data leaving the remote.** Query results can contain customer or financial
   data, and they end up on the host PC (terminal, MCP client, files).
   - Default caps are small (6 KB, 200 rows).
   - `-shell-redact` (default **on**): masks card-number-like digit runs (13-19
     digits passing Luhn) to `****1234`, and e-mail addresses to `a***@domain`, in
     SQL and ps output before it is sent. The spool on the remote keeps the
     original.
   - Host files go under `%LOCALAPPDATA%\goui\shell\` with user-only ACLs and a
     retention setting.
   - **Needs compliance sign-off before use on production data** (section 13).
8. **Writes, behind a person.** Done for `adf.rerun` (from the failed activity or from
   the start) and `adf.cancel`, with `-shell-adf-write` (off by default), REST only, and a
   two-step preview + one-time confirm token instead of a billboard button (a person, or a
   model told to ask the user, reads the preview and repeats the call with the token; see
   shell.md). `trigger start|stop` and other writes are not built.
9. The helper refuses shell ops while the session is locked (the existing rule),
   and **Insert x5** still stops everything. On exit the helper closes all Job
   Objects, so no PowerShell or az process is left behind.

## 8. Host side

### 8.1 CLI (`cmd/goui/remote_shell.go`, planned in `remote_plan.go`)

```
goui remote ctx show | set rg=... df=... sub=... sql=rpt db=... | unset df
goui remote adf factories | pipelines | pipeline <name> | runs [-since 24h] [-s Failed] [-p name]
                | run <#id> | acts <#id> [-s Failed] | triggers | trigger-runs [-since 24h]
                | linked | datasets | ir | health [-since 24h]
goui remote az [opts] -- datafactory pipeline list -g @rg --factory-name @df --query "[].name"
goui remote sql [-a rpt] [-db X] "SELECT TOP 20 ..."   | sql -f query.sql
goui remote sql hosts | dbs | tables [-like pay%] | cols <table> | count <table> | top <table> [n]
goui remote ps -c "Get-Service | ? Status -eq Running" [-as text|table|json]
goui remote ps -f script.ps1 [-p name=value ...]
goui remote job list | status <id> | wait <id> | page <id> [-from N] | get <id> [-cols ...] [-where ...] [-sum col] | cancel <id> | drop <id>
```

Common options: `-wait 15s`, `-max-bytes 6k`, `-max-rows 200`, `-cols a,b`, `-raw`,
`-full-ids`, `-json`, `-csv`, `-o file`, `-follow` (wait for a detached job and
print it), plus the existing `-timeout`, `-direct`, `-stats`.

- **Rendering:** an aligned text table by default (the year and time zone from the
  reply are put back for display), `-json` for the reply as JSON, `-csv` for CSV.
  `-o` writes the file and prints a one-line summary.
- **Following a job** (`-follow`, the default for `job wait`): poll `job status`
  every 3 s, then 5 s, then 10 s (each poll is about 6 B up and 15 B down), then
  page until done. Through the hub, **each poll is its own hub request**, so the
  FIFO hub is not held for minutes.
- **Validation before typing:** SQL guard, az allowlist (the same code, run on the
  host), the recipe parameter types, and a ctx check against the host's cached
  `ctx show` (refreshed when older than 10 min). A refusal on the host costs no
  link time. The helper checks everything again regardless.
- **Size preview:** with `-stats`, print the encoded request size and the time it
  will take to type, so tuning is visible.

### 8.2 MCP tools (`internal/mcp/remote_shell.go`)

Same pattern as `goui_remote_edge` (they run `goui remote ...`, so the hub and the
helper's allowlist are the same):

| Tool | Input |
|---|---|
| `goui_remote_adf` | `verb` (enum of the ADF recipes), `params` object, `options` |
| `goui_remote_az` | `args` array (allowlisted az argv), `query`, `options` |
| `goui_remote_sql` | `query` or `recipe`+`params`, `alias`, `db`, `options` |
| `goui_remote_ps` | `script`, `params`, `as`; described as needing the helper's `ps` family |
| `goui_remote_job` | `action`, `job`, `options` |
| `goui_remote_ctx` | `action`, `values` |

For MCP, return the **columnar JSON as is** (fewest tokens), plus `more` and
`job`, so the model can page or filter instead of asking for everything.
Descriptions tell the model to prefer recipes, `-sum` and `job get` filters over
pulling more rows.

## 9. Built-in recipes

Built-in recipes are compiled in (`recipes_builtin.go`, embedded JSON). More can
be added as JSON files in `recipes\` next to goui.exe or in `~/goui/recipes`, in
the same way as plugin manifests. File recipes are called by name (a literal on
the wire). A file recipe of kind `ps` needs the `ps` family.

### 9.1 Recipe format

```json
{
  "name": "adf.runs",
  "kind": "az",
  "needs": ["rg", "df"],
  "params": [
    {"name": "since",    "type": "dur",  "default": "24h", "max": "720h"},
    {"name": "status",   "type": "enum", "values": ["Succeeded","Failed","InProgress","Cancelled","Queued"]},
    {"name": "pipeline", "type": "name"}
  ],
  "argv": ["datafactory","pipeline-run","query-by-factory","-g","{rg}","--factory-name","{df}",
           "--last-updated-after","{since.from}","--last-updated-before","{now}"],
  "when": {
    "status":   ["--filters","operand=Status","operator=Equals","values={status}"],
    "pipeline": ["--filters","operand=PipelineName","operator=Equals","values={pipeline}"]
  },
  "query": "value[].{pipeline:pipelineName,status:status,start:runStart,s:durationInMs,run:runId,msg:message}",
  "table": {"key": "run", "ids": ["run"], "times": ["start"], "ms_to_s": ["s"], "cell": {"msg": 160}},
  "sort": "-start"
}
```

The expanded argv must pass the az allowlist; the recipe is no way around it.
`{since.from}` is `now - since` in UTC ISO, computed on the helper clock.

### 9.2 ADF recipes (Phase 2)

| Recipe | az command (`datafactory` extension) | Columns |
|---|---|---|
| `adf.factories` | `datafactory list [-g]` | name, rg, location |
| `adf.pipelines` | `datafactory pipeline list -g --factory-name` | name, folder, activities (count), params (names) |
| `adf.pipeline <name>` | `datafactory pipeline show ...` | one row per activity: name, type, depends_on, (linked service / dataset when present) |
| `adf.runs [since] [status] [pipeline]` | `pipeline-run query-by-factory ...` | pipeline, status, start, s, run, msg |
| `adf.run <id>` | `pipeline-run show --run-id` | key/value rows: status, start, end, s, invokedBy, parameters (cut), msg |
| `adf.acts <id> [status]` | `activity-run query-by-pipeline-run --run-id ... --last-updated-after/before` (window from the run's start and end, ±1 h) | activity, type, status, start, s, err |
| `adf.triggers` | `trigger list` | name, type, state (runtimeState) |
| `adf.trigger-runs [since]` | `trigger-run query-by-factory` | trigger, status, time, run (triggered pipeline runs) |
| `adf.linked` | `linked-service list` | name, type, ir (connectVia) |
| `adf.datasets` | `dataset list` | name, type, linked |
| `adf.ir` | `integration-runtime list` (+ `get-status` per self-hosted IR, Phase 3) | name, type, state |
| `adf.health [since]` | `adf.runs`, then a helper-side group | pipeline, ok, failed, running, last_fail (time), last_msg |

**Verify in Phase 0** on the real CLI version: the exact JMESPath paths (whether
`pipeline list` flattens `properties`), the `--filters` shorthand syntax and
whether `--filters` can repeat, and continuation tokens. `query-by-factory`
returns pages through `continuationToken`; the recipe loops until there are no
more rows or the spool cap is reached, and the budget applies to what is sent.

### 9.3 SQL recipes (Phase 2)

| Recipe | SQL (identifiers bracketed and validated) |
|---|---|
| `sql.hosts` | none: lists the configured aliases and their default db (no server names, unless `-v`) |
| `sql.dbs` | `SELECT name, state_desc FROM sys.databases ORDER BY name` |
| `sql.tables [like]` | `SELECT TABLE_SCHEMA s, TABLE_NAME t, TABLE_TYPE k FROM INFORMATION_SCHEMA.TABLES WHERE TABLE_NAME LIKE @p1 ORDER BY 1,2` |
| `sql.cols <table>` | `INFORMATION_SCHEMA.COLUMNS`: name, type(len), nullable, ordinal |
| `sql.count <table>` | `SELECT SUM(p.rows) FROM sys.partitions p JOIN sys.tables t ... WHERE p.index_id IN (0,1)` (fast, approximate) |
| `sql.top <table> [n]` | `SELECT TOP (@p1) * FROM [s].[t]` |

## 10. Phases and tasks

### Phase 0: facts on the remote (no code merged)
- [ ] Measure the real uplink and downlink B/s with `-stats` on a 2 KB `teams
      read` and a 200 B request; record them in metrics-and-tuning.md.
- [ ] On the remote: PowerShell version, `LanguageMode`, effective execution
      policy (`Get-ExecutionPolicy -List`), whether `-File` from `%LOCALAPPDATA%`
      runs, and whether `pwsh` exists.
- [ ] `az version`; the `datafactory` extension is installed; `az account show`
      works (who is logged in, which RBAC role); the CLI2 layout (`python.exe`
      next to `wbin`); the cold time of `az datafactory pipeline list`.
- [ ] Save the real JSON shape (field names only, **no data**) of `pipeline list`,
      `pipeline-run query-by-factory` and `activity-run query-by-pipeline-run`,
      and fix the recipe JMESPath.
- [ ] SQL: which servers, which auth (`windows`/`aad`/`sql`), whether a read-only
      login exists, and that `System.Data.SqlClient` connects from 5.1.
- [ ] Compliance answers for section 13.

### Phase 1: native runner, az, ctx, synchronous results
- [x] `internal/shellx`: runner (exec, Job Object kill tree, hidden window, env,
      caps), PS prelude and output modes, CSV to columnar, text cleanup.
- [x] az: locate python, the argv runner, the allowlist (data + tests), error
      mapping.
- [x] ctx store and short IDs.
- [x] Result shaping: columnar, shortening, budget, `more` (no jobs yet: a call
      longer than `-task-timeout` fails cleanly).
- [x] Ops 0x26 (`ps`), 0x27 (`az`), 0x2B (`ctx`) with JSON arguments first;
      compact forms for `az` and `ctx`; jsonb key additions.
- [x] Helper flags: `-shell`, `-shell-exe`, `-az-exe`, `-shell-max-bytes`,
      `-shell-max-rows`, `-shell-ps-ttl`, `-shell-audit`, `-shell-redact`; hello
      Caps bit.
- [x] Audit log.
- [x] Host: `goui remote az|ps|ctx`, rendering, host-side validation.
- [ ] Done when `goui remote az -- datafactory pipeline list -g @rg --factory-name @df --query "[].name"`
      works through the hub in under 10 s end to end, and every case in the
      allowlist test table passes.

Phase 1 status: code and tests done; the "done when" check (under 10 s through
the hub, on the real remote) is **not** verified yet.

Deviations from the plan as written:
- No jobs and no `wait`: a call longer than `-task-timeout` fails cleanly.
  Op codes 0x28 (SQL), 0x29 (recipes) and 0x2A (jobs) are reserved only.
- `-shell` accepts `az` and `ps`; `adf` and `sql` are refused as "planned for
  phase 2".
- Redaction applies to `ps` results only; `az` output is not redacted.
- `ps` has no compact form (JSON plus deflate); `az` and `ctx` do.
- The az word table (`cAzWords`) is about 60 words, smaller than planned;
  it is append-only and can grow.
- The ctx keys `sql`, `db` and `tz` are stored but not used yet.
- `-shell-pwsh` (PowerShell 7 path) was added as a helper flag.
- MCP tools are not added (Phase 2; added later, see the status above).

### Phase 2: ADF and SQL recipes, jobs
Step 2d (done): the six MCP tools.
Step 2c (done): jobs (`internal/shellx/jobs.go`), op 0x2A, `goui remote job`, `-wait` on every
call, helper flags `-shell-wait/-shell-jobs/-shell-job-timeout/-shell-keep`.
Step 2b (done): the sql family (`internal/shellx/sql*.go`), op 0x28 with a compact form,
`goui remote sql` and the `sql.*` recipes. The template uses the guard copied from godisktalk,
read-only intent, a rolled-back transaction, aliases from `GOUI_SQL_<ALIAS>_*`, and the three
auth modes. Deviations: the `-shell-job-timeout` is not there (no jobs yet); `sql` recipes are
Go code. Not verified against a real SQL Server.
Step 2a (done): built-in ADF recipes in Go (`internal/shellx/recipes.go`), op 0x29
with its compact form, `goui remote adf|recipe`. Deviations: recipes are Go code,
not JSON; file recipes are not implemented yet; `kind: ps` recipes neither. The
field names are untested against a real factory (the datafactory extension is not
installed on the development machine).
- [x] Recipe engine (built-in) and op 0x29 with its compact form. (File recipes: open.)
- [x] ADF recipes (9.2), including paging with `continuationToken` and
      `adf.health`.
- [x] SQL: copy the guard and its tests, the PS/.NET template, the
      `GOUI_SQL_<ALIAS>_*` settings, the three auth modes, op 0x28 and the SQL
      recipes, redaction.
- [x] Jobs: wait-or-detach, the spool, retention, `job` op 0x2A, hub-friendly polling
      (`job get -wait`). Deviation: no `-follow` flag on the host (`job get -wait 90` is the
      same with one round trip); results are stored as the shaped reply (256 KB / 5000 rows),
      not as the full unbounded output.
- [x] MCP tools (`internal/mcp/remote_shell.go`): adf, az, sql, ps, job, ctx; they run `goui remote <sub> -json`.
- [ ] Done when `adf runs -s Failed` (50 runs) comes back in under 10 s and
      `adf acts #id` works from a short ID. `sql top` honors caps and redaction. A
      2-minute query detaches and is fetched with `job wait`.

### Phase 3: speed and compression
- [x] `Pack` with several dictionaries (6.4) and the dictionaries themselves (`internal/rdpbridge/dicts.go`; flags 2 PS, 3 SQL, 4 az/ADF).
- [x] Script cache by hash (6.6), `internal/shellx/scriptcache.go`, `cmd/goui/scriptcache.go`. Deviation:
      memory only (no `scripts\<hex>.ps1` on disk, so nothing sent is stored and the audit stays
      hashes only) and no `sent.json` on the host: the hub keeps the set in memory and the
      `need-script` retry covers a restarted helper. 285-byte script: 158 B first call, 45 B repeat.
- [x] Persistent PowerShell worker (5.2): **evaluated, not built.** The recipes run through az
      and REST (no PowerShell), the sql family starts PowerShell once per call at about 0.3 s, and
      a long-lived runspace would keep database and Az sessions and tokens alive between calls,
      which weakens the "nothing stays in memory but the ARM token" model. Revisit if a recipe
      needs `Az` modules.
- [x] ADF fast path (`internal/shellx/arm.go`): the helper takes an ARM token (asked from
      az internally, kept in memory, refreshed 5 min before expiry) and calls the ADF
      REST API directly from Go (api-version 2018-06-01) for factories, the lists,
      `pipeline show`, `pipeline-run show`, `queryPipelineRuns`, `queryActivityruns` and
      `queryTriggerRuns`. Same recipe interface and output; any error falls back to az
      (so a missing token or a 403 costs one wasted call, not a failure). Switch off with
      `-shell-adf-rest=false`. The audit record carries `via: rest`. No az `datafactory`
      extension is needed on this path. Checked live against the signed-in az: token,
      subscription lookup and the factories list work (the default subscription has no
      factory, so the run shapes are still only tested against synthetic data).
- [x] `-changed` mode (`internal/shellx/changed.go`, `-changed` on adf/recipe/sql); `-sum` and `job get` filters came with the jobs (Phase 2c).
- [x] Report the bytes before and after in metrics-and-tuning.md ("Shell calls").

### Phase 4: godisktalk as a plugin, and the bulk path (later)
See section 11. Update: the plugin manifest and the bulk path (disk.md, D1 to D4) have since been built; the paragraph below is the older status of Phases 1-3.

**Status when the unattended loop stopped (all code of Phases 1-3 is done and committed on
`main`, not pushed).** What is left, and why it was not done:

- **Phase 4 plugin:** the goui side is only a manifest, but it needs `godisktalk op --json`,
  which does not exist yet and belongs to the **godisktalk repo**. That repo had uncommitted
  changes of its own (`internal/web`), so it was left alone. Decision needed: may we change
  godisktalk (add the inline `op --json` form with `ValidateJob` and the refusal of
  `powershell.run`/`agent.update`)?
- **Phase 4 bulk path:** [plan-disktalk.md](plan-disktalk.md) starts with D0, measurements of the real
  redirected drive on the real remote (cannot be run here), and moves whole datasets off the
  remote, so it needs the compliance review of section 13 first. Nothing was built.
- **Phase 0 on the real remote** (all unchecked above): link speed, PowerShell version and
  policy, `az` login and role, the real JSON shape of ADF calls (so far only the local az
  was exercised: account list, group list, the REST token path; the default subscription has
  no data factory), SQL servers and auth. After the shapes are known, fix recipe field names.
- **Never run against a real helper/RDP session:** the whole stack was tested with loopback
  and local processes (including real PowerShell and az), not over the optical link.
- **Section 13 questions** are all still open (compliance of `ps`, audit content, data leaving
  the remote, Reader roles, SQL logins, PowerShell version, ADF write actions).
- Smaller leftovers: file-based JSON recipes and `kind: ps` recipes (Phase 2), the
  `adf.ir` does not yet add `get-status` for self-hosted IRs,
  `-race` could not be run (no cgo on this machine).

## 11. godisktalk as a plugin, and the bulk path (later)

- **Done (2026-12-21):** the plugin (`internal/plugin/godisktalk_manifest.go`, with `godisktalk op --json` added in the godisktalk repo, commit ff1e758) and Phase D1 of the bulk path ([disk.md](disk.md)). Left: D0 measurements, D2 producers, D3, D4.
- **Plugin (as planned):** add a manifest `plugins\godisktalk.json`, using the plugin framework
  as it is (no hub). godisktalk's `op` runner today takes `--job FILE`, but
  plugins pass argv only. Add to **godisktalk** an inline form,
  `godisktalk op --json '{"op":"blob.head","args":{...}}'` (or `--job -` for
  stdin). The manifest then allows only `op` with `only_flags: {"json": true}` and
  `ops`. godisktalk validates against its own catalog (`ValidateJob`) and refuses
  `powershell.run` and `agent.update` in this mode (they need approval or a
  signature). This gives the helper blob, parquet and delta reads without adding
  code to goui.
- **Bulk path:** now planned in detail in [plan-disktalk.md](plan-disktalk.md),
  which replaces this note. Original note: for large results, the helper writes the spool file to the
  RDP-redirected drive (`\\tsclient\<X>\goui-bulk\<job>.jsonl.gz`, folder set by
  `-shell-bulk-dir`, off by default) and sends only `{path, bytes, sha256, rows}`.
  The host reads the file locally when it arrives. The redirected drive is slow
  (as seen with godisktalk), so this is for background jobs and large exports
  only, never for interactive calls. `job export <id>` triggers it.
- The bulk path moves **whole datasets** off the remote, so it needs its own
  compliance review (section 13).

## 12. Testing

Unit tests (no remote needed), next to each file:

| Test | Covers |
|---|---|
| `shellcodec_test.go` | compact round trip for every op and option combination; the fallback to JSON when longer; table append-only guard (pin the first codes) |
| `codec_test.go` (extend) | `Pack` with each dictionary flag; the smallest is chosen; `Unpack` rejects an unknown flag |
| `az_rules_test.go` | a table of about 60 argv: allowed reads, denied verbs (`get-access-token`, `rest`, `keyvault secret show`, `storage account keys list`, `--debug`, `@file`, `-o tsv`), writes refused with the right message |
| `sqlguard_test.go` | the godisktalk cases (15 allowed / 37 blocked) plus the recipe identifier quoting |
| `table_test.go` | CSV to columnar, shortening (times, GUIDs, ARM IDs, ms to s), budget cut on a row boundary, `more`/`n`, redaction (Luhn, e-mail) |
| `ctx_test.go` | set/show/unset, persistence, short ID collisions |
| `jobs_test.go` | wait-or-detach with a fake runner, cancel kills, retention, `get` filters |
| `runner_windows_test.go` | a real `powershell.exe` `Write-Output 1`; timeout kills the tree (a child `ping -t`); parameter injection (`$P.x` with `'; Remove-Item` stays text) |

Live tests (opt-in with environment variables, like the existing `*_live_test.go`):
`GOUI_LIVE_SHELL=1` with ctx values in the environment runs `az account show`,
`adf pipelines`, `adf runs -since 1h` and `sql dbs` through a real hub and
helper. They print only counts and sizes, never data (the same rule as Teams).

## 13. Open questions (owner: the user, and compliance where marked)

**Answers of the owner (2026-12-21), which change the defaults above:** (1) Data leaving the
remote for the local PC: signed off by everyone concerned, the environment is managed and
monitored; no extra caps or retention are required (the budgets stay as engineering limits).
(2) The audit log is `full` (arguments, SQL and script text) by default. (3) `ps` stays an opt-in
family (`-shell ps`); the TTL stays configurable and safeguards come later. (4) az runs as a data
owner / data contributor, so writes are possible and sometimes needed. (5) SQL servers mostly use
user and password (`GOUI_SQL_<ALIAS>_AUTH=sql`). (6) PowerShell version: not answered, the target
stays Windows PowerShell 5.1 with pwsh 7 as an option. (7) ADF writes are wanted: **rerun from
failure and rerun from the beginning, and (less used) cancel**; built as the two-step
`adf.rerun` / `adf.cancel` (section 7 item 8). The questions below are kept as asked.

1. **Compliance:** may SQL/ADF results (possibly customer or financial data)
   leave the remote environment for the local PC, and under which caps, redaction
   and retention? Who signs off?
2. **Compliance:** the audit content: hashes only, or full SQL and script text?
   Where must the audit log live, and for how long?
3. **Compliance / security:** is the free-script family `ps` acceptable at all?
   If so, who may enable it, and is a TTL of 60 min right?
4. Which identity is `az` logged in as on the remote, and can it be limited to
   Reader / Data Factory Reader?
5. SQL: which servers, and is there a read-only login or Windows/AAD group?
6. Is Windows PowerShell 5.1 the target, or is pwsh 7 installed?
7. Should ADF write actions (rerun, cancel) ever come, given that they would need
   a person to confirm on the billboard?

## 14. Files to add or change

| File | Change |
|---|---|
| `internal/rdpbridge/ops.go` | opcodes 0x26-0x2B |
| `internal/rdpbridge/shellcodec.go` (new) + test | compact forms, `AzWords` and other tables |
| `internal/rdpbridge/argcodec.go` | dispatch to the shell codec in `compactArg`/`expandArg`/`sameArg` |
| `internal/rdpbridge/codec.go` | several dictionaries in `Pack`/`Unpack` |
| `internal/jsonb/jsonb.go` | appended keys and values |
| `internal/shellx/` (new) | `runner.go`, `procjob_windows.go`, `ps.go`, `az.go`, `az_rules.go`, `sqlguard.go`, `sql.go`, `recipes.go`, `recipes_builtin.go`, `ctx.go`, `table.go`, `redact.go`, `jobs.go`, `audit.go`, plus tests |
| `cmd/goui/remote.go` | helper flags; register shell ops in `helperExecutor` per family; hello Caps |
| `cmd/goui/remote_plan.go` | plan `az`, `adf`, `sql`, `ps`, `job`, `ctx` |
| `cmd/goui/remote_shell.go` (new) | host argument parsing, rendering, `-follow` polling |
| `cmd/goui/hub.go` | nothing expected (each poll is its own request); check the timeouts |
| `internal/mcp/remote_shell.go` (new), `tools.go` | MCP tools |
| `docs/` | `shell.md` (user guide), plus updates to protocol.md, operations.md, remote-link.md (command set, security) and testing.md |
| godisktalk (Phase 4) | `op --json` / `--job -` inline job form |
