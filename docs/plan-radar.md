# Plan: Radar, pipeline triage, data map and daily monitoring

Status: **partially implemented**; see the
[implementation status table](#implementation-status) below and the current
[implementation status and gaps](radar-implementation-status.md). It builds on
the shell work ([plan-powershell-helper.md](plan-powershell-helper.md): `az`,
`sql`, the `adf.*` recipes and jobs) and on the bulk path
([plan-disktalk.md](plan-disktalk.md)). Phase R0 (facts from the real
environment) is still open, because the layout of the factories, SSIS and the
dependency checks decides many details below. The rest of this document is the
design; where it differs from the code, the status section and the "Implemented"
notes say so.

**Implementation status**

| Area | Status | Where |
|---|---|---|
| R1 triage recipes: `adf.why`, `adf.failures`, `adf.copy`, `adf.deps`, `dbx.*`, `blob.show\|leased\|ls\|metrics\|created`, `sql.pk\|dups\|refs\|fresh`, `ssis.errors\|recent\|lease` | implemented (fixtures only; R0 against the real factories is open) | `internal/shellx`, MCP `goui_remote_adf`, `goui_remote_dbx`, `goui_remote_blob`, `goui_remote_sql` |
| Classifier, signatures, redaction | implemented; `rules.json` is not wired to the helper (the compiled-in defaults are used) | `internal/shellx/classify.go`, `rules_default.json`, `redact.go` |
| R2 lease fix | CLI `goui remote fix lease` with preview and confirm, helper `-fix lease`, allowlist `GOUI_FIX_LEASE_ALLOW`; no MCP tool | `internal/shellx/blobfix.go` |
| R3 host store, graph, cadence, state at T (incl. "as known then"), timing and ETA, commitments, holidays, column lineage parsers, volume and run-time warnings | implemented in `internal/radar`; business groups are only `Graph.Scope` plus the `groups` config (no group health); no `goui radar config\|map\|eta\|find\|export` CLI (`goui radar` has only `serve`) | `internal/radar` |
| R3 harvesters | `map.adf`, `map.observed`, `map.sql`, `map.pbi` recipes and host ingest (`POST /api/radar/map/ingest`); `map.dbx` is not implemented | `internal/shellx/map*.go`, `pbimap.go`, `internal/radar/ingest.go` |
| R4 helper watch | implemented: `radar.json` schedule, jobs `failures`, `runs`, `dbx`, `pbi`, `map`, `events.jsonl`, `goui remote radar pause\|resume\|now`, helper flag `-radar` | `internal/shellx/radar/`, `radarwatch.go`, `cmd/goui/remote.go` |
| R4 crawler, probes, short-circuit | library only, **not wired into the watch**: `probes.json` loader (all kinds validated), `fs`, `blob` and `sql` probers, the crawler scheduler; no `probe-test`, no `shortcircuit`, no `s3\|sftp\|sharepoint\|delta\|snowflake\|feed` probers | `internal/shellx/radar/crawler.go`, `probes*.go`, `radarprobe.go` |
| R4 transport helper to host | **not built**: no disktalk `radar` stream and no pull; `events.jsonl` stays on the remote. The host takes triage packets and map rows through the hub API only | - |
| R4 incidents, alerts | implemented: incidents (ack, note, resolve), a failure packet (`POST /api/radar/triage`) becomes an incident and `at-risk` or `missed` alerts, with dedup, tiers, quiet hours and a Windows toast; the delivery rules already know `still-missed`, `landed` and `blind`, but nothing raises them yet, and there is no per-minute evaluation loop | `internal/radar/incidents.go`, `triage.go`, `notify.go`, `internal/notify` |
| R5 dashboard | implemented as its own page served by `goui radar serve`; tabs Today, Flow map (with time bar, compare, groups lens), Timeline, Reports, Review, Columns, Brief, Alerts, Warnings. Not built: Explorer, History, the commitment edit form, the pipeline-tree panel | `cmd/goui/radar.go`, `radar.html`, `radar.js` |
| R6 MCP tools | `radar_find`, `radar_lineage`, `radar_eta`, `radar_why`, `radar_today`, `radar_impact`, `radar_ack`, `radar_note`, `radar_resolve`, `radar_brief`, `radar_alerts`, `radar_propose`; skills `radar-triage`, `radar-discover` | `internal/mcp/radar.go`, `.claude/skills/` |

The host side runs as one hub (`goui radar serve`, default `127.0.0.1:8788`, token
printed at start, header `X-Radar-Token`). The folder is `%LOCALAPPDATA%\goui\radar`
or `-dir`; the MCP tools and the portal read it with `GOUI_RADAR_DIR` (MCP) and
`GOUI_RADAR_URL` / `GOUI_RADAR_TOKEN` (portal). Not in the code: SQLite (none is
used), `goui radar config export|import`, `goui radar export`.

## 1. Goal

Today, every morning, a person opens ADF Monitor, finds the failed pipelines,
clicks down through several levels of sub-pipelines to the activity that really
failed, opens the Databricks run page or SSIS logs in another tool, works out
which dataset and which source or destination is involved, fixes it (often by
breaking a blob lease), and guesses which Power BI dashboards are affected.

Radar turns that into three layers, each useful on its own:

| Layer | Question it answers | What it is |
|---|---|---|
| **1. Triage tools** | *Why did this fail, exactly, and what do I do?* | Helper recipes that walk a failure down to its root and fetch the real log from wherever it lives: ADF, Databricks, SSISDB, blob storage, SQL. One command, one compact answer. |
| **2. The Map** | *Where does this data come from, where does it go, who depends on it, and how long does it take?* | A lineage and timing graph: sources -> ADF pipelines -> stores -> Databricks -> curated tables -> Power BI datasets -> reports and dashboards, with schedules and typical durations. |
| **3. Radar** | *What is broken right now, what does it affect, and is anything about to be late?* | A watch on the helper, incidents grouped by root cause, the downstream impact, a local web dashboard, and Claude on top to explain, summarize and suggest next steps. |

### The morning, before and after

| Step | Today | With Radar |
|---|---|---|
| Find what failed | ADF Monitor, filter, scroll | Dashboard "Today": incidents grouped by root cause, already triaged overnight |
| Find the real failure | click through 2-5 levels of Execute Pipeline | the failure chain shown as breadcrumbs, leaf first |
| Read the log | ADF error text, then the Databricks run page or the SSIS catalog | the log tail is already in the incident (Databricks error trace, SSIS OnError messages, copy activity details) |
| Know the data | open the pipeline JSON, the dataset, the linked service, resolve parameters | source, destination, dataset and resolved table or path shown on the incident |
| Know the impact | memory, asking around | the downstream reports and dashboards, their freshness and their audience |
| Notice late data | someone asks "where is my report?" | an alert when a critical dataset misses its promised time, or earlier when it is at risk (6.10, 7.5) |
| Fix | Storage Explorer to break the lease, then rerun in ADF | a suggested action from the runbook; lease break with preview and confirmation |
| Report | write a message by hand | Claude drafts the daily brief or a Jira ticket; you review before anything is sent |

## 2. Constraints

| Fact | Consequence |
|---|---|
| Every `goui remote` command types into the RDP window and **needs the foreground** ([input-modes.md](input-modes.md)) | Monitoring must **not** poll from the host. The helper runs the watch itself (section 7.1). Results come back over the drive (disktalk) or through one short pull when the host user is idle. |
| Uplink about 78 B/s, downlink about 300 B/s | Work happens **where the data is**. The helper walks failure trees, follows links and calls Databricks; only the final, compact answer crosses the link (about 0.3-1.5 KB per incident). |
| Azure, Databricks, SQL and Power BI are reachable only from the remote | All reads go through the helper. The host keeps the graph, the history and the dashboard. |
| The `az` family is a read-only allowlist; writes need a person (shell plan section 7.8) | Every tool here is read-only. The one fix in scope (break a lease) is a separate, opt-in capability with a preview and an explicit confirmation. |
| Error messages can hold data values (duplicate keys, API payload pieces, file names, SAS URLs) | The helper redacts them before they leave (section 10.3). |
| goui has no third-party dependencies | Databricks is read through the **Databricks CLI with a login profile** on the remote (an external program, like `az`); the CLI keeps its own tokens. Power BI is called through its REST API from Go with an AAD token the helper gets through `az` (internal only, never on the wire). No SDKs, no SQLite. |
| Company: write actions need a preview and confirmation; Jira is the source of truth for work status; no customer data | Fixes, Jira tickets and messages are always drafted and confirmed by a person. Incidents link to Jira; they do not replace it. |

## 3. Architecture

```
REMOTE (helper, goui helper serve -shell az,sql,adf,dbx,blob -radar radar.json -disk ...)
+------------------------------------------------------------------------------------+
|  Triage tools (recipes)            Radar watch (scheduler, read-only)              |
|  adf.why  adf.failures  adf.copy   every 5-10 min: new failures -> adf.why ->       |
|  adf.deps dbx.run dbx.runs         follow-ups (dbx log, ssis errors, lease state)  |
|  ssis.errors blob.leased sql.dups  hourly: runs delta; nightly: map harvest        |
|        |                                 |                                          |
|        |  classifier + rules.json        |  events.jsonl (compact, redacted)        |
|        |  redaction                      v                                          |
|        |                           disktalk sender -----> \\tsclient\G\goui-disk    |
+--------|-----------------------------------------------------------|----------------+
         | screen link (typed request, GVC reply)                    | redirected drive
         v                                                           v
HOST (goui hub + radar)
+------------------------------------------------------------------------------------+
|  goui remote adf why #a1b2   (interactive, when you are at the desk)               |
|  radar ingest: events -> runs history, incidents, triage packets                   |
|  map store: nodes.jsonl, edges.jsonl (+ overrides.json, AI suggestions)            |
|  timing model: schedules, p50/p90, critical path, ETA, SLA                         |
|  commitments (due-by) + alerts, checked every minute: dashboard, toast, drafts     |
|  web dashboard (goui dashboard, localhost): Today | Flow map | Timeline | Reports   |
|  MCP tools  ---> Claude: morning brief, explain, impact, drafts (confirmed by you)  |
+------------------------------------------------------------------------------------+
```

## 4. Failure categories and the classifier

Your six daily failure types become categories. Each category has **signals**
(how it is recognized), **follow-ups** (what the helper fetches at once, without
asking) and a **runbook** (what a person does).

| Category | Signals (activity type, error code, message pattern) | Automatic follow-ups | Runbook summary |
|---|---|---|---|
| `nested` | `ExecutePipeline` failed | walk into the child run (5.1); never a root by itself | n/a |
| `ssis` | `ExecuteSSISPackage` failed, or a stored procedure or job step that starts SSIS | `ssis.errors` (OnError and OnTaskFailed messages of the execution), then lease check on the package's output paths | read the first OnError; fix the source; check leases; rerun |
| `ssis.lease` / `lease` | message has `There is currently a lease on the blob`, `LeaseIdMissing`, `LeaseAlreadyPresent`, HTTP 412; or an SSIS failure whose output blob is `leased` | `blob.show` on the blob named in the message (or the mapped output prefix), `blob.leased` under the prefix | break the lease (5.8 fix, with confirmation), then rerun the pipeline |
| `dbx.activity` | `DatabricksNotebook`, `DatabricksSparkJar`, `DatabricksSparkPython`, `DatabricksJob` failed; output has `runPageUrl` | `dbx.run` on the run: failed task, `state_message`, error, last 40 lines of `error_trace`; cluster termination reason when the cluster failed to start | code error: owner fixes the notebook; cluster or library: retry or escalate |
| `dbx.workflow` | a Databricks job run with `result_state` FAILED, TIMEDOUT or INTERNAL_ERROR (not started by ADF) | the same as above, plus the job's schedule and downstream map | same |
| `copy.source` | `Copy` failed; source-side codes (`RestSourceCallFailed`, `UserErrorFailedToReadHttpFile`, `HttpRequestFailed`), HTTP 4xx/5xx, 429 | `adf.copy`: source type, resolved URL or query (cut, redacted), rows read, duration, IR | 5xx or 429: retry later; 401/403: credentials; 4xx: the request changed |
| `copy.sink.dup` | SQL 2627 or 2601, `Violation of PRIMARY KEY`, `Cannot insert duplicate key`, Delta `multiple source rows matched` | `adf.copy` (sink table, rows copied before failure), `sql.pk` on the sink table, optional `sql.dups` on the staging table | find the duplicate in the source batch; dedupe or fix the key; rerun |
| `copy.network` | `A transport-level error`, `forcibly closed`, `Timeout expired`, `SqlFailedToConnect`, self-hosted IR offline | `adf.ir` status of the IR used, the time of the last success on the same linked service | rerun; if repeated, check the IR or the network |
| `copy.schema` | `TypeConversionFailure`, `column ... does not exist`, mapping errors | `adf.copy` mapping summary (column counts, not data) | the source changed shape: update the mapping |
| `dependency` | a check activity failed: `Fail` activity after an `IfCondition`, `Validation` timeout, `Until` timeout, a Lookup or stored procedure named like a check (rules), a tumbling window dependency | `adf.deps`: what the check waited for (pipeline, table or file), and that upstream's status and ETA today | usually a **symptom**: fix or wait for the upstream (Radar merges it into the upstream incident, 7.3) |
| `auth` | `AADSTS`, 401, 403, `expired`, `Login failed` | the linked service name and type only | rotate or renew the credential; escalate |
| `timeout` | activity `timeout` reached, `Operation on target ... timed out` | duration against p90 for that activity | look at volume or performance |
| `unknown` | none of the above | none | Claude proposes a rule (section 8.4) |

**Rules are data**, in `rules.json` (helper side, next to goui.exe; a built-in
default is compiled in). Each rule has: `id`, `category`, `when` (activity types,
error codes, regexes on the message, regexes on the activity or pipeline name),
`extract` (named regex groups, for example the blob URL or the duplicate key
constraint name), `followups`, `runbook` (a Confluence page id or a repo path),
and `priority`. The first matching rule wins, ordered by priority. Rules are
reviewed like code: they live in git, and the host shows which rule matched each
incident.

**Signature** of a failure, used to group and to spot repeats:
`sha1(leaf pipeline | leaf activity | category | normalized message)[:8]`. The
message is normalized by lowercasing, digits to `#`, GUIDs to `*`, quoted values
to `'?'`, and URLs to their host and path without the query.

## 5. Layer 1: triage tools (helper recipes)

All of them are read-only recipes on the helper, in the existing recipe engine
(`internal/shellx/recipes.go`), and they use the existing ARM REST fast path
where possible. New families: `dbx`, `blob`. SSIS and lineage queries are `sql`
recipes.

### 5.1 `adf.why <run>`: from the top-level failure to the root

The core tool. It does on the helper, in one call, what takes 5-15 clicks in ADF
Monitor.

```
why(run, depth):
  acts   = activity runs of run (5.1.1)
  failed = acts with status Failed, excluding containers whose failure comes from inside
  for each f in failed:
    ExecutePipeline        -> child = f.output.pipelineRunId; why(child, depth+1)   (max depth 8)
    ForEach                -> its failed inner activities (same run, in the ForEach window);
                              identical errors are grouped: "3 of 120 iterations failed"
    IfCondition/Switch/Until -> the failed inner activity
    Fail                   -> leaf; also report the activity the Fail depends on (often a Lookup check)
    anything else          -> leaf: classify (section 4), extract resources (5.1.2), run follow-ups
  activities that were Skipped or Cancelled because of an upstream failure are never roots
```

5.1.1 **Activity runs** come from `queryActivityruns` with the window of the run
(as `adf.acts` does today). The walk reads `output` and `input` of the failed
activities only, and only on the helper.

5.1.2 **Resources** at the leaf, resolved from the activity's actual `input`
(so dataset parameters are filled in):

- the datasets (in and out) and their linked services and types;
- the concrete store: SQL `schema.table` (server shown as the configured alias,
  never the server name), blob or ADLS `account/container/path`, REST host and
  path (no query string), Databricks notebook path or job id;
- the pipeline parameters at each level of the chain (cut to 60 characters per
  value, redacted). Datasets passed as parameters become visible this way.

5.1.3 **Reply** (columnar like the other recipes, or a `packet` JSON with
`-as packet`). About 0.3-1.5 KB on the link:

```json
{"chain":[
  {"p":"PL_Master_Daily","run":"#a1b2c3d4","act":"Exec_Sales"},
  {"p":"PL_Sales_Load","run":"#c3d4e5f6","act":"Exec_Stage"},
  {"p":"PL_Stage_Orders","run":"#e5f6a7b8","act":"Copy_Orders","type":"Copy",
   "start":"12-21T03:12:44","s":184,"code":"2200","cat":"copy.sink.dup","rule":"sql-pk-violation",
   "msg":"Violation of PRIMARY KEY constraint 'PK_Orders'. Cannot insert duplicate key in object 'dbo.Orders'. The duplicate key value is (?)."}],
 "params":{"PL_Stage_Orders":{"table":"dbo.Orders","date":"2026-12-20"}},
 "in":{"ds":"ds_rest_generic","ls":"ls_orders_api","store":"api:orders.example/v2/orders"},
 "out":{"ds":"ds_sql_generic","ls":"ls_sql_dw","store":"sql:dw/Staging/dbo.Orders"},
 "follow":[{"tool":"sql.pk","res":"OrderId"},{"tool":"adf.copy","res":{"read":51234,"copied":0,"dur":170}}],
 "runbook":"conf:123456","links":{"adf":"#e5f6a7b8"}}
```

The host turns `links` into full ADF Monitor and Databricks URLs from the saved
context (subscription, resource group, factory), so long URLs never cross the
link.

### 5.2 `adf.failures [since=24h]`: the daily list

- Top-level failed runs only (runs with no parent run: `invokedBy.invokedByType`
  is not `PipelineActivity`), each with its root from `adf.why` (cached by run
  id, so a run is walked only once).
- **Recovered**: a failed run is `recovered` when a later run of the same pipeline
  in the same `runGroupId` (a rerun) or a later scheduled run succeeded and
  `isLatest` is true.
- Columns: `pipeline, run, start, root (pipeline/activity), cat, sig, state (failed|recovered|running)`.
  About 40 bytes per failure on the link.

### 5.3 `adf.copy <run> <activity>`

From the copy activity's `output` and `input`: `read`, `written`, `rows_read`,
`rows_copied`, `rows_skipped`, `dur`, `throughput`, `queue_s`, `ttfb_s`,
`transfer_s` (from `executionDetails.detailedDurations`), `diu`, `parallel`, `ir`,
source type and sink type, the resolved source and sink (5.1.2), `pre_copy_script`
(present: yes/no, never the text), error code and message. Mappings are
summarized as counts. Column names and values are not sent.

### 5.4 `adf.deps <pipeline> [run]`: why did the dependency check stop it

- **Static** (from the definition): the check activities (rules in `rules.json`
  match names such as `chk_*`, `Check*Dependency*`, plus `Validation`, `Until` and
  `Fail` activities), what they read (the Lookup query's table names, the
  GetMetadata dataset path, the stored procedure), tumbling window trigger
  `dependsOn`, and Execute Pipeline with `waitOnCompletion`.
- **Dynamic** (with a run): the Lookup output that made the condition false (row
  count and the first row's column **names**, values only when they are statuses
  or dates, redacted), and the Fail message.
- **Resolution**: map the checked thing to an upstream node (a control table row
  to a pipeline through a `depmap` in `rules.json`, a file path to the pipeline
  that writes it through the map, layer 2), then report that upstream's status
  today: `failed (incident #12)`, `running for 1h40 (p90 45 min: late)`,
  `not started (expected 05:00)`.

### 5.5 Databricks: family `dbx`

Databricks is read through the **Databricks CLI** on the remote, with a **login
profile**, in the same way as the `az` family: the helper runs the CLI as a
child process with an argv array, and the CLI does the authentication and the
API calls. goui never sees a Databricks token.

#### 5.5.1 Login and profiles

- **Login is done once by a person in the remote session**, outside goui:
  `databricks auth login --host https://adb-<id>.<n>.azuredatabricks.net --profile prod`.
  That is the browser OAuth (U2M) flow. The CLI writes the profile to
  `~/.databrickscfg` and keeps and refreshes its tokens in its own cache
  (`~/.databricks/token-cache.json`). The helper **never** runs `auth login` (it
  is interactive and opens a browser), and it never reads the config or the
  token cache.
- **Profiles are an allowlist** in the remote `.env`, one alias per workspace:

  ```dotenv
  GOUI_DBX_PROD_PROFILE=prod                                  # profile name in ~/.databrickscfg
  GOUI_DBX_PROD_HOST=adb-1234567890123456.7.azuredatabricks.net  # to match runPageUrl hosts
  ```

  The host sends only the alias (`ws=prod`, or the ctx key `dbx`), never a
  profile name or a host. A `runPageUrl` from ADF is used only if its host is
  one of the `GOUI_DBX_*_HOST` values, and it selects that alias's profile.
- **Profiles are set by the helper only.** `--profile`, `-p`, `--host`,
  `--token`, `--client-id`, `--client-secret` and `--account-id` are refused in
  any argument. The helper always appends `--profile <name> -o json`.
- **Ambient credentials are removed** from the child's environment
  (`DATABRICKS_TOKEN`, `DATABRICKS_HOST`, `DATABRICKS_CLIENT_ID`,
  `DATABRICKS_CLIENT_SECRET`, `DATABRICKS_CONFIG_PROFILE`, `ARM_*`), so nothing
  can override the profile. `DATABRICKS_CLI_DO_NOT_TRACK=1` and `NO_COLOR=1` are
  added.
- **Login expiry.** When the CLI reports that it cannot get a token (a refresh
  token expired, `databricks auth login` in the message, `invalid_grant`), the
  helper answers
  `{"err":"databricks profile for 'prod' needs a login on the remote","need":"login","ws":"prod"}`
  with no token text. The watch marks the source `needs-login`, the dashboard
  shows a banner, and Claude tells you to run `databricks auth login --profile prod`
  in the remote session. R0 measures how long a login lasts.
- **Health check** at helper start and in `dbx.status`: `current-user me` per
  profile. It reports only `ok` or `needs-login` (not the user name).
- **CLI version**: the new Databricks CLI (v0.200 or later, a Go binary, about
  0.2-0.5 s to start). The old Python `databricks-cli` has different command
  names and is not supported. `-dbx-exe` overrides the path. R0 records the
  version.

#### 5.5.2 Command allowlist

The same guard rails as godisktalk's `internal/databricks` (written again here,
not imported), made stricter: recipes use a **fixed list** of commands, and the
free `dbx` passthrough (for exploration, like `goui remote az -- ...`) accepts
read verbs only.

| Allowed | Used by |
|---|---|
| `jobs get-run <run_id> [--include-history]` | `dbx.run` |
| `jobs get-run-output <run_id>` (per failed task run) | `dbx.run` |
| `jobs list-runs [--job-id] [--start-time-from] [--start-time-to] [--completed-only] [--limit]` | `dbx.runs`, `dbx.health`, the watch |
| `jobs get <job_id>`, `jobs list` | `dbx.job`, `dbx.jobs`, `map.dbx` |
| `clusters get <cluster_id>`, `clusters events <cluster_id>` | `dbx.run` when the cluster failed to start |
| `workspace export <path> --format SOURCE` | `map.dbx` code lineage (size cap 256 KB, never sent as is: only the parsed table names leave) |
| `api get /api/2.0/lineage-tracking/table-lineage ...` | `map.dbx`, if Unity Catalog lineage is available (R0) |
| `current-user me` | health check only |
| passthrough: verbs `list*`, `get*`, `describe`, `ls`, `exists`; `api get` only | `goui remote dbx -- <args>` |

**Always refused**: the groups `auth`, `configure`, `secrets`, `tokens`,
`token-management`, `bundle`, `sync`, `labs`, `ssh`, `experimental`,
`completion`; every write verb (`create`, `update`, `delete`, `run-now`,
`submit`, `cancel-run`, `repair-run`, `start`, `restart`, `edit`, `import`);
`api` with any method except `get`; control characters in arguments.

The CLI runs in a Job Object (the shell runner's kill-tree), with a hidden
window, stdin closed, and a timeout (60 s per call, `-shell-job-timeout` for
the watch).

#### 5.5.3 Recipes

| Recipe | CLI command(s) | Output |
|---|---|---|
| `dbx.run <run id or runPageUrl>` | `jobs get-run --include-history`, `jobs get-run-output` for each failed task, `clusters get` when the cluster failed to start | job, run, state, duration, attempt, failed task(s), `state_message`, error, the last 40 lines of `error_trace` (all of it in the job spool), cluster termination reason |
| `dbx.runs [since=24h] [state=failed] [ws=alias]` | `jobs list-runs` (paged with `--page-token` until the window is covered) | job, run, state, start, s, trigger type (scheduled, ADF, manual) |
| `dbx.job <id>` | `jobs get` | tasks, `depends_on`, notebook paths, schedule, clusters (types only) |
| `dbx.jobs` | `jobs list` | id, name, schedule, task count |
| `dbx.health [since=24h]` | from `dbx.runs` | per job: ok, failed, last failure |
| `dbx.status` | `current-user me` per profile | alias, `ok` or `needs-login`, CLI version |

- `get-run-output` can return `notebook_output.result` (a notebook's
  `dbutils.notebook.exit` value, possibly data). It is **dropped**; only `error`,
  `error_trace` and `metadata` (state, times) are kept.
- The stack trace can contain data values (a bad row in an exception message),
  so it is redacted like any error text.

### 5.6 SSIS

How SSIS runs decides the tools (R0 checks which applies):

- **Azure-SSIS IR with SSISDB** (most likely with `ExecuteSSISPackage`):
  - `ssis.errors <execution id>` is a `sql` recipe on an SSISDB alias:
    `catalog.executions` (folder, project, package, status, start, end) plus
    `catalog.event_messages` where `operation_id = @p1` and the event is
    `OnError` or `OnTaskFailed`, ordered by time, top 50. Columns: time,
    package, component (`message_source_name`), message (cut, redacted).
  - The execution id is taken from the activity output, or from the error text
    when only the text has it (rule `extract`).
  - `ssis.recent [package=] [since=24h]`: recent executions and their status.
  - Needs the `ssis_logreader` role (read-only) on SSISDB.
- **SQL Agent on a server** (if packages run there): the same recipes against
  `msdb.dbo.sysjobhistory` and `sysjobsteps`.

### 5.7 Blob storage: family `blob`

Read recipes (`az storage blob ... --auth-mode login`, data plane, needs **Storage
Blob Data Reader**). Accounts and containers are an allowlist in `.env`
(`GOUI_BLOB_ALLOW=acct/container[/prefix],...`):

| Recipe | Output |
|---|---|
| `blob.show <acct/container/path>` | size, last modified, lease state, status and duration, content type |
| `blob.leased <acct/container> [prefix=]` | blobs under the prefix in state `leased` (at most 5000 listed, the reply is cut to the budget) |
| `blob.ls <acct/container> prefix= [since=24h]` | recent files under a prefix: name, size, modified, lease |

The blob to check comes from the error text (a URL regex in the rule) or from the
SSIS package's output prefix in `rules.json` (`ssisout: {package: prefix}`).

### 5.8 Fix: break a lease (the only write in scope)

The existing tool `goui_storageexplorer_break_lease` works through the Storage
Explorer UI where that app is available. This adds a direct path for the
helper. It is still a write:

- **Off by default.** It needs the helper flag `-fix lease`, the blob inside
  `GOUI_FIX_LEASE_ALLOW` (account, container, prefix), and an identity with a
  role that can break leases, scoped to those containers (open question 13.2).
- **Host side: preview, then confirm.** `goui remote fix lease <blob>` first runs
  `blob.show` and prints what will change (blob, lease state, the incident it
  belongs to). Only `-yes` after that preview performs it. The MCP tool follows
  the same pattern: `confirm=false` previews, and the assistant must ask the user
  before calling it with `confirm=true`.
- The helper runs `az storage blob lease break --lease-break-period 0`, then
  `blob.show` again, and returns before and after.
- Audit on both sides: who (host user), when, blob, incident, before and after.
- **Rerun** of a pipeline (`create-run`) is **not** in scope. The dashboard links
  to the run in ADF Monitor, where you rerun it yourself. A gated rerun can be
  discussed later (open question 13.3).

### 5.9 SQL helpers for triage

| Recipe | SQL |
|---|---|
| `sql.pk <table>` | key columns of the primary key and unique indexes (`sys.indexes`, `sys.index_columns`) |
| `sql.dups <table> keys=a,b [where=...]` | `SELECT TOP 20 <keys>, COUNT(*) n FROM t WHERE ... GROUP BY <keys> HAVING COUNT(*) > 1 ORDER BY n DESC`. It returns **counts by default**; key values only with `-raw` on a helper started with `-disk-raw`/`-shell-raw` (compliance, section 10) |
| `sql.refs <proc or view>` | `sys.dm_sql_referenced_entities`: tables read and written (`is_selected`, `is_updated`, `is_insert_all`); also used by the map |
| `sql.fresh <table> col=<date col>` | `MAX(col)` and the row count for the last day: "is today's data there?" |

## 6. Layer 2: the Map

### 6.1 Graph model: data first

What people care about is **the data**: where it comes from, what the dataset is
called, where it goes, and which report shows it. ADF pipelines and notebooks
matter less; they are *how* data moves. So the model has three kinds of things,
and only one of them is a node:

| Element | What it is | Drawn as |
|---|---|---|
| **Dataset** (node) | a real data asset: a table, a file folder, an API endpoint, a Delta table, a Power BI semantic model, a report | a **box** |
| **Transform** (edge) | one step that reads some datasets and writes others: a copy activity, a notebook, a stored procedure, an SSIS package, a data flow, a Power BI refresh | an **arrow**, with a small label chip in the middle |
| **Container** (group) | what runs the transforms and owns their outputs: an ADF pipeline, a Databricks job, a Power BI workspace | a **frame** around the datasets it produces and the arrows inside it |

#### 6.1.1 Datasets

A dataset is the **data asset itself**, not ADF's "dataset" object. ADF dataset
objects are often generic (`ds_sql_generic` with a `table` parameter). The real
asset comes from the resolved parameters of the runs (6.1.4).

| Store | Key | Shown as |
|---|---|---|
| SQL table or view | `sql:<alias>/<db>/<schema>.<table>` | `stg.Orders` with the chip `SQL · dw` |
| Blob or ADLS folder | `blob:<account>/<container>/<path template>` | `raw/orders/` with the chip `Blob · raw` (date parts collapsed, 6.1.5) |
| Delta table | `delta:<catalog>.<schema>.<table>` | `silver.fx_rates` with the chip `Delta · main` |
| API endpoint | `api:<host>/<path template>` | `Orders API` with the chip `API` |
| SFTP or file share | `file:<system>/<path template>` | `Payments SFTP` |
| Source database table | `sql:<alias>/...`, marked as a source | `CRM · dbo.Customers` |
| Power BI semantic model | `pbi:model:<workspace>/<name>` | `Sales model` |
| Power BI report or dashboard | `pbi:report:<workspace>/<name>` | `Sales Daily` with its audience chip |

Each dataset has: a display name (the table or folder name, or a friendly name
from `overrides.json`), its **location** (the store and the full path, shown in
the side panel), its **layer** (source, raw, staging, curated, semantic,
report), its owner team, its **writer** (the transform that produces it), and its
state today: written at what time, against the usual time, row count when cheap
to get.

**Sources** are datasets with no writer inside the map. They are what people ask
about first ("where does this number come from?"), so they always show their
**system** (CRM, Orders API, Payments SFTP) and sit at the left edge.

#### 6.1.2 Transforms

A transform reads **one or more** datasets and writes **one or more** (a notebook
that joins three tables into two outputs is one transform):

```json
{"id":"t:dbx:prod/job:sales_gold/task:sales_daily","kind":"notebook","name":"nb_sales_daily",
 "in":["sql:dw/stg.Orders","sql:dw/stg.Customers","delta:main.silver.fx_rates"],
 "out":["delta:main.gold.sales_daily"],
 "container":"dbx:prod/job:sales_gold","via":"adf:df1/pl:PL_Sales_Load",
 "p50":720,"p90":1100,"last":{"status":"ok","end":"05:52","s":702}}
```

Kinds: `copy`, `notebook`, `proc`, `ssis`, `dataflow`, `script`, `refresh` (PBI),
`report` (model -> report). The ADF activity, the notebook path, the procedure
name and the run history are details of the transform, shown on hover and in the
side panel, **not** in the diagram.

#### 6.1.3 Containers

- A transform belongs to the container that runs it: the **leaf** ADF pipeline
  (the one holding the activity), the Databricks job, or the Power BI workspace
  for refreshes.
- A dataset is drawn **inside the container of its writer**. Nearly every dataset
  has exactly one writer, so containers split the map cleanly. A dataset with
  several writers sits in its main writer's frame (the one that wrote it most
  often in 30 days) and shows `+1 writer`.
- **Inputs from other containers** come in as arrows crossing the frame's
  border. That makes cross-team and cross-pipeline dependencies easy to see.
- Parent pipelines (`PL_Master_Daily` calling `PL_Sales_Load`) are **not** frames
  on the map. Frames inside frames would bury the data, and a parent's children
  are usually far apart (ingest in RAW, transforms in CURATED), so a box around
  them would cover unrelated pipelines. Parents are shown through the
  **pipeline tree** (below and 9.3).
- A notebook run by ADF (`DatabricksNotebook` activity) belongs to the ADF
  pipeline. The frame header then shows both (`PL_Sales_Load → job sales_gold`).
- Frames can be switched off (pure data lineage), or set to group by the leaf
  pipeline (the default) or by owner team.

**The pipeline tree.** The map keeps a second graph next to the data graph: who
calls whom.

```text
PL_MASTER_DAILY (trigger 04:50)                       root
├─ ① PL_INGEST                                         parent
│   └─ ① PL_INGEST_ORDERS ─▶ raw/orders/               leaf ─▶ 1 dataset
└─ ② PL_SALES_LOAD          (after ①)                  parent
    ├─ ① PL_STAGE_ORDERS  ─▶ stg.Orders                leaf ─▶ 1 dataset
    └─ ② job SALES_GOLD   ─▶ gold.sales_daily,         leaf ─▶ 2 datasets
                              gold.customer_360
```

- **Edges**: `calls` from Execute Pipeline activities (definitions, 6.2), from
  Databricks notebook and job activities, and **from runs**: ADF activity runs
  carry the parent run (`invokedBy`, `parentRunId`), so the tree is confirmed by
  what really ran, including dynamic calls.
- **Order**: siblings are numbered by their `dependsOn` order (① then ②; equal
  numbers run in parallel).
- **Leaves produce data**: every leaf links to the 1 or more datasets its
  transforms write. A parent's datasets are the union of its leaves'.
- **Shared and generic children**: one child can have several parents, and a
  generic child (`PL_Copy_Generic`, parameterized) is a different **instance**
  per call. Each instance is keyed by pipeline + the parameters that pick the
  dataset (`PL_Copy_Generic(table=Orders)`), so each instance has its own frame
  and its own datasets, and the tree shows the real path for each one.
- **Status at T** of a parent: the worst of its children (failed > running >
  blocked > ok), so a failure deep down shows on every ancestor, the same chain
  that `adf.why` walks (5.1).

#### 6.1.4 Finding the real datasets

| Source | Gives | Confidence |
|---|---|---|
| ADF definitions | transforms with **template** datasets (`sql:dw/*` when the table is a parameter) | high for the shape, low for the table |
| **Observed runs** (activity run inputs and outputs, last 30 days) | the resolved tables, folders and URLs for each activity | high: this is the main source |
| `sql.refs` on procedures | reads and writes of each procedure | high |
| Unity Catalog lineage | notebook -> table reads and writes | high |
| notebook code (`spark.table`, `saveAsTable`, `MERGE INTO`, `INSERT INTO`) | reads and writes when there is no lineage API | medium |
| Power BI (datasources, `INFO.PARTITIONS`) | model <- table; model -> report | high |
| `overrides.json` | friendly names, layers, owners, missing or wrong edges | high |
| Claude suggestions | missing reads and writes, from code | low until a person accepts |

#### 6.1.5 Stitching: one asset, one box

The same data can appear under several names. Radar merges them into one box,
or the flow breaks in the middle:

- **Date and run partitions** in paths are collapsed with patterns:
  `raw/orders/2026/12/21/orders_0500.json` -> `raw/orders/{yyyy}/{MM}/{dd}/` ->
  shown as `raw/orders/`. Patterns are in `rules.json`
  (`{yyyy}`, `{MM}`, `{dd}`, `{runid}`, `{guid}`, `{n}`).
- **Delta tables and their storage location**: ADF writes
  `abfss://lake@acct.dfs.core.windows.net/silver/fx_rates/`, and Databricks reads
  `main.silver.fx_rates`. Unity Catalog's table location (`tables get`) links them
  into one dataset.
- **SQL names**: `[dbo].[Orders]`, `dbo.orders` and `DW.dbo.Orders` are normalized
  (case-insensitive, brackets removed, database from the linked service).
- **Power BI sources**: `Sql.Database("server","db")` and the navigation steps
  map to the SQL alias and table (on the helper, so server names stay on the
  remote). Databricks connector sources map to `delta:` keys.
- Datasets that are only plumbing (`tmp_*`, `*_staging_tmp`, checkpoints,
  `_delta_log`) are marked **technical** by rule. They are hidden and folded into
  the arrow (`via 2 temp tables`) unless you ask to see them.

#### 6.1.6 Other links kept in the model

`triggers` (trigger -> container), `calls` (parent pipeline -> leaf pipeline),
`checks` (a dependency check -> the dataset or container it waits for), and
`serves` (report -> audience). They power the timing, the incidents and the
filters. Only `checks` is drawn, as a thin dotted line from the waiting frame to
the dataset it waits for.

Every transform and link carries `src` (where it came from), `conf` (high,
medium, low), `first_seen`, `last_seen`:

| `src` | From | Confidence |
|---|---|---|
| `def` | ADF definitions (pipelines, datasets, triggers, linked services) | high, but parameterized datasets give only a template (`sql:dw/*`) |
| `run` | **observed**: resolved dataset parameters in activity run inputs over the last 30 days | high: fills the templates with the real tables and paths |
| `sqldep` | `sql.refs` on stored procedures and views called by pipelines | high |
| `uc` | Unity Catalog table lineage (if enabled, R0) | high |
| `pbi` | Power BI REST: datasources, upstream dataflows, reports, dashboard tiles | high |
| `code` | parsed notebook or procedure code (`saveAsTable`, `MERGE INTO`, `spark.table`, `INSERT INTO`) | medium |
| `ai` | suggested by Claude from code or names | low, **must be accepted by a person** before it counts |
| `manual` | `overrides.json` written by the team | high; it also can **remove** wrong edges |

### 6.2 Harvesters (helper side, nightly and on demand)

| Harvester | Reads | Sends |
|---|---|---|
| `map.adf` | pipelines, datasets, linked services, triggers (ARM list calls) | first a list of `(name, hash8)`; the host asks only for the changed objects, as compact node and edge records (not the raw JSON) |
| `map.observed` | activity runs of the last day: copy, lookup, stored procedure, Databricks, Execute Pipeline (inputs only) | the resolved `reads`/`writes`/`runs`/`calls` edges, deduplicated |
| `map.sql` | `sql.refs` for every stored procedure seen in pipelines | `reads`/`writes` edges |
| `map.dbx` | CLI `jobs list`, `jobs get`; Unity Catalog lineage (`api get .../table-lineage`) if available; notebook source (`workspace export`) only when no lineage API | job and task nodes, edges with `src=uc` or `src=code` |
| `map.pbi` | workspaces visible to the identity; datasets, datasources, refresh schedule and history, reports, dashboards and tiles, upstream dataflows | PBI nodes and edges; server names are mapped to the configured SQL aliases on the helper, so server names never cross the link |

Size: a factory with 500 pipelines sends about 6 KB of hashes; after the first
run, a normal night changes a handful of objects (a few KB). The **first**
harvest (all objects, 30 days of observed runs) can be 1-5 MB: it goes over the
drive (disktalk D1), or over the screen link in the background overnight if the
drive is not ready yet.

### 6.3 Power BI details

- **Token**: AAD for `https://analysis.windows.net/powerbi/api`, taken by the
  helper itself through an internal `az account get-access-token` (like the SQL
  `aad` mode in the shell plan; not reachable through the az allowlist). R0 checks that conditional access allows it
  from the remote.
- **Without admin rights** (default): `groups`, `datasets`, `datasets/{id}/datasources`,
  `refreshes`, `refreshSchedule`, `reports`, `dashboards/{id}/tiles`,
  `dataflows/{id}/datasources`. That links PBI datasets to **servers and
  databases**, not yet to tables.
- **Tables**: a DAX query `INFO.PARTITIONS()` through `executeQueries` (needs
  Build permission) gives each table's source expression. The helper extracts
  `Sql.Database(...)` plus the navigation or the native query table names, or
  the Databricks catalog, schema and table. If that is not allowed, the existing
  `edge` plugin (`powerbi model`, `powerbi lineage`) reads the same from the
  Power BI web UI as a fallback.
- **With the admin Scanner API** (only if the tenant allows it; open question
  13.4): one scan gives tables, expressions, datasources and lineage for all
  workspaces at once.
- **Freshness truth**: a refresh that succeeds **before** its upstream finished
  shows old numbers while looking green. Radar compares each refresh time with
  the upstream completion times (6.4) and flags `stale-but-green`.
- **A model is a container of tables, not one box.** Each semantic model node
  holds its **tables** (from `INFO.TABLES()` / `INFO.PARTITIONS()` or the
  scanner), each with its partition source, plus its **measures**
  (`INFO.MEASURES()`) and calculated tables. The edge from an upstream dataset
  goes to the **table** it feeds (`gold.sales_daily -> Sales model / Sales`),
  not to the whole model. Calculated tables (a `Date` table) have no incoming
  edge. Measures point to the columns they use (6.13). Tables of a model that
  refresh in one operation share the model's refresh status. With incremental
  refresh, each table's own partition refresh time is kept.
- **Reports and dashboards** link to the model tables and measures their visuals
  use (6.13), so "which reports use `Payments`" has a table-level answer, and a
  stale table marks only the reports that really read it.

**On the map**: a model box lists its tables as rows (expandable, collapsed to
`4 tables ▸` with one click). Incoming arrows land on the table rows. The refresh
shows as a badge in the model's header instead of an arrow chip, because one
refresh feeds all tables.

### 6.13 Column lineage, down to the dashboard visual

**Goal**: for any number on a dashboard, answer "which source columns does it
come from, through which steps" and, the other way, "if `stg.Orders.Amount` is
wrong, which visuals show it".

**The column graph.** Column nodes hang under their dataset (`ds:col`). Model
columns hang under their table (`model/table:col`), measures under their model
(`model/[measure]`), and visual fields under their report
(`report/page/visual:field`). Edges are typed:

| Edge | Meaning | Example |
|---|---|---|
| `copy` | same values, maybe renamed | `raw/orders/.total_amount -> stg.Orders.Amount` |
| `expr` | computed from one or more columns (the expression is kept) | `gold.sales_daily.net_amount_usd = Amount * rate_to_usd` |
| `agg` | aggregated | `orders = COUNT(OrderId)` |
| `filter` | used to filter or join, not copied (shown dashed; matters for "why do numbers move") | `stg.Orders.Currency` in a join to `silver.fx_rates` |
| `measure` | a DAX measure uses a column or another measure | `[Revenue] = SUM(Sales[NetAmountUSD])` |
| `visual` | a visual field shows a column or measure | `Sales Daily / Overview / Revenue by day: [Revenue], Date[Date]` |

**Where column lineage comes from** (each edge keeps its `src` and confidence,
as for dataset edges, 6.1.5):

| Layer | Source | Notes |
|---|---|---|
| ADF copy | the copy activity's `translator` / column mappings; without a mapping, by-name copy (confidence medium) | from the pipeline definitions already harvested (6.2) |
| ADF data flows | the data flow script (derived columns, aggregates, joins) | parsed per transformation type |
| Databricks | **Unity Catalog column lineage** (`system.access.column_lineage`, or the lineage API) | read through the `dbx` family; the most complete source when UC is on |
| Snowflake | `ACCESS_HISTORY` (`objects_modified` with source columns; Enterprise edition) | lags by up to 3 h: fine for lineage, not for detection |
| SQL procedures | `sys.dm_sql_referenced_entities` (columns referenced) plus parsing of `INSERT ... SELECT` and `MERGE` column lists | dynamic SQL: AI-assisted (8.3), reviewed |
| dbt | `manifest.json` and `catalog.json` columns | when dbt is used |
| Power BI model | `INFO.COLUMNS()` (source column of each column), `INFO.MEASURES()` expressions, with DAX column references (`'Table'[Column]`, `[Measure]`) parsed | measures referencing measures are followed |
| Power BI reports | the report definition (PBIR / report JSON: each visual's fields and filters) | needs a way to read report definitions (open question 13.24); without it, reports link to the whole model |

**Showing it: on demand, never by default.** Column lineage is too dense for the
flow map, so the map shows it **only when asked**:

1. **Expand**: a dataset's side panel lists its columns. A model's table rows
   expand into columns and measures, and a report's panel lists its pages,
   visuals and fields.
2. **Click a column, measure or field**: the map turns into a **column trace**.
   The boxes on the path stay lit and get a small tag under them with the
   column names involved (`Amount`, `net_amount_usd`). Everything else dims.
   The side panel shows the chain with each step's expression, upstream to the
   sources and downstream to every visual.
3. **The Columns tab**: the full column-level graph for the selected column, laid
   out by the same layers (sources to reports). Each dataset is a small card that
   lists **only the columns on the path**, joined by column-to-column arrows
   labelled with the step and expression. This is the "verbose" view, kept out of
   the flow map.

**Impact by column**: a failure or a volume warning on a dataset can say which
visuals are affected **by column** ("`Currency` is null in 3% of today's rows,
used by `Revenue` in Sales Daily and Exec KPIs"). Column lineage makes that
specific instead of "everything downstream".

**Size**: tens of thousands of column nodes and edges: a few MB in memory, in
`map\columns.jsonl` (6.5).

### 6.4 Timing model

- **History**: the host keeps every run (pipeline, run, start, duration, status,
  category, signature), about 40 bytes each, in monthly JSONL files.
  2,000 runs a day is about 30 MB a year. 90 days stay in memory for statistics.
  The runtime record and its warnings are in 6.12.4.
- **Per node**: expected start (from trigger recurrences, checked against the
  observed starts), duration p50 and p90 by day of week, success rate over 30
  days, typical finish.
- **Critical path**: on the DAG, `ETA(node) = max(ETA of upstream) + duration(node)`,
  using p50 for "expected" and p90 for "late after". The longest upstream path of
  a dashboard is its **critical path**, highlighted in the dashboard.
- **SLA**: a commitment (6.10) on a report or dashboard sets its "fresh by" time
  (for example `Sales Daily: 08:00 Mon-Fri`). Slack = SLA - ETA. Negative slack
  turns the report amber **before** anything has failed.
- **Late signals** without a failure: running longer than p90 x 1.5, not started
  30 min after its expected start, or an upstream late enough to break an SLA.

### 6.5 Storage on the host: files on disk, everything in memory

**Decision: plain files as the record, the working set in memory, no database.**
Radar's data is small, mostly appended, and read in one pattern ("the newest
event of this dataset at or before T"). That pattern is a binary search over a
sorted slice in memory. No database answers it faster, and files keep goui's
no-dependency rule.

**Size (a generous estimate):** 1,000 datasets, 2,000 runs a day, 20 five-minute
datasets.

| Data | Per year on disk (JSONL) | In memory |
|---|---|---|
| Update events, daily and slower (6.6) | about 200 k events, 25 MB | 200 k x 32 bytes = 6 MB |
| Five-minute series, as runs with gaps (6.6) | about 2 MB | 1 MB |
| Run history (6.4), with activities and tasks (6.12.4) | about 3.5 M records, 150 MB | 90 days hot, about 40 MB |
| Map, commitments, groups, alerts, incidents | under 5 MB | all of it |

The whole working set is **under 60 MB of RAM**. The state of the whole map at
any T is about 1,000 binary searches: **under 5 ms**. Scrubbing the time bar
stays smooth.

**Options considered:**

| Option | Speed for Radar's reads | Cost | Verdict |
|---|---|---|---|
| **Files + in-memory index** (chosen) | fastest: everything is a slice lookup in RAM | no dependency; about 600 lines of Go (append log, snapshot, atomic config writes) | chosen |
| SQLite through `modernc.org/sqlite` (pure Go) | fast, but every scrub step is a query (about 0.1-1 ms each, times 1,000 datasets) unless we cache in memory anyway | a very large third-party module tree to review and keep patched; breaks the no-dependency rule | rejected |
| SQLite through `mattn/go-sqlite3` | same | needs cgo and a C compiler on Windows to build | rejected |
| bbolt / BadgerDB (key-value) | fast | third-party; no gain over memory for this size | rejected |
| A table in the company SQL or Delta store, on the remote | slow to read from the host (every read crosses the 300 B/s link) | it is a **write** into production systems; Radar is read-only there | rejected |

**What a database would have given, and how we get it anyway:**

| Need | How |
|---|---|
| Crash safety | Append-only JSONL. One line per record, written with one `write` call. `fsync` after each batch. A torn last line, found at start, is cut off and logged. |
| Fast start | A `gob` snapshot (stdlib) of the in-memory index every hour and on clean exit: `snapshot\radar-<seq>.gob` with the last applied log offset per file. Start = load the snapshot (about 0.2 s) + replay the log tail. Without a snapshot, a full JSONL replay takes about 1-2 s per year of data. |
| Atomic config edits | Config files are written as `name.json.tmp`, flushed, then renamed over `name.json` (`MoveFileEx` with replace; local NTFS, not the slow share). |
| Concurrency | **One writer**: the hub process owns `radar\`. The dashboard, the CLI and the MCP tools change data only through the hub API. A lock file (`radar\.lock`, held open) stops a second hub. |
| History of config changes | Every change to commitments, groups, overrides or alert routes is also appended to `config\changes.jsonl`: who (the Windows user), when, what, before, after, and the reason they typed. That is the audit trail, and time travel uses it ("the commitment valid at T"). |
| Ad-hoc queries | MCP tools for Claude (8.1), the dashboard API, and `goui radar export <what> -since <date> -o file.csv` for Excel or Power BI (planned, not implemented). |
| Retention | Monthly files. Deleting a month is deleting a file; the snapshot is rebuilt. |

**Config format: JSON, not YAML.** The Go standard library has no YAML parser,
so every config file is JSON (`encoding/json`). Comments go in a `"note"` field.
A file that fails to parse or validate is **not** loaded. The hub keeps the last
good version, shows the error in the dashboard, and names the line.

**Layout** (`%LOCALAPPDATA%\goui\radar\`, user-only ACL):

```text
radar\
  config\                       edited by people (dashboard or by hand), reviewed, exported to a repo
    commitments.json            what should be available, by when (6.10)
    overrides.json              cadences, names, layers, owners, extra or wrong edges (6.1, 6.7)
    groups.json                 business groups (6.9)
    alerts.json                 alert routes, quiet hours, tiers (7.5)
    audience.json               report audiences (teams)
    holidays.json               the business calendar
    changes.jsonl               every config change: who, when, before, after, why
  map\       nodes.jsonl  edges.jsonl  suggested.jsonl
  runs\      2026-12.jsonl
  updates\   2026-12.jsonl      the update log (6.6)
  alerts\    2026-12.jsonl      every alert raised, acknowledged, resolved (7.5)
  incidents\ 2026-12-21.json
  snapshot\  radar-000412.gob
```

Implemented layout (`internal/radar/store.go`): one folder per log kind with a
file per month, `<kind>\YYYY-MM.jsonl`, for the kinds `map-nodes`, `map-edges`,
`map-columns`, `map-column-edges`, `map-suggested`, `incidents`, `alerts`, `runs`
and `updates`; `config\` as above (the hub's config API accepts `commitments`,
`overrides`, `groups`, `alerts`, `audience`, `holidays`); `snapshot\radar-<seq>.gob`;
`.lock`; `torn.jsonl` for cut torn lines. The `map\...` and
`incidents\<day>.json` names above are the design, not the code. Nothing in the hub
writes `runs` or `updates` yet (the helper-to-host transport is not built); the
session and the warnings only read them.

The `config\` folder holds only names and times, no data. It can be exported to
a repo (`goui radar config export`, **planned, not implemented**; the hub's
`GET|POST /api/radar/config/{name}` is what exists) and reviewed through pull requests like
code. Importing it back (`goui radar config import`, planned) shows the diff and asks
before applying.

### 6.6 Update history: the event log

Time travel needs one fact per update: **this dataset got new data at this time,
covering this period**. Radar keeps every such fact in an append-only log.

```json
{"ds":"sql:dw/DW/stg.Orders","t":"2026-12-20T05:14:08Z","period":"2026-12-20",
 "src":"adf","how":"adf.activity.end","prec":"s","n":1,"run":"#c3d4e5f6","rows":51234,
 "seen":"2026-12-20T05:20:02Z","probe":"feed:adf"}
```

| Field | Meaning |
|---|---|
| `ds` | the dataset key (6.1.1) |
| `t` | **event time**: when the new data became available (file arrival or last write, the end of the run that wrote it, the end of a refresh) |
| `period` | the **business period** the data covers: `2026-12-20` (daily), `2026-12-20T05` (hourly), `2026-W52` (weekly), `2026-12` (monthly), `2026-12-20T05:35` (5 min) |
| `src` | where the fact came from (table below) |
| `run` | the ADF, Databricks or refresh run that wrote it (short id), if any |
| `rows`, `bytes` | when the source gives them for free (copy output, blob size) |
| `kind` | `update` (default), `restate` (new data for an **older** period: a rerun or backfill), `fail` (the writer failed for this period), `skip` (the writer did not run because of a dependency) |
| `how` | **which timestamp** `t` is: `fs.created`, `fs.modified`, `blob.last_modified`, `s3.last_modified`, `sftp.mtime`, `sp.modified`, `adf.activity.end`, `dbx.task.end`, `delta.commit`, `snowflake.last_altered`, `col.max:<column>`, `marker:_SUCCESS`, ... (6.11) |
| `prec` | the precision of that timestamp: `s` (seconds), `m` (minutes, for example an SFTP `ls`), `d` (date only) |
| `n` | the update number within the period: 1 for the first, 2 for a second load of the same period, and so on (more than one update per period is normal, 7.1.1) |
| `seen` | **observation time**: when the crawler learned it (7.1.1) |
| `probe` | what found it: a feed (`feed:adf`, `feed:dbx`, `feed:blobmetrics`) or a probe (`probe:fs:<target id>`), so the detection lag of each method can be measured (6.11.5) |

**Where update times come from**, best first. Section 6.11 has the full list per
kind of source and per layer. Each dataset uses the best source it has; when two
agree, the earlier `t` wins:

| `src` | From | For |
|---|---|---|
| `blobmetrics` | your metrics in blob storage: the time each file **arrived** and the time it was **updated** (R0: its location and format) | files from outside (vendor drops, SFTP landings), raw folders |
| `adf` | activity run end time of the activity that writes the dataset (copy sink, stored procedure, data flow sink) | everything ADF writes |
| `dbx` | Databricks task run end time of the task that writes the dataset; with Unity Catalog, the Delta commit time from the table history (more exact) | Delta tables |
| `pbi` | refresh history end time (and status) | semantic models |
| `bloblist` | last-modified time from a prefix listing, when no metrics exist | other files |
| `sqlprobe` | `MAX(<load timestamp column>)` for tables that have one (`overrides.json` names the column) | SQL tables written outside ADF |
| `derived` | a report: computed from its model (6.8), not crawled | reports and dashboards |

**Which period an update covers** is taken, in this order: from the path
partitions (`raw/orders/2026/12/20/` -> `2026-12-20`), from the run parameters
(`date`, `runDate`, `period`, `windowStart`), from the tumbling window of the
trigger, else from the event time with a per-dataset rule in `overrides.json`
(`period: D-1` for a daily load that runs after midnight for yesterday's data).

**Two clocks (bitemporal).** `t` says when the data was really there. `seen`
says when Radar knew it. Time travel uses `t` by default ("what was true at
07:30"). The **as known then** switch uses `seen` ("what Radar showed at 07:30"),
for post-mortems and for checking Radar itself.

**Volume.** Daily, weekly and monthly datasets give a few hundred events a day:
nothing. The 5-minute datasets give 288 events per dataset per day, so their
events are **compacted into runs** before they leave the helper:

```json
{"ds":"blob:lake/raw/auth_events/","every":300,"from":"2026-12-21T00:00:00Z","to":"2026-12-21T08:10:00Z",
 "gaps":[["2026-12-21T06:20:00Z","2026-12-21T06:55:00Z"]],"late":[["2026-12-21T03:05:00Z",140]]}
```

A day of 20 such datasets is then a few KB instead of about 150 KB. Raw 5-minute
events stay on the helper for 7 days. The host keeps all other events forever
(about 20-50 MB a year), and 5-minute series as runs.

### 6.7 Cadence and expectations

Every dataset has a **cadence** and an **expectation**: when each period's update
should arrive, and when it counts as late or missing.

| Cadence | Expectation (example) | "Late" when | "Missing" when |
|---|---|---|---|
| `5m` | a new update every 5 min | no update for 2 intervals (10 min) | no update for 30 min |
| `1h` | each hour, around minute :07 | not there by usual minute + allowance (:20) | not there by the next hour |
| `1d` | each day around 05:15 (by weekday; may skip weekends) | not there by the late time (p90 + margin, or the SLA of what it feeds) | not there by the end of the business day |
| `1w` | Monday around 05:05 | not there by the late time on that day | not there by the next expected day + 1 |
| `1M` | business day 3, around 09:00 | not there by the late time on that day | not there 3 business days later |
| `irregular` | no expectation | never | never |

- **Inferred from history** (60 days of `t`): the median gap between updates
  gives the cadence; the time of day (p50, p90) per weekday gives daily windows;
  the weekday histogram gives weekly ones; the business-day-of-month or
  calendar day gives monthly ones. Each inference has a confidence.
- **Confirmed or overridden** in `overrides.json`, which wins over inference:

  ```json
  {"cadence": {
    "stg.Orders":       {"every": "1d", "usual": "05:15", "late": "06:00", "days": "Mon-Sun"},
    "raw/customers/":   {"every": "1w", "day": "Mon", "usual": "05:05", "late": "06:30"},
    "stg.Budget":       {"every": "1M", "bday": 3, "usual": "09:00", "late": "12:00"},
    "raw/auth_events/": {"every": "5m", "late_after": 2, "missing_after": 6}
  }}
  ```

- **A commitment (6.10) wins over both** for "late": the time someone promised
  beats the time it usually comes. The usual time is still shown next to it.

- **Time zone**: expectations are in the business time zone (`radar.json`
  `tz`, for example `Asia/Ho_Chi_Minh`). Events are stored in UTC.
- **Holidays**: an optional calendar file. Monthly business days and "skip
  weekends" use it.
- The expectation used for a past time T is the one inferred from the 60 days
  **before** T, so time travel does not judge the past with hindsight.

### 6.8 The state of everything at a time T (time travel)

For any time T, Radar computes the state of every dataset, transform and report.
It uses only the events with `t <= T` (or `seen <= T` in "as known then" mode)
and the expectations valid at T.

**Dataset at T:**

1. `cur` = the period that **should** be there at T: the newest period whose usual
   time is before T. (At 04:00 a daily dataset's `cur` is still yesterday; at 05:30
   it is today.)
2. `last` = the newest `update` or `restate` with `t <= T`.
3. State:

| State | Rule | Shown as |
|---|---|---|
| `fresh` | `last.period >= cur` | normal box; `data for 20 Dec · updated 05:14 (2h16 ago)` |
| `waiting` | `cur` is due but not there, before its late time | grey; `waiting · usual 05:15` |
| `running` | its writer has a run in progress at T | blue; `writing since 05:10` |
| `late` | past the late time, not there | amber; `late 25 min · usual 05:15` |
| `failed` | the writer has a `fail` for `cur` at or before T | red; `failed 05:13 · dup key` |
| `missing` | past the missing time | red, hatched; `missing · no data for 21 Dec` |
| `stale input` | it was updated for `cur`, but at that moment one of its inputs was not `fresh` for **its** `cur` | amber dashed; `updated 05:41 from stale input` |
| `not due` | weekly or monthly, between expected days, and the last period is the right one | normal; `data for W51 · next Mon` |

**Reports and models at T**: their **data as of** is the oldest period among the
datasets they depend on (through the whole upstream, using each dataset's
cadence). Their state is the worst upstream state that matters before their SLA:
`ok`, `at risk` (something upstream is late, failed or missing, and the SLA is
still ahead), `breached` (past the SLA and not fresh), `stale but green` (the
refresh succeeded at T but read stale inputs).

**Transforms at T**: `running` (a run started before T and ends after it),
`failed` (the last run for the current period failed), `blocked` (skipped because
of a dependency), `ok`, or `idle` (nothing due).

**Speed**: each dataset keeps its events sorted in memory, so finding `last` is a
binary search. The whole map at any T takes a few milliseconds, and the
dashboard can scrub smoothly. The slider's "issues strip" (9.4) precomputes the
state every 5 min over the visible range.

### 6.9 Business groups: "only my data, and everything it depends on"

Most people care about a slice of the map: Finance about its reports and tables,
Sales about theirs. A **business group** names that slice.

```json
{"finance": {
  "name": "Finance",
  "owner": "Finance data team",
  "members": ["pbi:report:Finance/Payments Recon", "pbi:model:Finance/Finance",
              "sql:dw/DW/dw.FactPayments", "sql:dw/DW/fin.*"],
  "downstream": false,
  "priority": "high",
  "note": "owner is a team, not a person; members may be patterns; downstream also shows what the members feed"
}}
```

(`config\groups.json`, 6.5; it can live in a repo and be reviewed like
`overrides.json`.)

**A group's scope is its members plus all their upstream dependencies**, back to
the sources, computed from the map. If Finance lists only `dw.FactPayments`,
`Finance model` and `Payments Recon`, selecting Finance still shows
`stg.Payments`, `raw/payments/`, `Payments SFTP`, `silver.fx_rates`, `raw/fx/`,
the FX API, the budget file and every transform between them. A member is only
as fresh as what feeds it, and failures almost always start upstream, often in
staging tables shared with other groups.

- **Computed, not listed**: the scope is recomputed whenever the map changes. A new
  dependency joins the group by itself; nobody has to maintain long lists.
- **Time-aware**: edges have `first_seen` and `last_seen`, so in time travel the
  scope at T uses the map as it was at T.
- **Optional downstream**: `downstream: true` (or the "+ what it feeds" switch)
  also adds what the members feed, for a group that owns source data and wants to
  see who uses it.
- **Shared datasets**: a dataset can be in many groups. When a group is selected,
  members are marked with a star, dependencies are shown normally, and a shared
  dataset shows the other groups that depend on it (`also: Sales, Leadership`).
  That makes the blast radius between teams visible.
- **Everything follows the group**: the Flow map (the subgraph is laid out on its
  own, with stable positions per group), Today (an incident belongs to a group
  when its failed dataset, or anything it blocks, is in the scope), Reports,
  Timeline, the time travel issues strip, the morning brief, the crawler priority
  and the impact score.
- **Group health at T**: the worst state in its scope, said in one line: "Finance:
  1 failed upstream (raw/payments/, lease) · Payments Recon at risk (SLA 08:30)".
- **Starting point**: one group per Power BI workspace (its reports as members),
  proposed by Radar, then edited by the teams.
- Groups are about **interest**, not ownership: `owner` on a dataset (who fixes it)
  and the groups it belongs to (who cares) are separate.

### 6.10 Commitments: "this data is there by this time"

Often nobody can see the full schedule: the pipeline is in another team's
factory, the file comes from a vendor, or the trigger chain is too deep to
follow. What people **do** know is the promise: *"payments for yesterday are in
`dw.FactPayments` by 06:30 on working days."* A **commitment** records that
promise. Radar checks it **whether or not it knows the schedule behind it**.

```json
{"commitments": [
  {"id": "fin-factpay",
   "ds": "sql:dw/DW/dw.FactPayments",
   "every": "1d", "days": "Mon-Fri", "by": "06:30", "period": "D-1",
   "tier": "critical", "grace": "10m",
   "notify": ["finance-data"],
   "owner": "Finance data team",
   "why": "Payments Recon is read at 08:30 by Finance ops",
   "ref": "agreed with Finance ops, Jira DATA-1234",
   "from": "2026-12-01"},
  {"id": "risk-auth", "ds": "blob:lake/raw/auth_events/",
   "every": "5m", "max_gap": "15m", "hours": "00:00-24:00",
   "tier": "critical", "notify": ["risk-data"]},
  {"id": "fpa-budget", "ds": "sql:dw/DW/stg.Budget",
   "every": "1M", "bday": 3, "by": "12:00", "period": "M",
   "tier": "important", "notify": ["fpa"]},
  {"id": "sales-daily", "ds": "pbi:report:Sales/Sales Daily",
   "every": "1d", "days": "Mon-Fri", "by": "08:00", "tier": "critical", "notify": ["sales-bi"]}
]}
```

| Field | Meaning |
|---|---|
| `ds` | a dataset key (6.1.1), a report or model, or a pattern (`sql:dw/DW/fin.*`: each match gets its own check) |
| `every` + when | `1d` with `by` and `days`; `1h` with `by: ":20"` (minutes past the hour); `1w` with `day` and `by`; `1M` with `bday` (business day N) or `day` (calendar day) and `by`; `5m` with `max_gap` |
| `period` | **which** data must be there by then: `D` (today's), `D-1` (yesterday's, the usual case for a morning load), `H-1`, `W-1`, `M`, `M-1`. Without it, Radar uses the period rule of 6.6. |
| `tier` | `critical` (alert when at risk and when missed), `important` (alert when missed), `watch` (dashboard only) |
| `grace` | how long after `by` before it counts as missed (default 0) |
| `notify` | alert routes from `alerts.json` (7.5): **teams**, not people |
| `owner`, `why`, `ref` | who fixes it, why it matters, where it was agreed (a Jira key or a page). Shown in every alert, so an alert carries its own context. |
| `from`, `until` | when the commitment applies; time travel uses the one valid at T |

**How a commitment changes the state (6.8):**

| At T | No commitment | With a commitment |
|---|---|---|
| before the usual time | `waiting` | `waiting` (and shows `due by 06:30`) |
| after the usual time, before `by` | `late` (amber) | `later than usual` (amber, no alert) |
| `by` + `grace` passed, data not there | `late` / `missing` | **`missed`** (red, alert) |
| arrives after `by` | `fresh` | `fresh`, and the period is recorded as **met late** (`+22m`) |
| something upstream failed, or ETA (6.4) is after `by` | `waiting` | **`at risk`** (amber, alert for `critical`) |

**When there is no schedule and no history**, the commitment alone is enough.
The crawler (7.1.1) opens the dataset's window 2 hours before `by` (or from the
start of the business day) and keeps probing until the data is seen. After 30
days of events, Radar also shows the usual time it learned.

**Deadlines flow upstream.** A commitment on a report or a curated table gives
each dataset it depends on a **needed-by** time:
`needed_by(x) = min over its committed descendants d of (by(d) - p50 duration of the path x -> d)`.
For example, `Payments Recon by 08:30` -> `Finance model needed by 08:20` ->
`dw.FactPayments needed by 08:05` -> `raw/payments/ needed by 07:42`. Needed-by
times are not alerts. They feed `at risk` (an upstream past its needed-by time
puts the commitment at risk early), crawler priorities, and the incident impact
score. In the dashboard they show as a thin `needed by 07:42` line.

**Suggested commitments.** For a dataset with 30 or more days of history,
Radar can propose one: `by` = p95 arrival + 15 min, rounded up to 5 min, with
the on-time rate it would have had ("met on 29 of the last 30 days"). A person
accepts, edits or rejects it. Nothing is promised on anyone's behalf.

**Commitment health.** Per commitment and per group: on-time rate over 30 and
90 days, average and worst lateness, and the root causes of misses (from the
incidents). This is the number to bring to a conversation with the owning team:
"`raw/payments/` missed 06:30 on 4 of the last 20 working days, 3 times because
of the SSIS lease."

**Editing.** In the dashboard (9.5): click a dataset -> **Commitment** -> set
`by`, days, tier, routes, and a short reason. The hub validates it (the dataset
exists, the time parses, the routes exist), writes `commitments.json` atomically,
and appends the change to `changes.jsonl` (6.5). Bulk changes go through
`goui radar config import` (with a diff and a confirmation) or a reviewed pull
request on the exported folder.

**To the helper.** The crawler needs commitments to open windows for datasets
with no known schedule. The hub sends a compact list (id, dataset index,
cadence, `by`, period; about 12 bytes each): as a sealed `in\radarcfg.gdk` file
next to `ack.gdk` when the drive is up (disktalk, read by its known name, max 64
KB), or as a typed `radar cfg` diff when you are at the desk. Commitments only
change **when** existing read-only checks run and in which order. They cannot
add commands or targets that are not already in the map (7.1). If the helper
has an older list, it crawls with its default windows. That is slower to notice,
but safe.

### 6.11 Sources, layers and timestamps: how Radar knows when data arrived

Source data comes in many ways: flat files on a VM's network disk, API pulls, web
scraping (CSV, XLSX), database extracts, SharePoint, blob storage, S3, SFTP. Each
leaves a **timestamp in metadata** that Radar can read without opening the data.
This section says which timestamp to use for each kind of source and layer, how
to tell that a file is complete, and how to record **which** timestamp was used
and **when** Radar saw it.

#### 6.11.1 The layers and what each one leaves behind

```text
 SOURCE                  LANDING (optional)        STAGING                 PERSISTENT
 network disk, API,  ->  raw files as received ->  cleaned, typed      ->  Delta / Snowflake /
 web, DB, SharePoint,    (blob, ADLS, S3,          (SQL stg.*, Delta       SQL tables that
 blob, S3, SFTP          network disk)             silver, Snowflake STG)  reports read
 ---------------------   ----------------------    ---------------------   ---------------------
 file mtime/ctime,       object Last-Modified,     writer run end,         Delta commit time,
 API response time,      creation time, marker     MAX(updated_at),        Snowflake LAST_ALTERED,
 scraper run end,        files, blob metrics       Delta commit,           MAX(updated_at),
 DB change time          (your metrics)            row count change        writer run end
```

Every layer is a dataset in the Map (6.1). A source file is seen at its origin
when Radar can reach it, **and** at landing. The gap between the two is the
**landing lag**, a metric in its own right (6.11.5).

#### 6.11.2 Timestamp options per kind of source

Best first. The first one the dataset has is used, and the others are kept as
cross-checks when they are cheap.

| Source | Arrival time (`how`) | Complete when | Notes and traps |
|---|---|---|---|
| **Flat file on a VM network disk** (UNC or mapped drive, seen from the helper) | `fs.arrived` = **max(CreationTime, LastWriteTime)** | size and LastWriteTime unchanged over 2 probes 60 s apart, **or** a marker file (`.done`, `_SUCCESS`, `.ok`), **or** the file can be opened with no sharing (no writer holds it) | A **copied** file keeps the source's LastWriteTime but gets a new CreationTime (Windows copy, robocopy `/COPY:DAT`), so LastWriteTime alone can say "arrived yesterday". A file **overwritten in place** keeps its old CreationTime. The max of the two is right in both cases. The share can hang: probes run on a guarded worker with a timeout (the disktalk drive worker, [plan-disktalk.md](plan-disktalk.md)), and a hang gives `unknown`, never `missing`. |
| **API pull** (ADF copy, a script) | where it lands: the landed object's time; else `adf.activity.end` of the copy that succeeded (with rows copied) | the writer activity succeeded with rows > 0, or the landed object exists and is complete | The API's own "data as of" (a response field or header) is the **source** time. It is kept when the pipeline logs it (`src_asof`). |
| **Web scraping** (CSV, XLSX) | the scraper run end (job or task run) and the saved file's time | the run succeeded and the file is non-empty | Optional: an HTTP `HEAD` on the source URL for `Last-Modified` or `ETag`, to know when the **website** changed, not when we fetched it. That is an outbound call from the remote: off by default (open question 13.21). |
| **Database extract** (SQL Server, Oracle, Postgres, Snowflake as a source) | in order: `col.max:<updated_at>` if the table has a trustworthy column; CDC or change tracking commit time (`sys.fn_cdc_map_lsn_to_time`); temporal table period; else the extract run end | the extract run succeeded | SQL Server `sys.dm_db_index_usage_stats.last_user_update` is tempting but resets at restart and needs `VIEW SERVER STATE`: a hint only. A row-count change (`sys.dm_db_partition_stats`) is a cheap "something changed" signal. |
| **SharePoint / OneDrive** | Graph `driveItem.lastModifiedDateTime` (and `createdDateTime`) | the item's size is stable over 2 probes, and it is not checked out | Needs a Graph token through `az` (open question 13.20). Excel autosave changes the time on every edit: for workbooks people edit, use the **version** history or a "published" folder. |
| **Blob storage / ADLS Gen2** | `blob.metrics` (your metrics: arrival and update), else `blob.created` / `blob.last_modified` from a prefix listing | the expected blob or marker exists; for append blobs, `Last-Modified` unchanged over 2 probes | Listing a big prefix is expensive: list **only today's partition** (`raw/orders/2026/12/21/`), never the root. |
| **S3** | `s3.last_modified` from `list-objects-v2` with a prefix | marker object or stable size | Read through the **AWS CLI with a named profile** (like `az` and `databricks`: an external program that keeps its own credentials). `LastModified` is the upload completion time: a multipart upload appears only when it is complete. |
| **SFTP** | `sftp.mtime` from a directory listing | size stable over 2 probes, or a marker file | Read through the OpenSSH `sftp` client in batch mode (`ls -l` of an allowlisted folder) with the user's key and a **pinned host key**. `ls -l` shows only minutes for recent files and only the date for old ones (`prec: m` or `d`). Many servers keep the sender's mtime: compare with the time the file first appeared in a listing (`seen`). |
| **Pipeline runtime** (any of the above when nothing else is visible) | `adf.activity.end`, `dbx.task.end`, Snowflake task end (`TASK_HISTORY`), SQL Agent step end (`msdb.dbo.sysjobhistory`) | the run succeeded **and** wrote rows (when the run reports it) | The run end is when the writer **finished**, usually seconds after the data landed. It is the most reliable signal for tables written by a known job. |

#### 6.11.3 Timestamp options for staging and persistent tables

| Store | Best signal (`how`) | Watch out |
|---|---|---|
| **Delta (Databricks)** | `delta.commit`: the newest entry of `DESCRIBE HISTORY <table> LIMIT 20` whose `operation` writes data (`WRITE`, `MERGE`, `UPDATE`, `DELETE`, `STREAMING UPDATE`, `CREATE OR REPLACE TABLE AS SELECT`, `COPY INTO`), with `operationMetrics` (rows written) | **Skip maintenance commits**: `OPTIMIZE`, `VACUUM`, `ZORDER`, `SET TBLPROPERTIES`, `ANALYZE`. They move the table's time without new data. The Unity Catalog table `updated_at` is a **metadata** time (schema or properties), not a data time. |
| **Snowflake** | `snowflake.last_altered` from `INFORMATION_SCHEMA.TABLES` (cheap, current) | `LAST_ALTERED` also moves on DDL and may move on maintenance. Confirm with a **row count or bytes change** in the same row, or with `col.max:<loaded_at>`. `ACCOUNT_USAGE` views lag by up to 45 min to 3 h: not for detection. Read through the Snowflake CLI with a named connection, like the other CLIs. |
| **SQL Server / Azure SQL / Synapse** | the writer run end (ADF stored procedure or copy activity, SQL Agent step); else `col.max:<load_ts>` | No reliable "last data change" in metadata. Row count from `sys.dm_db_partition_stats` as a change signal. |
| **Any table with an `updated_at` or `loaded_at` column** | `col.max:<column>` (`SELECT MAX(col)`, nothing else) | Only if the column is **set by the load** (not copied from the source system), indexed or on a small partition, and in a known time zone. The discovery skill (8.7) checks this in the code. dbt sources with `loaded_at_field` already name it. |
| **Power BI** | refresh history end and status | A successful refresh on stale inputs is still stale (6.3). |

**Agreement checks.** When two signals exist (for example `delta.commit` and
`dbx.task.end`), Radar keeps both. If they differ by more than 10 min, the event
is flagged `disagree`. That usually means a wrong mapping or a maintenance job
counted as data, and it shows in the Review page.

#### 6.11.4 The probe catalogue (`probes.json`)

How each dataset is observed is written down, not guessed at run time:

```json
{"probes": [
  {"id": "pay-sftp", "ds": "file:bank-sftp/outbound/payments_{yyyyMMdd}.csv",
   "kind": "sftp", "target": "bank-sftp:/outbound", "match": "payments_{yyyyMMdd}.csv",
   "time": "sftp.mtime", "complete": {"stable": "60s"}, "period": "name:yyyyMMdd"},
  {"id": "orders-share", "ds": "file:\\\\fs01\\drops\\orders\\orders_{yyyyMMdd}.csv",
   "kind": "fs", "target": "drops-orders", "match": "orders_{yyyyMMdd}.csv",
   "time": "fs.arrived", "complete": {"marker": "orders_{yyyyMMdd}.done"}, "period": "name:yyyyMMdd"},
  {"id": "raw-orders", "ds": "blob:lake/raw/orders/", "kind": "blob",
   "target": "lake-raw", "prefix": "orders/{yyyy}/{MM}/{dd}/", "time": "blob.metrics",
   "fallback": "blob.last_modified", "complete": {"marker": "_SUCCESS"}, "period": "path"},
  {"id": "gold-sales", "ds": "delta:main.gold.sales_daily", "kind": "delta",
   "target": "prod", "table": "main.gold.sales_daily", "time": "delta.commit",
   "cross": "dbx.task.end", "period": "param:run_date"},
  {"id": "fact-pay", "ds": "sql:dw/DW/dw.FactPayments", "kind": "feed",
   "time": "adf.activity.end", "writer": "PL_FINANCE_DW/Load_FactPayments", "period": "param:date"}
]}
```

- `target` is an **alias** that the helper resolves from its own allowlist
  (`drops-orders` -> `\\fs01\drops\orders\`; `lake-raw` -> a storage account and
  container; `bank-sftp` -> a host, user and pinned host key). A probe can never
  name a path, host or table outside the helper's allowlist.
- Probes read **metadata only**: names, sizes, times, marker existence, and for
  tables `MAX(<column>)`, history entries and row counts. They never read rows
  or file contents.
- Like the watch schedule (7.1), `probes.json` is **installed on the remote by a
  person**. The host and the discovery skill only **propose** probes; they cannot
  add one over the link.
- **Planned (not implemented):** a probe can be tried before it is installed: `goui remote radar probe-test
  <id>` (or the MCP tool) returns its last 10 observations and what each rule
  decided, with nothing recorded.

#### 6.11.5 Recording where a time came from, and learning from it

Every event carries `how`, `prec`, `probe` and `seen` (6.6). From them Radar
computes metrics about **Radar itself**, per dataset, per probe and per source
kind, on a "Monitoring quality" page:

| Metric | From | What it tells us |
|---|---|---|
| **Detection lag** p50 / p90 | `seen - t` | Is the crawler too slow for this dataset? (Goal: under 10 min in the window.) |
| **Probes per detection** | probe calls in the window / updates found | Are we polling too often, or too early? |
| **Wasted probes** | probes after the period was already seen | Should be 0 with short-circuiting (7.1.1). |
| **Landing lag** | landing `t` - source `t` | How long a file waits between the source and our lake. |
| **Layer lag** | staging `t` - landing `t`, persistent `t` - staging `t` | Where the morning's time goes. |
| **Signal mix** | share of events per `how` | How much of the map rests on weak signals (`fs.modified`, `col.max`, inferred) instead of explicit ones (run end, `delta.commit`). |
| **Disagreement rate** | events flagged `disagree` | Wrong mappings, maintenance commits counted as data. |
| **Clock skew** | `t > seen`, or file server times ahead of the helper | Server clocks that would make "on time" wrong. |
| **Precision gaps** | `prec` of `m` or `d` on critical commitments | Where an SFTP minute-level time is not good enough for a tight promise. |

These metrics feed the discovery skill's "tune" mode (8.7) and the weekly review
(7.5).

#### 6.11.6 Probe code on the helper

One small interface, one file per kind, each with the same timeout, budget and
audit:

```go
// internal/shellx/radar/probe
type Obs struct {
    Key      string    // object name or table
    T        time.Time // the chosen timestamp
    How      string    // "fs.arrived", "blob.last_modified", ...
    Prec     byte      // 's', 'm', 'd'
    Size     int64     // -1 if unknown
    Complete bool      // completeness rule met
    Alt      map[string]time.Time // other timestamps seen in the same call (cross-checks)
}
type Prober interface {
    Probe(ctx context.Context, p Probe, period string) ([]Obs, error)
}
```

| Kind | How | Dependency |
|---|---|---|
| `fs` | `GetFileAttributesEx` / `FindFirstFile` with a pattern, on the guarded drive worker (timeout, `CancelSynchronousIo`) | none (syscalls) |
| `blob` | Blob REST `List Blobs` with a prefix (`Creation-Time`, `Last-Modified`, size) and your blob metrics files; AAD token through `az` | none (net/http) |
| `s3` | `aws s3api list-objects-v2 --profile <p> --prefix ...` | the AWS CLI on the remote |
| `sftp` | `sftp -b - -o StrictHostKeyChecking=yes` with `ls -l <folder>` | OpenSSH (built into Windows) |
| `sharepoint` | Graph `GET /drives/{id}/root:/{path}` and `/children` | none (net/http), token through `az` |
| `delta` | `DESCRIBE HISTORY` through the `dbx` family (5.5), as a **fixed statement template** with an allowlisted table name, never free SQL | the Databricks CLI |
| `snowflake` | a fixed `INFORMATION_SCHEMA.TABLES` query through the Snowflake CLI with a named connection | the Snowflake CLI |
| `sql` | `MAX(<column>)`, partition row counts, CDC time, through the existing `sql` family with fixed templates | existing |
| `feed` | ADF activity runs, Databricks runs, Snowflake `TASK_HISTORY`, SQL Agent history | existing families |

Each kind has a fake for tests (a temp folder with set file times, a fake CLI,
an `httptest` server) (12).

### 6.12 Normal behavior: warnings from statistics (arrival time, volume, run time)

Commitments (6.10) cover what someone promised. For everything else, Radar
learns what **normal** looks like from history and warns when today is
different: later than usual, or with an unusual number of rows. These are
**warnings**, not misses. They show in the dashboard and in the morning brief,
and they raise an alert only where a route asks for it.

#### 6.12.0 Two time checks, side by side

Every dataset can be late in two different ways, and Radar shows them separately:

| | Against the **required** time | Against the **normal** time |
|---|---|---|
| Comes from | a commitment someone set (6.10): `by 06:30` | statistics of past arrivals (6.12.1): median 05:12, p95 05:31 |
| Needs | a person to configure it | 10 periods of history, nothing else |
| Before the time | `at risk` when the ETA or an upstream failure says it cannot make it | - |
| After the time | **`missed`** (red) | **`later than usual`** (amber), then `much later than usual` |
| Alerts | yes, by tier (`critical`, `important`) | only when a route asks for it (6.12.3) |
| Meaning | a promise is broken; someone downstream is affected | something changed; worth a look before it becomes a miss |

Both can apply at once. Usually the normal-time warning comes **first**
(05:31 > p95) and gives early notice before the required time (06:30). On the
box: `later than usual · due 06:30`. When the normal time is **after** the
required time (the promise is tighter than reality), Radar flags the commitment
itself in the weekly review: "met on 12 of 20 days, normal arrival 06:41 is after
due 06:30".

#### 6.12.1 Normal arrival time

- **Baseline**: the arrival times (`t`, first update of each period, `n = 1`) of
  the same weekday over the last 8 weeks for daily data, of all days in the last
  30 days as a second view, of the last 12 weeks for weekly data, of the last 12
  months for monthly data, and of the last 7 days by hour for hourly data.
  Holidays and periods marked "expected" are left out.
- **Robust statistics**: the median and the p90 / p95, not the mean, so one
  bad morning does not move the baseline.
- **Warnings**:

| Warning | When | Shown as |
|---|---|---|
| `later than usual` | not there by the p95 of its baseline (at least 10 min after the median) | amber `later than usual · normally 05:12, p95 05:31` |
| `much later than usual` | not there by p95 + the baseline spread (p95 - p50) again | amber, stronger; morning brief |
| `earlier than usual` | arrived before the p5 by more than 30 min | info: a partial file or a wrong period is possible |
| `slower than usual` | a writer runs longer than usual (6.12.4) | amber on the arrow |

- **Cold start**: no warnings before 10 periods of history; the box shows
  `learning (6 of 10 days)`.
- **Drift**: when the median moves by more than 20 min over 2 weeks, Radar says
  so ("stg.Orders now arrives about 25 min later than in November") and, for a
  committed dataset, suggests reviewing the commitment.

#### 6.12.2 Volume checks: rows and size compared with earlier periods

**Where the numbers come from**, cheapest first, all without reading data rows:

| Signal | From | For |
|---|---|---|
| rows written by the run | ADF copy output (`rowsRead`, `rowsCopied`, `rowsSkipped`), stored procedure output when it logs a count | everything ADF writes |
| rows in the commit | Delta `operationMetrics` (`numOutputRows`, `numTargetRowsInserted`, `numTargetRowsUpdated`, `numTargetRowsDeleted`) | Delta tables |
| table rows | Snowflake `INFORMATION_SCHEMA.TABLES.ROW_COUNT`, SQL Server `sys.dm_db_partition_stats` | Snowflake and SQL tables |
| rows of this period | a fixed template `SELECT COUNT(*) WHERE <period column> = @period` on an allowlisted table and column; only where the cheaper signals are missing, and only an aggregate | tables with a period column |
| file size, file count | the listing (`fs`, `blob`, `s3`, `sftp`, SharePoint) | files |
| content hash | blob `Content-MD5` or S3 `ETag` (metadata, not content) | files: "the same file as yesterday" |

**What is checked**, per period, against a baseline of comparable periods (same
weekday over 8 weeks for daily data, last 12 for weekly and monthly, last 7 days
by hour for hourly):

| Check | Rule (defaults, per dataset adjustable) | Level |
|---|---|---|
| `empty` | 0 rows, or a 0-byte file, when the baseline is never 0 | **problem** (red) |
| `drop` | rows below 50% of the baseline median, or below the baseline minimum minus 3 MAD | warning |
| `spike` | above 200% of the median, or above the maximum plus 3 MAD (often duplicates, a full reload, or a rerun appended twice) | warning |
| `same as last` | the same row count **and** size or hash as the previous period (a resent old file, or a load that did not refresh) | warning |
| `rows read != rows written` | copy `rowsRead` - `rowsCopied` - `rowsSkipped` > 0, or skipped rows above their normal | warning |
| `table shrank` | the total table rows went **down** on a table that only grows | warning |
| `period missing in the table` | the table was updated, but the count for this period is 0 | **problem** |

- **Seasonality**: month-end, quarter-end and Mondays are compared with their own
  kind (same weekday, same business day of the month). A dataset can declare
  other seasons in `overrides.json` (`"season": "bday"`).
- **Learning from people**: a warning can be marked **expected** with a reason
  (a holiday, a known reload, a migration). That period is then left out of the
  baseline, so it does not teach the wrong normal.
- **Downstream echo**: a `drop` in `raw/orders/` followed by a `drop` in
  `stg.Orders` and `gold.sales_daily` is shown as one finding at its first
  dataset, like failures (7.3).
- **Stored with the event**: `rows`, `bytes`, `files` and the baseline used
  (median, MAD, n), so time travel shows "rows 51,234 (normal 49,800-53,100)".

#### 6.12.3 Where the warnings go

- **Box**: a small badge on line 3 (`rows -62%`, `later than usual`), amber.
- **Side panel**: the arrival chart (9.4) gets the median and p95 lines; a
  **volume chart** shows rows per period over its baseline band.
- **Today page** and the **morning brief**: "unusual" items after the failures.
- **Alerts**: only when a route asks for them: `{"warn": ["drop", "empty",
  "later-than-usual"]}` on a route in `alerts.json`, or `"volume": "critical"` on a
  commitment, which turns `empty` and `drop` into `missed`-level alerts for
  that dataset. The default is the dashboard only, to keep alerts rare and
  trusted.

#### 6.12.4 Run time: how long pipelines, activities and jobs take

Every run is stored with its timing (`runs\2026-12.jsonl`, 6.5), not only
pipelines but also the steps inside them, because the slow part is usually one
activity:

```json
{"run":"#c3d4e5f6","lvl":"activity","parent":"#a1b2","name":"PL_STAGE_ORDERS/Copy_Orders",
 "start":"2026-12-21T05:05:02Z","end":"2026-12-21T05:13:40Z","status":"Failed",
 "queue":34,"exec":484,"rows":51234,"bytes":18874368,"dow":1,"period":"2026-12-21","src":"adf"}
```

| Field | Meaning |
|---|---|
| `lvl` | `pipeline`, `activity`, `dbx.job`, `dbx.task`, `ssis.package`, `pbi.refresh`, `sql.agent.step`, `snowflake.task` |
| `queue` | seconds **waiting** before work started: ADF queue and integration runtime start, Databricks cluster start or pool wait, SSIS IR queue |
| `exec` | seconds of real work; `end - start = queue + exec` |
| `rows`, `bytes` | the volume the run handled (6.12.2), so time can be compared per row |

Where the times come from: ADF activity runs (`durationInQueue`, `executionDuration`
in the output), Databricks run and task `setup_duration` / `execution_duration` /
`cleanup_duration`, SSISDB `catalog.executions`, Power BI refresh history, SQL
Agent history, Snowflake `TASK_HISTORY`. All of them come from feeds the crawler
already reads (7.1.1). No extra calls.

**Baselines**: per pipeline, activity and task, the same weekday over 8 weeks
(and the last 30 runs as a second view): median, p90, p95, MAD, and the **time
per million rows** where rows are known. Failed and cancelled runs, holidays and
runs marked "expected" are left out.

**Warnings**:

| Warning | When | Why it matters |
|---|---|---|
| `running long` (live) | a run **still in progress** passes its p95 (and at least 5 min over the median) | the earliest sign of a late dataset: the ETA (6.4) moves, and a commitment can go `at risk` before anything fails |
| `slower than usual` | finished, with `exec` over p90 x 1.5, and not explained by volume (time per row also high) | a slower query, a skewed partition, a smaller cluster |
| `slow because of volume` | `exec` high, but time per row normal | info: more data than usual (links to the volume check) |
| `long queue` | `queue` over its p95 and over 5 min | an integration runtime or cluster start problem, not the pipeline |
| `faster than usual` | `exec` under the p5 by more than half, with fewer rows or skipped steps | info: often a partial load or a step that did nothing |
| `getting slower` | the median of the last 2 weeks is 25% above the 8 weeks before | slow drift that will break a commitment one day; shown in the weekly review |
| `timeout risk` | a run's p95 is within 20% of the activity's configured timeout | a future failure that can be fixed now |

**Where they show**: on the arrow (the chip shows `22m · usual 9m`), in the side
panel as a duration chart over the baseline band with `queue` and `exec`
stacked, on the Timeline page (bars longer than their usual ghost bar), and in
the morning brief. Alerts only where a route asks (`"warn": ["running-long"]`)
or when the delay puts a critical commitment `at risk` (7.5). The run-time
warning then appears as the alert's cause.

#### 6.12.5 Limits

Counts and sizes tell that something is different, not whether it is wrong.
Radar does not check values, duplicates by key or business rules here. Those
stay in the triage tools (`sql.dups`, 5.9) and in the teams' data tests. A
`COUNT(*)` for a period is a query on production data. It runs only from fixed
templates, on allowlisted tables, in the dataset's window, under the same budget
as the other probes (open question 13.22).

## 7. Layer 3: Radar

### 7.1 The watch on the helper

The helper runs a fixed, read-only schedule from `radar.json` on the remote:

```json
{
  "factories": [{"sub": "...", "rg": "rg-data", "df": "adf-prod"}],
  "dbx": ["prod"], "pbi": {"workspaces": ["Finance", "Sales"]},
  "every": {"failures": "10m", "peak": {"from": "04:00", "to": "10:00", "every": "5m"},
            "runs": "1h", "dbx": "15m", "pbi": "30m", "map": "02:00"},
  "followups": {"per_failure": 20, "per_hour": 200},
  "while_locked": "pause"
}
```

- On each `failures` tick: new failures -> `adf.why` -> rule follow-ups. The
  triage packet is ready before anyone looks.
- The schedule is set **only** in the file on the remote. The host can pause,
  resume and trigger "now" (`radar pause|resume|now`, 2-3 bytes). It cannot add
  commands to the schedule over the link.
- Every call goes through the same families, allowlists, redaction, caps and
  audit as an interactive call. Limits on follow-ups keep a bad night from
  turning into a storm of API calls.
- Output: `events.jsonl` on the remote (failure, recovered, late, run delta,
  refresh, map delta), each with a sequence number.

#### 7.1.1 The crawler: watch closely when an update is expected

The crawler is part of the watch. It finds update times (6.6) without polling
every dataset all the time. It uses two tools:

- **Feeds** (cheap, one call covers many datasets): ADF activity runs updated
  since the last cursor (one query per factory), Databricks runs completed since
  the last cursor (one `jobs list-runs` per workspace), new lines or files in the
  **blob metrics** since the last offset, and Power BI refresh history for the
  models in their window. A feed call returns the updates of every dataset it
  covers at once.
- **Probes** (one call, one dataset): a blob prefix listing, a metrics lookup, or
  a `sqlprobe`. They are used only for datasets that no feed covers, and only when
  the dataset is **in its window**.

**When each dataset is watched** (business time zone):

| Cadence | In window (until this period's update is seen) | After it is seen | If it is late | Sweep outside the window (catches reruns and restatements) |
|---|---|---|---|---|
| `5m` | always: every 5 min (from the feed) | n/a | keep 5 min; flag after 2 missed intervals | n/a |
| `1h` | always: every 5-10 min | wait for the next hour | keep 5 min until the next hour | n/a |
| `1d` | from the start of the business day (or 1 h before the earliest arrival seen in 60 days, whichever is earlier), every 5-10 min | stop until tomorrow's window | every 10 min until the missing time, then every 30-60 min until the end of the day | every 2 h |
| `1w` | on the expected weekday, from the start of the day, every 10 min | stop until next week | once a day until it arrives | once a day |
| `1M` | on the expected day (business day N), from the start of the day, every 15 min | stop until next month | once a day until it arrives | once a week |
| `irregular` | n/a | n/a | n/a | from the feeds only (every 15 min) |

- **Feed rate follows demand**: each feed runs at the fastest interval any of its
  datasets needs **right now**. At 03:00 with nothing in a window, the ADF feed
  runs every 15 min; during the 04:00-07:00 morning window, every 5 min.
- **Priorities**: datasets upstream of a report whose SLA is close are polled
  first.
- **Commitments open windows** (6.10): a committed dataset with no known
  schedule is watched from 2 h before its `by` (or the start of the business
  day), every 5 min. Its upstream datasets are watched from their needed-by
  time. `critical` commitments go before everything else when the budget is
  short.
- **Budget**: at most N calls per source per hour (`radar.json`
  `budget: {adf: 30, dbx: 30, blob: 120, pbi: 20}` per 10 min), with jitter so
  calls do not all fire at :00, and backoff on 429 or throttling. When the
  budget is short, probes are dropped before feeds, and lower-priority datasets
  before higher ones.
- **Stop and wake**: a dataset that has its current period goes idle until its
  next window opens. The crawler keeps one timer list sorted by "next check",
  not a loop over every dataset.
- **Restatements**: an update for an older period, found by a feed or a sweep,
  becomes a `restate` event. Time travel then shows the old period as changed at
  that time.
- **Crawler gaps**: the crawler writes a heartbeat every minute. After a restart,
  gaps are **backfilled from the feeds**, which have history (ADF keeps runs for
  45 days, Databricks for 60 days; the blob metrics keep theirs). Events found
  this way keep their true `t` but a late `seen`. If something cannot be
  backfilled, the gap is marked **uncertain**, shown hatched on the time slider.
- **Bootstrap**: on the first run, the crawler backfills 60-90 days from the feeds
  to learn the cadences. That is a one-time transfer of a few MB, sent over the
  drive (disktalk).
- **Link cost**: events are compact (about 25 bytes each in jsonb, with 5-minute
  series sent as runs). A normal day is about 10-30 KB, sent over the drive or in
  idle pulls.

**Short-circuit: stop checking what already arrived, but accept a second
update.** Each dataset has one small state machine per period:

```text
            window opens                first complete update seen
  idle ───────────────────▶ expecting ─────────────────────────────▶ arrived ──▶ (idle until next window)
                               │  every 5-10 min (feeds first,          │
                               │  probes only if no feed covers it)      │ settle check (optional, once)
                               │                                         │ sweep every 2 h (cheap, feeds)
                               ▼ late / missed (keep checking,           ▼
                             overdue    slower after the missing time)   extra update -> event n = 2, 3, ...
```

- **Short-circuit**: once the period's first **complete** update is seen
  (6.11.2: stable size, a marker, or a successful writer run), the dataset
  leaves the fast schedule at once. No more probes for it until the next window.
  That is where most of the saved calls come from: on a normal morning, about 90%
  of daily datasets arrive near their usual time and cost 1-3 checks each.
- **One answer covers many**: a feed call that shows a writer succeeded
  short-circuits every dataset that writer produces. A probe is only made for
  datasets no feed explains.
- **More than one update per period is normal**: a second load, a correction or
  a rerun gives an event with `n = 2` (6.6), not an error. Commitments and "met"
  use the **first** complete update. "Last updated" and freshness downstream
  use the **latest**. The history chart shows every update as a tick.
- **Settle check** (optional, per dataset): for datasets that history shows are
  often written twice (for example, a partial file then the full one), one extra
  check 15-30 min after arrival catches the second write without going back to
  the fast schedule.
- **Sweeps** stay cheap: every 2 h from the feeds only, to catch late extra
  updates and restatements. They never reopen the fast schedule unless an
  `n > 1` update changes the row count by more than the volume rules allow
  (6.12.2).
- **Expected count**: a dataset can declare `"updates_per_period": 2` (two loads a
  day, for example). Then it short-circuits only after the second update, and a
  missing second update is `late` like any other.

### 7.2 Getting results to the host without typing

**Not built yet.** The helper writes `events.jsonl` on the remote, but neither the
disktalk `radar` stream nor `radar pull` exists, and the "on demand" pull is not
wired to `radar_today`. Today the host gets a failure packet through
`POST /api/radar/triage` and map rows through `POST /api/radar/map/ingest`.

1. **Over the drive** (preferred, needs disktalk D1): the helper ships events as
   a continuous `radar` stream (small chunks, flushed every 2 min). The host
   collector hands them to radar ingest. **No foreground, no typing.**
2. **Idle pull** (fallback): the host types `radar pull <seq>` (about 4 bytes;
   the reply is a few KB, deflated and jsonb) only when the host user has been
   idle for 2 min (`GetLastInputInfo`), outside quiet hours, and at most every
   15 min. Typing stops at once if you touch the keyboard (the existing safety:
   a red code stops typing).
3. **On demand**: opening the dashboard or calling `radar_today` from Claude
   triggers a pull if the last data is older than 15 min, after asking.

### 7.3 Incidents

**Implemented** (`internal/radar/incidents.go`, `triage.go`): incidents by signature
and day, states `open`, `recovered`, `acknowledged`, `resolved`, `muted`, notes and
the Jira key, one incident and one alert per cause. Operations are `ack`, `note`
and `resolve` (`radar_ack` and the others, or `POST /api/radar/incidents/{id}/{op}`).
Recurring badges are not built.

- An **incident** is one root cause (one signature) on one day. Its members are
  the top-level runs whose chain ends in that signature.
- **Symptoms merge into causes.** A `dependency` failure whose upstream is in
  another incident's failed or late set is attached to that incident as a
  symptom. A morning with 1 root failure and 6 dependency-check failures shows
  **one** incident with 6 blocked pipelines, not 7 separate problems.
- States: `open` -> `recovered` (automatic, 5.2) / `acknowledged` (a person) /
  `resolved` (a person, with a note and an optional Jira key) / `muted` (known
  issue, until a date).
- **Recurring**: the same signature on 3 of the last 7 days gets a badge and its
  history, and Radar suggests a ticket for a permanent fix (drafted by Claude,
  created only after confirmation).
- **Jira** stays the source of truth for the work. An incident stores the Jira
  key and shows the issue status (read).

### 7.4 Impact

From the incident's leaf, Radar walks **downstream**: the stores the failed
pipeline writes (or would have written), the pipelines blocked by `checks`, then
the Databricks jobs, curated tables, PBI datasets, reports and dashboards.

For each affected report or dashboard: `stale since` (or `will be stale at`),
the critical path, SLA slack, the audience (teams from `audience.json`) and the
owner team. Each incident gets an impact score:
`sum over reports (audience weight x SLA breach x 1, or 0.3 if no breach)`.
Incidents are sorted by that score, so the one that blocks the CFO's morning
dashboard comes before a failed archive job.

### 7.5 Alerts: when a critical dataset is late

**Implemented:** `at-risk` and `missed` alerts from a failure packet (one per
commitment, period and kind), tier routing, quiet hours, dedup and the Windows
toast, in `alerts` log; read through `radar_alerts` and the Alerts tab. **Not
implemented:** the per-minute evaluation, `still-missed`, `landed`, `blind`.

Alerts come from **commitments** (6.10), not from every failure. A failure that
endangers nothing promised stays on the Today page. A late critical dataset
interrupts someone.

**Kinds:**

| Kind | When | Tier | Example |
|---|---|---|---|
| `at-risk` | before `by`: the writer failed, an upstream is past its needed-by time, or the ETA (6.4) is after `by` | `critical` | `AT RISK · dw.FactPayments due 06:30 · cause: raw/payments/ lease failure 04:02 (#13) · ETA unknown until fixed` |
| `missed` | `by` + `grace` passed and the period is not there | `critical`, `important` | `MISSED · dw.FactPayments (20 Dec data) due 06:30, not there at 06:40` |
| `still-missed` | a reminder every 60 min, at most 3, until it arrives or someone acknowledges | same | `STILL MISSED (1h10) · ...` |
| `landed` | the data arrived after an alert | same | `LANDED 06:52 · dw.FactPayments, 22 min late` |
| `blind` | Radar cannot tell: no heartbeat from the helper for 15 min while a critical commitment's window is open | always | `RADAR BLIND since 05:48 · cannot check 3 critical commitments due before 07:00` |

`blind` matters. Radar never says "on time" when it simply has no news. If the
RDP session drops, the drive is gone, or the helper stops, the dashboard turns
grey and the commitments in their window show `unknown`, not green.

**One cause, one alert.** Alerts are grouped by incident (7.3). When
`raw/payments/` fails and puts `dw.FactPayments`, `Finance model` and `Payments
Recon` at risk, there is **one** alert that names the cause and lists the three
commitments with their times, not three alerts. An alert's key is
(`commitment`, `period`, `kind`); the same key never fires twice.

**Evaluation.** The hub evaluates alerts **every minute** with the same state
engine as time travel (6.8), at T = now. Alerts are therefore replayable and
testable: running the engine over a past day gives exactly the alerts that day
would have raised. Every alert is appended to `alerts\2026-12.jsonl` with its
state changes (`raised`, `sent`, `acknowledged`, `resolved`), so time travel also
shows which alerts were up at T.

**How fast.** An update is noticed within the crawler interval (5-10 min in the
window, 7.1.1) plus the drive flush (2 min, 7.2). A `missed` alert therefore
fires at most about 12 min after `by` + `grace`. An `at-risk` alert from a failure
fires about as fast, usually long before `by`.

**Routes** (`config\alerts.json`):

```json
{"routes": {
   "finance-data": {"dashboard": true, "toast": true,
                    "draft": {"to": "teams:Finance data / alerts"},
                    "quiet": "22:00-04:00", "note": "a team channel, not a person"},
   "risk-data":    {"dashboard": true, "toast": true}
 },
 "defaults": {"remind_every": "60m", "remind_max": 3, "group_by": "incident"},
 "calendar": "holidays.json"}
```

**Channels, in the order they can ship:**

1. **Dashboard**: a bell with the open alerts, the banner, and a browser
   notification (Notification API on the localhost page) while the dashboard is
   open. Acknowledge or mute from there.
2. **Host notification**: a Windows notification from the hub (a tray icon
   through `Shell_NotifyIcon`, plain syscalls, no dependency). It works with the
   dashboard closed.
3. **Teams, Slack or e-mail: drafted, then sent by a person.** Radar prepares
   the message (who, what, cause, impact, the commitment's `ref`, the dashboard
   link). You see the preview and press **Send**. This follows the Company rule
   that outbound messages need a preview and a confirmation (10.8).
4. **Automatic posting** to a team channel, only if it is approved (open
   question 13.17). It would then be listed with Company's other approved
   automated reports. A webhook URL or token would be kept in the Windows
   Credential Manager, never in `config\` or in a repo.

**What an alert says** (names and times only, no data values):

```text
MISSED · dw.FactPayments · data for 20 Dec was due 06:30 (Mon-Fri, critical)
Cause:  raw/payments/ failed 04:02, blob lease (incident #13, recurring 3 of 7 days)
Impact: Finance model (refresh 06:15 used old data), Payments Recon (SLA 08:30, Finance ops)
Owner:  Finance data team · agreed: Jira DATA-1234
Next:   break the lease (preview first), rerun PL_FINANCE_EXT -> radar link #13
```

**Noise control.**

- **Quiet hours** per route: nothing is pushed in that window. The alert waits
  and goes out at the end of the window if it is still open.
- **Holidays**: no checks on days the calendar marks as off.
- **Mute** a commitment until a date (a known outage) with a reason. A muted
  check still shows in the dashboard.
- **Flapping guard**: an `at-risk` that clears within 10 min is not sent again
  in the same period.
- **Weekly review**: commitments that alerted on more than 30% of days. Either
  the promise or the pipeline needs fixing; Radar suggests a new `by` from the
  history (6.10).

**Limits to be honest about.** The alerts run on the **host** (your machine).
They work only while it is on, the hub is running and the RDP session (with the
drive) is connected. A 06:30 alert needs all three at 06:30. That fits a
personal early-warning tool, **not** an on-call system. If the team wants alerts
that wake someone up, the check must run somewhere that is always on and is
reviewed for that (open question 13.18). The `blind` alert at least makes the
gap visible.

## 8. AI layer: Claude on top of the tools

### 8.1 MCP tools (host, `internal/mcp/radar.go`)

| Tool | Does |
|---|---|
| `radar_today [day]` | the day's incidents, worst impact first (read-only from the radar folder; no pull) |
| `radar_incident <id>` | **planned, not implemented**: full triage packet, impact, history of the signature, runbook link |
| `radar_why <run>` | live `adf.why` through the helper |
| `radar_lineage <node> [direction up\|down] [depth]` | node keys upstream or downstream (no edge sources yet) |
| `radar_impact <node>` | downstream nodes plus the commitments that name one of them (no audiences yet) |
| `radar_eta <target> [due]` | ETA, critical path, slack when `due` (RFC3339) is given |
| `radar_find <text> [max]` | search nodes by name (pipeline, table, report) |
| `radar_brief [day]` | the morning brief text: incidents with roots, runs, matching commitments, latest notes, Jira keys; posted nowhere |
| `radar_alerts` | the alerts raised, newest first |
| `radar_propose from,to[,kind] or rule, why, confidence` | files an edge or rule suggestion for the Review page (never used until a person accepts) |
| `goui_remote_adf`, `goui_remote_dbx`, `goui_remote_blob`, `goui_remote_sql` | the triage recipes (`adf.copy`, `dbx.run`, `ssis.errors`, `blob.show`, `sql.dups`, ...); there are no per-recipe `adf_copy`-style tools |
| `radar_ack`, `radar_note`, `radar_resolve` | local incident state (writes only to the radar folder, refused while the hub holds its lock) |
| `fix_break_lease` | **planned, not implemented**; the fix exists only as `goui remote fix lease` (5.8) |

The tools read the folder named by `GOUI_RADAR_DIR`; `radar_why` goes through the
helper.

### 8.2 Workflows, as a project skill (`.claude/skills/radar-triage/`)

- **Morning brief**: read `radar_today`; for each incident by impact: what broke
  (root, in one line), why (log in two lines), what it blocks (reports,
  audiences, slack), recommended action (runbook) and whether it already
  recovered. The result is a short brief in the conversation and in the
  dashboard's "Brief" panel. **It is not posted anywhere automatically.**
- **Explain a failure**: chain, log tail, the data involved (source and
  destination, from the map), similar past incidents and how they were resolved
  (from notes).
- **What feeds this dashboard / what does this table affect**: answered from the
  map, with confidence shown.
- **Drafts**: a Jira ticket for a recurring incident, or a Teams or Slack message
  to a report's audience ("Sales Daily is late, ETA 09:40"). They are drafts:
  under Company rules the full text is shown and a person confirms before
  anything is sent or created.

### 8.3 AI-assisted lineage

For gaps (notebooks without Unity Catalog lineage, procedures with dynamic SQL,
PBI native queries), Claude reads the code (fetched by the helper,
size-capped, redacted) and proposes edges with the evidence lines. The proposals
go to the `map-suggested` log (`radar_propose`, or `POST /api/radar/suggestions`)
and show in the dashboard's **Review** page. A person accepts or rejects. Implemented:
an accepted edge is added to the map directly (not through `overrides.json`), and
the decision is audited in `config\changes.jsonl`. Nothing the AI suggests is used
in impact until a person accepts it.

### 8.4 AI-assisted rules

For `unknown` failures, Claude proposes a rule (category, regex, follow-ups,
runbook) with the failure that motivated it. A person adds it to `rules.json`
through a normal reviewed change. The classifier gets better from real failures,
under review.

### 8.5 Runbooks

Confluence has **no runbooks today** for ADF triage, SSIS leases or Databricks
failures (searched 2026-12-21). Proposal: one Confluence page per category
(section 4), drafted from this plan and from resolved incidents' notes. They are
published only after the team reviews them, and rules link to them by page id.
Until then, `docs/runbooks/<category>.md` in the repo.

### 8.6 Guardrails

- Claude sees metadata and **redacted** error text only, never table rows.
  `sql.dups` sends counts unless raw mode was allowed on the helper.
- Every suggestion shows its evidence (the rule that matched, the log lines, the
  edge source).
- All tools are read-only, except local incident notes and the confirmed lease
  break.
- An in-dashboard "Ask Claude" button that calls the Claude API directly from
  goui is **not** in scope. The dashboard gives a ready prompt to paste into
  Claude Code or Claude Desktop, which already have the MCP tools. A built-in
  call needs its own approval (open question 13.7).

### 8.7 Skill: `radar-discover`, from ETL code and logs to a crawler setup

Writing `probes.json`, cadences and period rules by hand for hundreds of
datasets is the slowest part of onboarding. A project skill
(`.claude/skills/radar-discover/`) lets Claude do the reading and proposes the
setup. A person reviews and installs it.

**Inputs.**

1. **The ETL code**, from repos cloned on the host (open question 13.19): ADF
   ARM or JSON (pipelines, datasets, linked services, triggers), Databricks
   bundles and job JSON, notebooks, dbt projects (`sources.yml` with
   `loaded_at_field` and `freshness`), SQL procedures, Snowflake tasks, pipes and
   stages, Python and PowerShell scripts (scrapers, `robocopy`, SFTP jobs),
   Task Scheduler or SQL Agent definitions.
2. **What Radar already sees**, through the MCP tools (read-only): the map, the
   run history, the update log with `how` and `seen`, the inferred cadences, and
   `probe-test` results (**planned**: no `probe-test` command or MCP tool exists;
   there is no `radar_probe_test` tool).

**Steps** (each a checklist in the skill, with subagents for large repos):

1. **Inventory writers.** For every pipeline, job, notebook, procedure and script:
   what it reads and **writes** (`Copy` sinks, `saveAsTable`, `MERGE INTO`,
   `COPY INTO`, `INSERT INTO`, `to_csv`, `robocopy` targets, SFTP `put`), with
   file and line as evidence.
2. **Name the datasets** with the keys of 6.1.1 and give each a **layer**
   (source, landing, staging, persistent).
3. **Find the schedule** where it exists (trigger recurrences, cron, job
   schedules, Task Scheduler) and compare it with the observed arrivals. Where no
   schedule is visible, say so: these are candidates for a commitment (6.10).
4. **Choose the timestamp** for each dataset with the ranking of 6.11.2 and
   6.11.3. Check that an `updated_at` column is **set by the load** (not copied
   from the source) before proposing `col.max`. Flag Delta tables with
   scheduled `OPTIMIZE` (maintenance commits to skip).
5. **Choose completeness and period rules**: marker files the code writes
   (`_SUCCESS`, `.done`), date patterns in paths and file names, run parameters
   (`run_date`, `windowStart`).
6. **Try it** (once `probe-test` exists): run it on each proposed probe (read-only, nothing
   recorded) and compare the last 10 observations with the run history. Mismatch
   -> lower confidence, explained.
7. **Write the proposal**: `proposals/probes-<date>.json` plus a review report
   (one row per dataset: probe, `how`, completeness, period rule, window,
   confidence, evidence links, open questions). Nothing is installed.

**Tune mode.** On an installed setup, the skill reads the monitoring-quality
metrics (6.11.5) and suggests changes: open the window later (empty probes
before arrival), use a feed instead of a probe, add a settle check (frequent
`n = 2`), replace a weak signal (`fs.modified`) with a better one (`delta.commit`),
or review a commitment whose normal arrival is after its due time.

**Guardrails.**

- It reads code and metadata. It never runs pipelines, notebooks or scripts,
  and never queries data beyond what `probe-test` would do (metadata and
  allowlisted counts).
- Connection strings, keys, passwords and SAS tokens in the code are **never**
  copied into the proposal or the report. They are referenced by their linked
  service or secret scope name only, and masked if quoted.
- The output is a proposal. A person reviews it in the Review page and installs
  it on the remote (6.11.4). Every installed probe keeps its evidence and
  confidence.

## 9. The web dashboard

### 9.1 Where it runs

**Implemented differently:** the Radar page is served by the hub itself
(`goui radar serve`, `cmd/goui/radar.go`, embedded `radar.html` and `radar.js`, one
localhost origin, strict CSP; a non-loopback address is refused). The JSON API is
`/api/radar/...` (`health`, `incidents`, `map/find`, `map/lineage`, `map/columns`,
`map/ingest`, `eta`, `brief`, `alerts`, `warnings`, `triage`, `config/{name}`,
`suggestions`), protected by a per-run token in the `X-Radar-Token` header. `goui
dashboard` only shows a read-only Radar summary at `/api/radar`, fetched from the
hub with `GOUI_RADAR_URL` (default the hub's address) and `GOUI_RADAR_TOKEN`.

The design was: inside the existing `goui dashboard`, with pages and a JSON API under
`/api/radar/...`, protected by a per-run token (like godisktalk's web UI). Vanilla JS and SVG,
embedded with `go:embed`, no CDN (the host may be offline), and a strict CSP.
Light and dark themes.

### 9.2 Pages

**Implemented tabs** (`radar.html`): Today, Flow map (lineage as layers, time bar
with as-of, compare, play and issues strip, group lens), Timeline (ETA of a target),
Reports (the commitments table), Review, Columns, Brief, Alerts, Warnings. Explorer
and History below are not built, and the pages below are mockups of the design.

**Today** (the morning view):

```
+------------------------------------------------------------------------------------------+
| RADAR  Mon 21 Dec 2026  08:12   last data 08:10 (drive)     [Brief] [Pull now] [Theme]  |
|------------------------------------------------------------------------------------------|
|  3 open      2 recovered      1 late      4 reports at risk      12 symptoms merged      |
|------------------------------------------------------------------------------------------|
| [!] #12  copy.sink.dup   impact 8.4                         first 03:15   recurring 3/7  |
|     PL_Master_Daily > PL_Sales_Load > PL_Stage_Orders > Copy_Orders                      |
|     Violation of PRIMARY KEY 'PK_Orders' in dbo.Orders   (rule sql-pk-violation)         |
|     api:orders/v2/orders  ->  sql:dw/Staging/dbo.Orders                                  |
|     Blocks: 6 pipelines   Stale: Sales Daily (SLA 08:00, -1h40), Exec KPIs (SLA 09:00)   |
|     Next: dedupe the source batch, rerun PL_Sales_Load        [Runbook] [ADF] [Ask Claude]|
|------------------------------------------------------------------------------------------|
| [!] #13  ssis.lease      impact 5.1                                          04:02       |
|     PL_Finance_Ext > SSIS_Export_GL      lease on raw/finance/gl_20261221.csv (leased)   |
|     Next: break lease, rerun                         [Preview lease break] [ADF] [Runbook]|
|------------------------------------------------------------------------------------------|
| [~] #14  dbx.workflow    impact 2.0      job nightly_features  task enrich_customers     |
|     Py4JJavaError ... AnalysisException: [TABLE_OR_VIEW_NOT_FOUND] ...  (40 lines)       |
|------------------------------------------------------------------------------------------|
| [late]  PL_Risk_Agg running 1h52 (p90 55m) -> Risk Monitor ETA 09:25, SLA 09:00          |
+------------------------------------------------------------------------------------------+
```

**Flow map**: datasets as boxes, transforms as arrows, pipelines and jobs as
frames. The full design is in 9.3, and a clickable mockup is in
[mockups/radar-flow.html](mockups/radar-flow.html).

**Timeline**: a Gantt of today's runs against their typical band (p50 to p90),
SLA lines per report, the critical path, and a "now" line. Late items stand out
before they fail.

**Reports**: one row per report or dashboard: workspace, last refresh, **data as
of** (the true freshness: the oldest upstream completion), SLA, slack, status,
audience, owner team.

**Explorer**: search any node; the panel shows its definition summary, schedule,
a 30-day duration sparkline and success rate, upstream and downstream, and recent
incidents.

**History**: incidents per day (heatmap by category), top recurring signatures,
time to recover, failure rate by category and by pipeline folder.

**Review**: AI-suggested edges and rules waiting for a person.

**Brief**: the last morning brief (8.2), with a copy button.

### 9.3 The data flow visual

Open [mockups/radar-flow.html](mockups/radar-flow.html) in a browser for the
clickable version (made-up names, no real data).

#### Anatomy

```
  SOURCES          RAW                          STAGING                          CURATED                           REPORTS
 ┌────────────┐   ┌ PL_Ingest_Orders · 04:55 ─┐   ┌ PL_Stage_Orders · 05:00 ───┐   ┌ job sales_gold · via PL_Sales_Load ┐
 │ API        │   │          ┌──────────────┐ │   │            ┌─────────────┐ │   │               ┌──────────────────┐ │   ╭───────────────╮
 │ Orders API ├───┼─[Copy]──▶│ BLOB · raw   ├─┼───┼─[Copy ✕]──▶│ SQL · dw    ├─┼───┼──┐            │ DELTA · main     ├─┼──▶│ REPORT        │
 │ src: ERP   │   │   4m     │ raw/orders/  │ │   │  dup key   │ stg.Orders  │ │   │  ├─[nb_sales]▶│ gold.sales_daily │ │   │ Sales Daily   │
 └────────────┘   │          │ 05:04        │ │   │            │ STALE       │ │   │  │    12m     │ STALE            │ │   │ SLA 08:00     │
                  │          └──────────────┘ │   │            └─────────────┘ │   │  │            └──────────────────┘ │   ╰───────────────╯
                  └───────────────────────────┘   └────────────────────────────┘   └──┼────────────────────────────────┘
                                                     stg.Customers (other frame) ─────┘
```

Boxes are datasets, `[chips]` on the arrows are transforms, and the frames are
the pipelines or jobs that produce what is inside them. The semantic-model
column between Curated and Reports is left out here to keep the sketch narrow.

#### Datasets: the boxes (the most visible thing)

- **Line 1**: a small store chip (`API`, `SQL · dw`, `BLOB · raw`, `DELTA · main`,
  `SFTP`, `PBI model`, `REPORT`) and a health dot.
- **Line 2**: the dataset name, in bold (`stg.Orders`, `raw/orders/`,
  `gold.sales_daily`). This is the largest text on the screen.
- **Line 3**: the state today: `written 05:04 (usual 05:00)`, `not written today`,
  `as of yesterday 05:52`; for sources, the system (`src: ERP`); for reports, the
  SLA and the audience team.
- **Sources** have a thicker left edge and the system name, so the start of every
  flow is obvious. **Reports** have a rounded "screen" shape and the audience.
- **Health**: a neutral border when fine; red when its writer failed; amber and
  dashed when **stale** (not written today, or written before its own inputs were
  ready: `stale-but-green`); blue while being written.

#### Transforms: the arrows (quiet, but readable)

- A thin arrow from each input dataset to the output dataset. When a transform
  has several inputs, they **join at a small chip** just before the output (the
  chip is the transform), then one arrow continues to the output.
- The chip shows a kind glyph and a short name: `Copy`, `nb_sales_daily`,
  `ƒ usp_FactPayments`, `SSIS Payments_Export`, `↻ refresh`. The duration goes
  under it in small text (`12m`). The ADF activity name, the notebook path, the
  runs and the logs are in the hover card and the side panel.
- **Failed** transform: a red arrow and a red chip with `x` and the category
  (`dup key`, `lease`, `notebook error`). That is where an incident points.
- **Confidence**: solid for high, dashed for medium (parsed code), dotted for
  suggested (not accepted yet; hidden by default).
- **Dependency checks** are thin grey dotted lines from a frame to the dataset it
  waits for, labelled `waits for`.

#### Containers: the frames (background)

- A light rounded frame around the datasets a pipeline or job **produces** and
  the arrows that produce them. The header is in small caps: the pipeline name,
  the breadcrumb of its parents, the schedule and the typical duration
  (`PL_Sales_Load · Master_Daily › Sales_Load · 05:00 · ~42m`).
- Frame tints: ADF pipelines in neutral blue-grey, Databricks jobs in neutral
  orange-grey, Power BI workspaces in neutral yellow-grey. The tint is very light
  and never competes with the health colours.
- When a pipeline failed, only its **header** turns red, so the frame stays light
  and the failed arrow inside stays the focus.
- A toggle switches frames off (pure lineage) or groups by leaf pipeline
  (default) or owner team.

#### Parents: root colour, pipeline tree and lens

Parents get three light touches instead of boxes:

```text
 ┌▌PL_STAGE_ORDERS ─────────────┐     ┌▌JOB SALES_GOLD ─────────────────┐
 │▌MASTER_DAILY › SALES_LOAD ①  │     │▌MASTER_DAILY › SALES_LOAD ②     │   ▌ = the root's colour tab
 │   ──Copy──▶ [ stg.Orders ]   │ ──▶ │   ──nb──▶ [ gold.sales_daily ]  │   ① ② = run order in the parent
 └──────────────────────────────┘     └─────────────────────────────────┘

 Pipelines (side panel)                 click a node = lens on the map
 ▾ ● PL_MASTER_DAILY      ✕ 05:13        all leaf frames under it stay lit and
   ▾ ● ① PL_INGEST          ok            numbered in run order (1, 2, 3...);
       ● ① PL_INGEST_ORDERS   1 dataset   everything else dims
   ▾ ✕ ② PL_SALES_LOAD     failed
       ✕ ① PL_STAGE_ORDERS    1 dataset
       ○ ② job SALES_GOLD     2 datasets (blocked)
```

1. **Root colour tab**: every leaf frame has a small coloured tab in its
   header, one colour per **top-level** pipeline. Frames that run together
   under the same master share a colour, so they read as a family without a box.
   The colours are muted, never red, amber, green or blue (the health colours),
   and the root's name is also written in the header, for colour-blind readers.
2. **Breadcrumb with order**: the header shows the path from the root
   (`MASTER_DAILY › SALES_LOAD`) and the frame's order among its siblings. A
   failed ancestor is marked `✕` in the breadcrumb.
3. **Pipeline tree and lens**: a **Pipelines** panel lists the tree with each
   node's status at T, its run time, and how many datasets it produces. Hovering
   or clicking a node turns on a **lens**: the frames of every leaf under it
   stay lit and get a number in run order, and the rest of the map dims.
   Clicking a frame header selects its leaf in the tree and opens its path.
   Selecting a dataset shows its writer's full path in the side panel
   (`PL_MASTER_DAILY › PL_SALES_LOAD › job SALES_GOLD`).

The Timeline page shows the same tree as an indented Gantt (root, parents,
leaves, with their datasets listed at the leaf rows). There, run time and order
read naturally (6.12.4).

#### Lanes and layout

- Columns by **layer**, left to right: Sources, Raw, Staging, Curated, Semantic,
  Reports. A dataset's layer comes from rules (store and path patterns) and
  overrides. When it is unknown, the dataset gets the column after its furthest
  input.
- **Compound layered layout** (computed in Go): (1) assign columns by layer;
  (2) order datasets in each column so that members of a frame are next to each
  other (frames are moved as blocks), then by the barycenter of their inputs to
  reduce crossings; (3) place chips just before their outputs; (4) draw each frame
  as the bounding box of its members plus padding. Inputs from other frames enter
  from the left edge. The positions are cached by dataset key, so the map does not
  jump from one day to the next.

#### Interactions

- **Click a dataset**: its full upstream (back to the sources) and downstream (to
  the reports) stay bright; everything else fades. The side panel shows: the
  location, the layer and owner, who writes it and when (usual time, today),
  what reads it, the **sources it comes from**, and the **reports that show it**.
- **Click a report**: the same, plus a **trace strip** under the map: the path as a
  breadcrumb with times, for example
  `Orders API 04:58 → raw/orders/ 05:04 → stg.Orders ✕ → gold.sales_daily (stale) → Sales model (stale) → Sales Daily (SLA 08:00)`.
  That one line answers "why is this number wrong today".
- **Click an incident** (on Today): the map opens on the failed arrow, with its
  downstream (the blast radius) highlighted.
- **Hover an arrow chip**: the transform card: kind, ADF activity or notebook
  path, container, last run, duration against p50 and p90, status, error line,
  and links (ADF Monitor, Databricks run).
- **Zoom levels**: *Systems* (one box per source system and per layer, counts on
  the arrows), *Datasets* (the default), *Detail* (with technical datasets and the
  activity names on the chips).
- **Filters**: one report's lineage, a source system, a team, "only what is broken
  or late today", a search box for any dataset name.

#### Alternatives considered

| Option | Why not as the main view |
|---|---|
| Pipeline-centric DAG (pipelines as nodes) | It hides the data, and the data is what people ask about. Kept as a filter and as frames. |
| Sankey diagram | Good for volumes, but it cannot show failures, frames or many-to-many transforms clearly. A volume overlay can come later. |
| Lanes per pipeline (swimlanes) | A dataset read by many pipelines would repeat in many lanes. |
| Bipartite graph (datasets and transforms both as boxes) | It is accurate, but doubles the boxes and gives transforms as much weight as data. The chip on the arrow keeps the transform small. |

#### Accessibility

Health is never shown by colour alone: failed has `x`, stale has a dashed
border and the word `STALE`, and running has a small spinner. Text contrast is
AA in light and dark themes, and everything clickable is reachable with the
keyboard (Tab through datasets, Enter to focus, Esc to clear).

### 9.4 Time travel

A time bar sits above the Flow map (and filters Today, Reports and Timeline the
same way):

```
 As of  Mon 21 Dec 2026 07:30  [Live]      |◀ day  ◀ 1h  ◀ 5m  ▶ play  5m ▶  1h ▶  day ▶|   [as known then]
 ┌─────────────────────────────────────────────────────────────────────────────────────────────────────────┐
 │▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▃▃▅▅▃▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▃▅███▇▇▇▇▇▇▇▇▇▇▇▇▇│   issues strip (red failed, amber late)
 │ Sat 19             Sun 20                         Mon 21    ▲ 07:30                                      │
 │ ·  ·· ··· ·  ·     ·  ·· ··· ·  ·                 ·  ·· ·×  ┃                                           │   update ticks (× = failure)
 └─────────────────────────────────────────────────────────────────────────────────────────────────────────┘
 Jump to: now · today 06:00 · yesterday 08:00 · SLA times (08:00 Sales Daily, 08:30 Payments Recon, 09:00 Exec KPIs)
```

- **Scrub** the slider: every box, arrow and report changes to its state at that
  moment (6.8). The banner shows the counts at T (`2 failed · 1 late · 3 reports
  at risk`).
- **Issues strip**: a thin heat bar over the slider showing how many things were
  failed or late at each moment. The bad mornings and outages stand out at a
  glance, and clicking one jumps there.
- **Play**: replays a period quickly (1 s = 5 min), so you can watch a morning
  unfold: files arrive, pipelines go blue, a failure turns red, downstream boxes
  turn amber one by one.
- **Step** by 5 min, 1 h or a day, or **to the next or previous event** (keys `,`
  and `.`).
- **Boxes at T** show their cadence (`5m`, `1h`, `1d`, `1w`, `1M`) and, on line 3,
  `data for 20 Dec · updated 05:14 (2h16 ago)`, `waiting · usual 05:15` or
  `late 25 min`.
- **Side panel at T**: an **update history** chart for the selected dataset,
  shaped by cadence:
  - daily, weekly and monthly: one dot per period at its arrival time of day,
    over the usual band (p50 to late), with missed periods as hollow red markers;
  - hourly: the minute of arrival in each of the last 24 hours;
  - 5 min: a 6-hour strip with a tick per update and red gaps.
- **Compare** (A/B): pick two times and see what changed between them (which
  datasets got new periods, what broke, what recovered).
- **Deep links**: `?at=2026-12-21T07:30` (with the selection) opens the same
  view, so you can share "this is what it looked like at 07:30" (the localhost
  URL; a shared dashboard is open question 13.9).

The mockup ([mockups/radar-flow.html](mockups/radar-flow.html)) has the time bar,
the issues strip, play and the update history charts, on three days of made-up
events. It also has the group filter (6.9) and commitments with alerts (9.5).

### 9.5 Commitments and alerts in the dashboard

- **On the box**: a committed dataset shows its due time in the top line
  (`by 06:30`, bold when `critical`). After a miss, the box is red with
  `MISSED 06:30 · +40m`. A box that is late against its usual time but still
  before `by` stays amber with `later than usual · due 06:30`.
- **Side panel, Commitment**: the due time, days, period, tier, routes, owner,
  why and ref, plus the **source of each time**: `promised 06:30 (commitment,
  set by Finance data on 1 Dec)` next to `usual 05:50, p90 06:02 (learned from 60
  days)`. An **Edit** form (time, days, period, tier, routes, reason; the reason
  is required) saves through the hub. Below it: the on-time record of the last
  30 periods (a dot each: met, met late, missed) and the needed-by time when a
  downstream commitment sets one.
- **No commitment yet**: the panel offers `Suggest: by 06:15, met on 29 of 30
  days` with **Use** and **Edit**.
- **Bell and Alerts page**: the open alerts (grouped by cause), with
  Acknowledge, Mute until, Draft message (preview, then send by hand), and the
  alert history. In time travel, the bell shows the alerts that were open at T.
- **On the time bar**: a small bell mark at each alert, so a past morning shows
  when Radar first warned and how much ahead of the miss.
- **Commitments page**: every commitment in one table (filterable by group, tier
  and owner) with its on-time rate over 30 and 90 days, its last miss and its main
  cause. Export to CSV.

## 10. Security and compliance

1. **Read-only by default.** The new families (`dbx`, `blob`) only read; the only
   write is the lease break (5.8), opt-in on the helper, allowlisted, previewed
   and confirmed on the host, and audited on both sides.
2. **Least privilege** for the remote identity, one role per need: Data Factory
   Reader; Storage Blob Data Reader on the allowlisted containers (plus a
   lease-capable role only where the fix is enabled); `ssis_logreader` on SSISDB;
   `VIEW DEFINITION` for `sql.refs`; Power BI Viewer on the workspaces in scope.
   A bug in goui then cannot do more than these roles allow.
   - **Databricks**: the CLI acts as **the user who ran `databricks auth login`**
     for that profile, with all of that user's rights. The command allowlist
     (5.5.2) is defense in depth, not the boundary. Prefer a login with
     **CAN VIEW** on the jobs in scope (a read-only account or group). If the
     profile belongs to a person with write rights, that must be a conscious
     decision (open question 13.10).
3. **Redaction** of error text and logs on the helper, before anything leaves:
   the existing card-number and e-mail masks, plus:
   - duplicate key values (`The duplicate key value is (...)` -> `(?)`);
   - **query strings of every URL removed** (SAS `sig=`, API keys in URLs);
   - long digit runs (over 8 digits) and anything that looks like a token
     (`Bearer `, `AccountKey=`, `Password=`);
   - stack trace lines cut to 200 characters.
4. **Tokens**: ARM and Power BI tokens stay in helper memory, never on the link,
   in logs or in the audit. Databricks credentials stay in the Databricks CLI's
   own profile and token cache on the remote. goui never reads them, and the
   `auth`, `tokens` and `secrets` command groups are refused.
5. **Metadata is internal confidential** (server aliases, table and pipeline
   names). The host stores it under a user-only ACL, and the dashboard listens
   on `localhost` only. Hosting it for the team (a shared web app) would need its
   own review.
6. **Audiences are teams, not people.** No viewer lists, no personal usage data.
   Report view counts, if ever wanted, come only from aggregate usage metrics and
   need sign-off.
7. **Unattended reads** (the watch) run under the same audit as interactive calls.
   Whether they may run while the remote session is locked is open question 13.1
   (default `pause`).
8. **No automatic outbound messages.** Briefs and alerts are never posted to
   Slack, Teams or e-mail without a preview and a confirmation. If an automatic
   daily post is wanted, it needs the same explicit approval that Company gives
   to its existing automated reports. Late-dataset alerts (7.5) are not covered
   by the current approved exception (the transaction success rate reports);
   they stay drafted-and-confirmed until compliance approves them (13.17).
9. **Config changes are audited.** Every change to commitments, alert routes,
   groups and overrides is appended to `config\changes.jsonl` with the Windows
   user, the time, the old and new values and a required reason. Commitments
   hold names, times and team names only: no data values, no personal contacts
   (routes name team channels; who is on call stays in the team's own tooling).

## 11. Phases

### Phase R0: facts (no code merged)

Status: **open.** Helper scripts and the checklists exist (`scripts/radar-r0-facts.ps1`,
`scripts/radar-r0-followup.ps1`, [radar-r0.md](radar-r0.md), [r0-gather.md](r0-gather.md)); the
real facts have not been recorded here.

- [ ] Factories in scope; pipeline count; maximum Execute Pipeline depth; how
      folders map to layers.
- [ ] 20-30 recent failures: activity type, error code and **normalized** message
      (no data values) for each daily failure type. They become the seed rules and
      the test fixtures.
- [ ] SSIS: Azure-SSIS IR with SSISDB, or SQL Agent? Where the execution id
      appears. Read access to SSISDB.
- [ ] How dependency checks are built (control table, Lookup + If + Fail,
      Validation, tumbling window), with one example of each.
- [ ] Databricks: workspaces; the CLI version on the remote (v0.200 or later);
      a profile per workspace created with `databricks auth login`; how long a
      login lasts before it needs a new one; Unity Catalog enabled; jobs started
      by ADF and on their own schedule.
- [ ] Power BI: does a user token from `az` work from the remote (conditional
      access)? Build permission for `executeQueries`? Admin Scanner API?
- [ ] Blob: the containers where leases get stuck; the role the remote identity
      has.
- [ ] The reports that matter, their SLA, their audience team and owner team
      (from you and the business).
- [ ] The **promises that exist today** (which dataset, by when, for whom), even
      informal ones, and which are critical: the first `commitments.json`.
- [ ] Source inventory: which sources use a VM network disk, API, scraping, a
      database, SharePoint, blob, S3 or SFTP; for each, one real file or table
      and the timestamps its metadata really shows (copy semantics, SFTP
      precision, Delta maintenance commits, Snowflake `LAST_ALTERED` behavior).
- [ ] Where the ETL code lives (repos) and whether it can be cloned on the host.
- [ ] Compliance answers for section 13.

### Phase R1: triage tools

Status: **implemented, tested on fixtures** ([radar-notes.md](radar-notes.md)): all recipes
below, the classifier, the `dbx` and `blob` families, CLI and MCP (`goui_remote_adf`,
`goui_remote_dbx`, `goui_remote_blob`, `goui_remote_sql`). Open: `rules.json` is not loaded by the helper,
the helper has no `-dbx-exe` flag, and the "done when" has not been run on real failures.

- [ ] `adf.why`, `adf.failures` (with recovered), `adf.copy`, `adf.deps`.
- [ ] Classifier with `rules.json`, signatures, redaction additions.
- [ ] `dbx` family: CLI runner (profile injection, environment scrub, command
      allowlist, login-expiry mapping), aliases from `GOUI_DBX_*`, `dbx.run`,
      `dbx.runs`, `dbx.job`, `dbx.jobs`, `dbx.health`, `dbx.status`, the read-only
      passthrough.
- [ ] `ssis.errors`, `ssis.recent`; `blob.show`, `blob.leased`, `blob.ls`;
      `sql.pk`, `sql.dups`, `sql.refs`, `sql.fresh`.
- [ ] CLI: `goui remote adf why|failures|copy|deps`, `goui remote dbx ...`,
      `goui remote blob ...`; compact codes (recipe names in the word table);
      MCP tools.
- [ ] Done when each of the six daily failure types, on a real failure, gives the
      root chain, the real log and the data involved in **one command**, in under
      30 s end to end, using at most 1.5 KB on the link.

### Phase R2: the lease fix

Status: **implemented except the MCP tool** (`fix_break_lease`): `-fix lease`,
`GOUI_FIX_LEASE_ALLOW`, `goui remote fix lease` with preview and `confirm=<token>`.

- [ ] `-fix lease`, the allowlist, `goui remote fix lease` with preview and `-yes`,
      MCP `fix_break_lease` with confirm, and audit on both sides.
- [ ] Done when a stuck lease from a real SSIS failure is broken from the host
      after a preview, and the before and after states are in both audit logs.

### Phase R3: the Map

Status: **mostly implemented on the host** (store, graph, cadence, state at T, timing,
commitments, holidays, column lineage parsers, volume and run-time warnings, groups
scope) and in the helper (`map.adf`, `map.observed`, `map.sql`, `map.pbi`). Not
implemented: `map.dbx`, `goui radar map|eta|find` CLI (use the dashboard or the MCP tools),
`goui radar config export|import`, the update log writer, group health, run-history ingest.

- [ ] Storage (6.5): append-only JSONL with torn-line recovery, `gob` snapshots,
      atomic config writes, the hub lock, `changes.jsonl`, JSON config with
      validation and last-good fallback, `goui radar config export|import`.
- [ ] Graph store, node and edge keys, `overrides.json`.
- [ ] Power BI model tables (6.3): tables, partitions, measures, calculated
      tables; edges to tables; table-level report links.
- [ ] Column lineage (6.13): column nodes and typed edges from ADF mappings,
      data flows, Unity Catalog, Snowflake `ACCESS_HISTORY`, SQL procedures,
      dbt, Power BI `INFO.*` and DAX references, report definitions;
      `map\columns.jsonl`; upstream and downstream walks.
- [ ] Pipeline tree (6.1.3): `calls` edges from definitions and from runs
      (`invokedBy`, parent run id), sibling order from `dependsOn`, generic
      child instances keyed by parameters, shared children, status rolled up.
- [ ] Harvesters: `map.adf` (hash sync), `map.observed`, `map.sql`, `map.dbx`,
      `map.pbi`.
- [ ] Timing model: run history, p50 and p90, schedules, critical path, ETA,
      SLAs as commitments on reports, `stale-but-green`.
- [ ] Update log (6.6): event format, period inference, bitemporal fields,
      5-minute compaction, host storage.
- [ ] Cadences and expectations (6.7): inference from 60 days, `overrides.json`,
      time zone, holidays.
- [ ] State at T (6.8): datasets, transforms, reports; "as known then".
- [ ] Commitments (6.10): `commitments.json`, every cadence and `period`
      rule, patterns, `missed` / `later than usual` / `at risk` states, needed-by
      propagation, suggestions from history, on-time record, versions valid at T.
- [ ] Sources and timestamps (6.11): `how`, `prec`, `n`, `probe` on events;
      agreement checks; the monitoring-quality metrics.
- [ ] Normal behavior (6.12): arrival baselines and `later than usual`; volume
      signals and checks (`empty`, `drop`, `spike`, `same as last`, read !=
      written, shrank, period missing); seasonality; "expected" marks; run-time
      records at pipeline, activity and task level with queue and execution time,
      and the run-time warnings (6.12.4).
- [ ] Business groups (6.9): `groups.json`, patterns, upstream closure (and
      optional downstream), time-aware scope, group health, seeding from Power
      BI workspaces.
- [ ] CLI: `goui radar map up|down <node>`, `goui radar eta <report>`,
      `goui radar find <text>`.
- [ ] Done when for three real reports the full upstream path down to the source
      systems is shown and the team agrees it is right, and the ETA of a normal
      day is within 15 min of the real finish.

### Phase R4: the watch, incidents and impact

Status: **partly implemented.** Done: the helper watch and its controls, incidents,
the triage loop, `at-risk` and `missed` alerts, delivery rules and the toast, the
probe and crawler libraries (not wired). Not done: the transport (disktalk stream, idle
pull), the crawler running inside the watch, `probe-test`, short-circuit, the other
probe kinds, `in\radarcfg.gdk`, `still-missed`, `landed` and `blind` alerts.

- [ ] Helper watch (`radar.json`, schedule, limits, `events.jsonl`, pause, resume,
      now).
- [ ] Crawler (7.1.1): feeds with cursors (ADF, Databricks, blob metrics, Power
      BI), probes, windows per cadence, demand-driven feed rate, priorities,
      budget, restatements, heartbeat and backfill, bootstrap.
- [ ] Transport: the disktalk `radar` stream; idle pull as the fallback.
- [ ] Incidents: grouping by signature, symptoms merged, recovered, recurring,
      impact score, Jira link (read).
- [ ] Alerts (7.5): evaluation every minute with the state engine, kinds
      (`at-risk`, `missed`, `still-missed`, `landed`, `blind`), grouping by
      incident, dedup keys, quiet hours, holidays, mute, `alerts.jsonl`; the
      Windows notification; drafted messages (sent by a person).
- [ ] Commitments to the helper: `in\radarcfg.gdk` (and `radar cfg` typed),
      crawler windows from `by` and needed-by.
- [ ] Probes (6.11.4, 6.11.6): `probes.json` on the remote with target aliases;
      kinds `fs` (guarded worker), `blob`, `s3`, `sftp`, `sharepoint`, `delta`,
      `snowflake`, `sql`, `feed`; completeness rules; `probe-test`.
- [ ] Short-circuit (7.1.1): the per-period state machine, feeds before probes,
      settle checks, sweeps, `n > 1` updates, `updates_per_period`.
- [ ] Done when, after a night with real failures, the incidents and their packets
      are on the host by 08:00 **without anyone typing**, dependency-check
      failures appear as symptoms of their upstream, and every daily dataset's
      update was seen within 10 min of its real time. Over 10 working days, every
      missed critical commitment raised exactly one `missed` alert within 15 min
      of `by` + `grace`, and no alert fired for a commitment that was met.

### Phase R5: the dashboard

Status: **partly implemented** (tabs listed under 9.2). Missing: Explorer, History,
the commitment edit form, the pipeline tree and Gantt, model tables on the map.

- [ ] Today, Flow map, Timeline, Reports, Explorer, History, Review, Brief.
- [ ] Time travel (9.4): time bar, issues strip, play, steps, update history
      charts, compare, deep links.
- [ ] Group filter on every page; per-group morning brief.
- [ ] Parents (9.3): root colour tab, breadcrumb with order and failed
      ancestors, the Pipelines panel with the lens, the indented Gantt on
      Timeline.
- [ ] Model tables on the map (rows, collapsible, arrows to tables, refresh
      badge); column trace on the map on click; the Columns tab (6.13).
- [ ] Commitments and alerts (9.5): due time on boxes, the Commitment panel
      with the edit form, suggestions, the bell and Alerts page, bell marks on
      the time bar, the Commitments page with on-time rates.
- [ ] Done when the morning check is done from the dashboard alone on 5 working
      days in a row, without opening ADF Monitor except to rerun.

### Phase R6: Claude

Status: **partly implemented.** Done: 12 MCP tools (8.1), the `radar-triage` and
`radar-discover` skills, suggestions with the Review page (`radar_propose`). Not done:
`radar_incident`, runbook drafts, `probe-test`-based validation (so the 80% target is
unmeasured).

- [ ] MCP tools complete; the `radar-triage` skill (morning brief, explain,
      lineage questions, drafts with confirmation).
- [ ] AI-suggested edges and rules with the Review page.
- [ ] Runbook drafts per category for team review and Confluence.
- [ ] `radar-discover` skill (8.7): inventory, timestamps, completeness and period
      rules, `probe-test` validation, the proposal and review report; tune mode.
      Done when, on one real repo, at least 80% of the proposed probes are
      accepted unchanged after review.

## 12. Testing

The tests that exist are named after the code, not the table below: in
`internal/radar` (`store_test`, `cadence_test`, `state_test`, `state_known_test`, `graph_test`,
`commit_test`, `holidays_test`, `triage_test`, `normal_test`, `warnings_test`, `columns_*_test`,
`api_test`, `session_test`), in `internal/shellx` (`classify_test`, `why_test`, `copy_test`,
`adf_failures_test`, `deps_test`, `dbx_*_test`, `blob*_test`, `map*_test`, `radar*_test`), in
`internal/shellx/radar` (schedule, watch, crawler, probes) and `cmd/goui` (`radar_test`,
`radar_watch_test`). The table is the target list; there is no `shortcircuit` test and no live Radar test
(`GOUI_LIVE_RADAR`) yet.

| Test | Covers |
|---|---|
| `why_test.go` | fixtures with real shapes (names made up, no data): 3-level Execute Pipeline chains, ForEach with partial failures (grouped), If plus Fail, Switch, Until timeout, parallel branches with two roots, Skipped activities not taken as roots, depth limit |
| `classify_test.go` | each rule with matching and non-matching messages; priorities; `extract` groups (blob URL, constraint name, execution id); signature normalization (digits, GUIDs, quotes, URLs) |
| `redact_test.go` | SAS query strings, duplicate key values, tokens, long digit runs, card numbers, e-mails, in ADF, Databricks and SSIS message shapes |
| `dbx_test.go` | a fake `databricks` executable (the test binary re-run as the CLI, returning fixture JSON): multi-task runs, `get-run-output` per task with `notebook_output` dropped, cluster start failure, `--page-token` paging; `--profile` always injected and refused in arguments; ambient `DATABRICKS_*` removed from the child; blocked groups and write verbs; the login-expired message mapped to `need: login`; a foreign `runPageUrl` host refused |
| `blob_test.go` | the allowlist; lease states; the fix refused without `-fix lease`, outside the allowlist, and without confirm |
| `map_test.go` | the pipeline tree: 3-level Execute Pipeline chains, a child with two parents, a generic child split into instances by parameters, order from `dependsOn`, status rolled up to the root, a dynamic call seen only in runs; parameterized datasets filled from observed runs; `sql.refs` reads and writes; PBI source expression parsing (`Sql.Database`, native query, Databricks); overrides add and remove edges; AI suggestions ignored until accepted |
| `timing_test.go` | p50 and p90 by weekday; critical path on a DAG; ETA; SLA slack; `stale-but-green` |
| `asof_test.go` | the state at T for each cadence around its window (before usual, waiting, late, missing, not due); restatements; `stale input` decided at write time; report "data as of"; "as known then" with a late `seen`; expectations taken from before T only |
| `cadence_test.go` | inference of 5m, 1h, 1d (with and without weekends), 1w, 1M (business day N with holidays); overrides win; time zone and daylight saving changes |
| `crawler_test.go` | a virtual clock over a simulated day: windows open and close per cadence, idle after the update is seen, feed rate follows demand, the budget drops probes first, backfill after a gap, uncertain gaps marked |
| `groups_test.go` | the scope is members plus the full upstream; patterns; downstream only when asked; shared datasets listed with their other groups; scope at T uses the edges that existed at T; an incident is in a group when its failed dataset or anything it blocks is in scope |
| `store_test.go` | append and replay; a torn last line cut and logged; snapshot + tail equals a full replay; atomic config write survives a kill between write and rename; a second hub refused by the lock; an invalid config keeps the last good one |
| `commitments_test.go` | each cadence and `period` (`D`, `D-1`, `H-1`, `W-1`, `M`, `M-1`) around `by` and `grace`; holidays and business days; `later than usual` vs `missed`; met late recorded; needed-by propagation on a DAG; patterns; the version valid at T; suggestions from history |
| `alerts_test.go` | replay a recorded day with a virtual clock: one alert per (commitment, period, kind); `at-risk` from a failure upstream before `by`; one alert for many commitments with one cause; reminders capped; quiet hours delay and then send; `landed` after a miss; `blind` when the heartbeat stops in a window; nothing sent for a met commitment |
| `columns_test.go` | copy mappings and by-name copies; data flow derived columns; Unity Catalog lineage rows; SQL `INSERT ... SELECT` and `MERGE` column lists; DAX references (`'Table'[Col]`, `[Measure]`, measures of measures); report fields; the upstream walk from a visual field to source columns and the downstream walk from a source column to visuals; `filter` edges kept apart |
| `probe_test.go` | per kind with fakes: a temp folder where a "copied" file has an old LastWriteTime and a new CreationTime (arrival = the max); an in-place overwrite; a file still growing (not complete until stable); marker files; a hanging share gives `unknown`; blob and Graph listings from `httptest`; fake `aws`, `sftp` (minute precision) and Snowflake CLIs; Delta history with `OPTIMIZE` and `VACUUM` skipped; targets outside the allowlist refused |
| `shortcircuit_test.go` | a virtual day: no probe after the first complete update; one feed answer short-circuits all outputs of a writer; a second update recorded as `n = 2` without reopening the window; settle check once; `updates_per_period: 2` |
| `normal_test.go` | baselines by weekday with holidays and "expected" periods left out; `later than usual` at p95; cold start; drift message; run time: `running long` while in progress, `slower than usual` vs `slow because of volume` (time per row), `long queue` from queue time, `faster than usual`, `getting slower`, `timeout risk`; volume `empty`, `drop`, `spike`, `same as last`, read != written, shrank, period missing; month-end seasonality; one finding for a drop echoed downstream |
| `period_test.go` | period from path partitions, run parameters, tumbling windows and `D-1` rules |
| `incident_test.go` | grouping by signature; a dependency symptom merged into the upstream incident; recovered through `isLatest`; recurring 3 of 7; impact score order |
| `dashboard_test.go` | the API golden files; the token is required; nothing is served on a non-loopback address |
| live (opt-in `GOUI_LIVE_RADAR=1`) | `adf.failures`, `adf.why` on the newest failure, `dbx.runs`, `map.adf` hashes, through the real hub and helper; prints counts and sizes only |

## 13. Open questions (owner: you, and compliance where marked)

1. **Compliance:** may the watch read ADF, Databricks, SSISDB and Power BI
   metadata on a schedule, unattended, and may it keep running while the remote
   session is locked?
2. **Compliance / security:** may the remote identity get a role that can break
   blob leases on specific containers? Which containers?
3. Do you want a gated **rerun** later, or is a link to ADF Monitor enough?
4. **Power BI:** is the admin Scanner API available to us (needs a tenant
   setting and an admin or a service principal)? If not, is Build permission on
   the semantic models available?
5. Which reports and dashboards matter, with which SLAs and audiences? Who owns
   that list?
6. Where should runbooks live: a Confluence space (which one), or the repo first?
7. **Compliance:** may redacted error text and metadata be given to Claude
   through MCP (the current setup)? Is an in-dashboard Claude API call wanted later?
8. Is an automatic daily brief to Slack or Teams wanted? It would need explicit
   approval like the existing automated reports.
9. Should the dashboard ever be shared with the team (hosted), or stay a personal
   localhost tool?
10. **Security:** which account logs in to the Databricks profiles on the remote?
    A personal account with write rights, or a read-only account or group with
    CAN VIEW on the jobs? Who logs in again when the login expires?
11. Where are the **blob metrics** (arrival and update times) kept, and in which
    format (a log file per day, a table, one JSON per file)? Can the crawler read
    only what is new (an append blob, or files named by date)?
12. Which **business time zone** and holiday calendar should the expectations use?
13. Which **5-minute** datasets are in scope? They decide most of the event
    volume.
14. How long should the update history be kept (forever for daily and slower is
    cheap; 5-minute series as runs)?
15. Which **business groups** to start with, and who maintains each group's
    member list? Is one group per Power BI workspace a good start?
16. Who **agrees and owns commitments**: the producing team, the consuming
    business team, or both? Where is the agreement recorded (the `ref` field:
    Jira, Confluence)?
17. **Compliance:** may late-dataset alerts be posted **automatically** to a
    Teams or Slack channel (like the approved transaction success rate
    reports), or must each one be sent by a person? Which channels?
18. Is a personal early-warning tool on your machine enough, or does the team
    need alerts that work when your machine or RDP session is off (an always-on
    service, with its own review)?
19. Where does the **ETL code** live (which repos: ADF, Databricks, dbt, SQL,
    scripts), and may it be cloned on the host for the discovery skill?
20. **SharePoint:** may the remote identity get a Graph token (through `az`) with
    read access to the source sites and folders? Which ones?
21. **Compliance:** may a probe make an outbound HTTP `HEAD` request to a
    scraped website to read its `Last-Modified` (off by default)?
22. **Compliance:** may volume checks run `COUNT(*)` for one period on
    allowlisted production tables (aggregates only, in the dataset's window), or
    should they use metadata counts only?
23. Which CLIs can be installed on the remote for the probes: AWS CLI (S3),
    the Snowflake CLI, OpenSSH `sftp` (built in)? Which named profiles or
    connections, and which accounts log in?
24. **Power BI report definitions:** can we read report definitions (the
    PBIR or report JSON with each visual's fields), through the Fabric
    definition API, a scanner option, or exported files kept in a repo? Without
    them, column lineage stops at the model's measures and columns.
25. Is Unity Catalog column lineage (`system.access.column_lineage`) enabled and
    readable by the Databricks login, and is Snowflake `ACCESS_HISTORY`
    available (Enterprise edition)?

### Answers recorded for the current phase (2026-12-22)

These are the operator's answers, not proof of granted roles, live access, or
compliance approval. Deferred items remain open. No lease break, remote read,
automatic message, or deployment is authorized by this record alone.

| Question | Answer / current boundary | Still needed |
|---|---|---|
| 2. Blob lease role | Try the break operation and report success or failure; the operator does not want a separate preliminary lease-state check. | Specific approved containers/blob, actual role and access, and confirmation of the write scope. The existing gated preview/confirmation behavior remains until a separately reviewed change; do not infer a blanket lease-break grant. |
| 3. Rerun | A gated rerun is wanted in a later stage. | Rerun policy and confirmation design later. |
| 4. Power BI Scanner/Build | Possibly available, but not part of this stage. | Verify permissions when Power BI metadata work resumes. |
| 5. Reports, SLAs, audiences | Obtain these from a CSV maintained outside this implementation team. | CSV location, schema, owner, and actual rows. |
| 6. Runbooks | Keep Markdown runbooks in this repository first. | Specific runbook content and review owners. |
| 7. AI-visible metadata | Decide later, including any in-dashboard Claude call. | Compliance approval before exposing additional redacted material to AI. |
| 8. Daily brief | Wanted via Slack or Teams, but not in this stage. | Explicit sending approval, destination, and confirmation/routing policy later. |
| 9. Shared dashboard | May be shared later; keep localhost personal for now. | Hosting and access-control decision later. |
| 10. Databricks identity | Use an account that can trigger new jobs and write only in its own shared space, while viewing jobs and code. | Specific identity, effective permissions, and re-login owner. |
| 11. Blob metrics | Possibly SQLite or cached files; cache results so the crawler does not reread unchanged data. A force flag should reread. | Actual source location/format, cursor semantics, and a reviewed persistence choice; this is not yet a decision to add SQLite to goui. |
| 13. Five-minute datasets | None in this phase. | List for any later phase. |
| 14. History retention | Keep daily and slower update history indefinitely; provide an explicit prune command. For future five-minute series/runs, default to two years. | Prune safety, backup/preview, and exact series classification. |
| 15. Business groups | Manage membership in code/configuration rather than assume Power BI workspace groups. | Initial groups and maintenance workflow. |
| 19. ETL code | Pull the repositories to the host and configure their local paths for discovery. | Repository list, authorized clone/pull access, and paths. |
| 22. Volume counts | Aggregation is allowed only on explicitly whitelisted/configured aggregate tables, not arbitrary data tables. | Approved table list and query limits. |
| 23. Probe CLIs | Only `az` and Databricks CLI in this phase; no AWS, Snowflake, or SFTP probes now. | Named profiles and effective access for the two in-scope CLIs. |
| 25. Column lineage | Databricks Unity Catalog lineage is in scope; Snowflake is not in this phase. | Verify effective UC lineage access and metadata shape in the authorized session. |

Questions 1, 12, 16-18, 20-21, and 24 remain unanswered or need
separate approval. The questions above with a "Still needed" column are only
partially settled.

### Host cache and transport preference

Use `~/goui` on the host as the cache location rather than treating the slow
disktalk drive as the primary store for background-run results. Persist results
locally first and move only the needed bounded data through disktalk. The
exact home-path resolution, result format, retention, replay/ack semantics,
and which commands opt into caching still need design before implementation.
This preference does not change the current repository checkout or authorize
an unreviewed migration of existing event logs.

## 14. Files to add or change

| File | Change |
|---|---|
| `internal/shellx/recipes.go` (+ new `why.go`, `classify.go`, `rules_default.json`, `copy.go`, `deps.go`) | `adf.why`, `adf.failures`, `adf.copy`, `adf.deps`; classifier; signatures |
| `internal/shellx/dbx.go`, `dbx_recipes.go` (new; no `dbxrules.go`) | Databricks family: CLI runner with profiles, command allowlist, recipes |
| `internal/shellx/blob.go` (new) | blob family; the lease fix behind `-fix lease` |
| `internal/shellx/sql_recipes.go` | `ssis.*`, `sql.pk`, `sql.dups`, `sql.refs`, `sql.fresh` |
| `internal/shellx/redact.go` | new redaction rules (10.3) |
| `internal/shellx/radar/`, `radarwatch.go`, `radarjobs.go`, `radarcontrol.go` (new) | the helper watch: schedule, limits, `events.jsonl`, jobs; harvesters are the `map.*` recipes (`mapadf.go`, `mapobserved.go`, `mapsql.go`, `pbimap.go`) |
| `internal/radar/` (new, host) | ingest, run history, map store, timing model, update log, cadences, state at T, incidents, impact |
| `internal/radar/store.go`, `snapshot.go`, `config.go` (new) | append-only logs, `gob` snapshots, atomic JSON config with validation, `changes.jsonl`, the hub lock |
| `internal/radar/commit.go`, `triage.go`, `notify.go`, `internal/notify/` (new) | commitments, alerts from a failure packet, delivery rules, the Windows toast (no `alerts.go`; needed-by propagation is not built) |
| `internal/radar/columns.go`, `report.go` (new) | column graph, SQL, dbt, data flow, Unity Catalog and DAX parsers, report definitions (6.13); no separate `dax.go` |
| `internal/radar/normal.go`, `warnings.go` (new) | volume and run-time warnings (6.12); arrival baselines and the monitoring-quality metrics are not built |
| `internal/shellx/radar/probes.go`, `probes_run.go`, `arrival_windows.go`, `internal/shellx/radarprobe.go` | `probes.json`, the `fs`, `blob` and `sql` probers, target aliases; the other kinds and `probe-test` are not built |
| `internal/shellx/radar/shortcircuit.go` (new) | **not built**: the per-period state machine (7.1.1) |
| `.claude/skills/radar-discover/` (new) | the discovery and tune skill (8.7) |
| `internal/shellx/radar/crawler.go` (new) | feeds, probes, windows, budget, backfill |
| `internal/rdpbridge/shellcodec.go`, `internal/jsonb/jsonb.go` | word table entries for the new recipes; result keys (`chain`, `cat`, `sig`, `rule`, `follow`, `store`, ...) |
| `cmd/goui/remote.go` | helper flags `-radar` and `-fix` (there is no `-dbx-exe`); families `dbx`, `blob` |
| `cmd/goui/remote_shell.go` | `goui remote adf why|failures|copy|deps`, `dbx`, `blob`, `fix lease`, `radar pause|resume|now` |
| `cmd/goui/radar.go` (new) | `goui radar serve` (the hub and the dashboard page); `map|eta|find|pull|incidents` are not built |
| `cmd/goui/radar.html`, `radar.js` (embedded in `radar.go`); `cmd/goui/dashboard.go`, `internal/portal/` | the Radar page and `/api/radar/...` live in the hub; the portal shows a read-only summary |
| `internal/mcp/radar.go` (new), `tools.go` | MCP tools (8.1) |
| `.claude/skills/radar-triage/` | the Claude workflows (8.2) |
| `docs/` | `radar.md` (user guide, when R1 ships), `runbooks/`, updates to shell.md, protocol.md, operations.md, remote-link.md (security), testing.md |
