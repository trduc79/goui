# Radar implementation status and missing information

Checked against [the Radar plan](plan-radar.md) and repository code on
2026-12-22. This is a **code inventory**, not a claim that Radar works against
the production remote session. The older [R1 notes](radar-notes.md) describe
only the first implementation slice and are not a current completion report.
`[x]` means the cited code exists, `[~]` means partial, and `[ ]` means no
end-to-end implementation or verification was found. Do not mark the plan's
real-environment "done when" criteria complete on unit-test evidence alone.

## What is already in the repository

- [x] R1: ADF failure walk, failure list, copy/dependency recipes, classifier,
  redaction, SQL/SSIS recipes, Databricks CLI runner/recipes, and blob reads:
  `internal/shellx/{why,adf_failures,copy,deps,classify,redact,sql_recipes,dbx,dbx_recipes,blob}.go`.
- [x] R2 code path: gated lease preview, state-bound confirmation and
  before/after lookup in `internal/shellx/blobfix.go`; remote CLI routing in
  `cmd/goui/remote_shell.go`. **Not** a verified production lease fix.
- [~] R3: graph and column graph, persistent store, cadences, holiday calendar,
  state/as-known-then, commitments, timing, statistics, suggestions, and
  `map.adf`, `map.observed`, `map.sql`, `map.pbi` recipes exist in
  `internal/radar/` and `internal/shellx/`. The host API accepts ADF/observed
  map rows in `internal/radar/api.go`.
- [~] R4: fixed helper schedule, pause/resume/now, local `events.jsonl`,
  feed/crawler scheduling primitives and fs/blob/SQL probe implementations in
  `internal/shellx/radar/`, `internal/shellx/radarwatch.go` and
  `internal/shellx/radarjobs.go`. Host incident/alert evaluation and notifications
  exist in `internal/radar/`.
- [~] R5/R6: a localhost Radar page with Today, Flow map, Timeline, Reports,
  Review, Columns, Brief, Alerts and Warnings tabs; host API and a subset of
  MCP tools in `cmd/goui/radar.{go,html,js}`, `internal/radar/api.go`,
  `internal/mcp/radar.go`; project `radar-triage` and `radar-discover` skills.

## Implementation gaps, in dependency order

### 1. Establish R0 facts and permissions **before live integration**

- [~] A bounded, read-only R0 sample was collected through the helper; see
  [the R0 observations](radar-notes.md#bounded-r0-remote-sample). The two R0
  scripts were **not** run during the sample; their raw pipeline/profile/error
  output has since been removed, but their names still require local review.
  The sample is not a cross-subscription inventory or live acceptance.
- [ ] Enumerate in-scope subscriptions/factories, pipeline count and maximum
  Execute Pipeline depth, folder/layer conventions, dependency-check patterns,
  SSIS execution-id location and SSISDB access. Get 20-30 representative,
  normalized failures **covering the six actual daily failure types**, plus
  safe ADF input/output examples, to validate the walker, classifier and
  resource extraction (`radar-notes.md` concerns 1-3, 7-9).
- [ ] Verify Databricks CLI version, profiles, workspaces, login lifetime,
  read permissions, UC availability and ADF-vs-scheduled jobs; Power BI token,
  Build/Scanner/report-definition access; blob containers, lease role and
  metrics format/cursors; real source timestamp and completeness semantics;
  ETL repositories available for discovery. Do not infer access from code.
- [ ] Collect the three pilot reports, owners, audiences, SLAs/commitments,
  business time zone and holiday calendar from owners. Decide retention,
  five-minute datasets and initial business groups. Keep environment-specific
  names and sensitive settings out of this document.

### 2. Finish the R1/R2 end-to-end paths

- [~] The helper now accepts an explicit `-radar-rules <rules.json>`; it
  validates the file at startup and both `adf.why` and `adf.failures` (including
  watch packets) use the selected rules. Without the flag they use built-ins.
  Recovery now requires a later successful run in the same nonempty ADF run
  group; a subsequent scheduled run cannot prove recovery of an earlier
  period. Add reviewed real-failure fixtures; resolve ForEach/Fail parents with definitions
  when time-window heuristics are ambiguous.
- [~] The helper watch now emits bounded, redacted failure packets with
  read-only rule follow-ups (details in `radar-notes.md`). SSIS activity and
  lease rules now include allowlisted output/lease candidates for the failed
  activity when ADF evidence or an installed reviewed map supplies them.
  Still add upstream dependency status, robust real-environment identifier
  extraction and live host packet verification. Restart replay now restores
  the helper-side cursor/sequence (see `radar-notes.md`).
- [~] `adf.pipeline` shows static SSIS package paths and `adf.ssis` correlates
  a selected ADF run's SSIS activities to exact SSISDB execution statuses
  using locally configured host/database fingerprints (bounded fallback when
  ADF metadata lacks the pair). `ssis.status` reads one execution directly.
  The remote output shapes and permissions still need live verification.
- [~] `adf.ssis-outputs` now offers read-only, allowlisted blob lease
  candidates from ADF output metadata, lease errors and an optional reviewed
  package-to-path/prefix map. It caps results at three per activity and never
  reruns or breaks a lease. An operator CSV supplied 57 rows; 13 component-to-
  package links were checked against selected-factory ADF definitions and
  prepared in a local git-ignored candidate map. Destination blobs, package
  writes and lease states remain unverified; the relevant blob container is
  not yet in the helper's read allowlist. Other rows need metadata/owner review.
- [~] The named read-only MCP triage tools (`adf_copy`, `dbx_run/runs`,
  `ssis_errors`, `blob_show/leased`, `sql_dups`) now forward to the existing
  checked remote recipes. `fix_break_lease` exposes the helper's preview and
  state-bound confirmation token, still requiring explicit human approval
  before a write; real-session acceptance remains. Gate
  any SQL duplicate detail/raw mode by approved helper configuration.
- [ ] Verify six real failure types against the plan's **one command, <30 s,
  <=1.5 KB link** criterion. Separately test a real stuck lease after
  approval: preview, explicit confirmation, before/after and both audit logs.

### 3. Complete and feed the Map (R3)

- [~] The sealed watch transports ingestible ADF/PBI map rows and optional
  SQL procedure read/write edges from an approved SQL host, and the hub
  applies them before advancing its source cursor. ADF references now
  distinguish nested input reads from output writes, with a fallback for
  older rows. A manual `map.dbx <job-id> [ws=alias]` recipe now maps one
  configured Databricks job and its task dependencies without enumerating
  a workspace or sending notebook paths. Still connect scheduled Databricks
  and other harvesters, incremental
  hashes/cursors, schedules and run history with consistent dataset IDs.
- [ ] Finish pipeline tree: nested activities, `dependsOn` order, run-derived
  dynamic calls, parameterized child instances, shared children and rolled-up
  status. Complete PBI model tables/partitions/measures and table-level report
  links; `map.pbi` currently connects SQL database -> model -> report and
  workspace -> dashboard (`internal/shellx/pbimap.go`).
- [ ] Connect existing column parsers (ADF/data flow, SQL, dbt, UC, DAX, report
  definitions in `internal/radar/columns.go` and `report.go`) to authorized
  harvest and persistent ingestion; add Snowflake `ACCESS_HISTORY` when
  available. Verify column-to-visual walks with real metadata.
- [~] Structured watched ADF/Databricks runs and validated dataset update
  events now persist before source acknowledgement. Opt-in local commitment
  evaluation (`serve -evaluate -zone`) records deduplicated missed, critical
  at-risk and landed transitions from update evidence without remote reads or
  notifications. Wire probes to those updates; implement period inference,
  agreement/quality checks, restatement and compaction/retention. Prove report freshness, needed-by
  propagation, normal/volume/runtime warnings and ETA against the three pilots.
- [~] The `goui radar config export|import`, `map up|down`, `find` and `eta`
  CLI flows call the token-guarded localhost hub. Imports require a reason and
  use the hub's config validation and audit path. `incident list|ack|note|resolve`
  uses the same hub and its incident log. Test config/version history,
  group scope and overrides against actual graph edges; idle-pull CLI remains.

### 4. Close the unattended monitoring loop (R4)

- [~] The watch now optionally loads an operator-installed `probes.json`
  and approved fs target aliases, and schedules complete `fs.arrived`
  `name:yyyyMMdd` observations as deduplicated update events. An opt-in
  one-minute heartbeat is transported and replayed into hub health. It still uses UTC
  for its fixed jobs and does not run `Crawler` or `Feeds`. Wire
  ADF/DBX/blob-metrics/PBI cursors, feed-first
  short-circuit, per-period windows/settle checks, source budgets, jitter,
  throttling, restatements, heartbeats, bootstrap and uncertain-gap backfill.
- [~] The watch validates configured fs aliases and rejects unsupported probe
  types/period rules at startup. `goui remote radar probe-test <id>` reads an
  approved probe without emitting an update, returning bounded, opaque
  observations; it requires a running watch. Expand
  fs/blob/SQL integration; s3/sftp/sharepoint/delta/
  snowflake/feed execution, stability and completeness semantics need work;
  `RunProbes` now explicitly rejects an unavailable prober. Obtain approvals before
  network or production-count probes.
- [~] The host validates bounded event batches, persists a per-source cursor,
  maps packets to incidents, and now ingests verified sealed disktalk Radar
  transfers with a separate hub-applied `upto` ACK. The helper sends batches
  from `events.jsonl` without advancing on the disk byte ACK; failed hub
  ingestion retries after collector restart. Pending reads use sparse offsets,
  rebuilt on replay, rather than rescanning the entire acknowledged prefix.
  Background recipe results already spool locally under the helper's
  `~/goui/shell/jobs` by default; `goui remote job export <id>` sends a
  selected result over disktalk only when requested. A separate host-side
  cache under `~/goui`, if intended, still needs a precise placement and
  synchronization design.
  See `radar-notes.md` for the invocation and tests. Still implement approved
  idle-pull/config delivery, bounded event-file retention and offline-drive acceptance,
  and real remote-to-host verification.
- [~] Opt-in local evaluation runs at startup and every minute independently
  of new failures and disk transport; it does not yet route notifications.
  Merge dependency symptoms, recovery and recurring incidents, report impact,
  heartbeat-blind/missed/at-risk/landed alerts, quiet hours/holiday routing,
  dedup and human-reviewed message drafts. Validate the R4 thresholds: packet
  on host by 08:00, daily update detected <=10 min from actual arrival, and
  over 10 working days exactly one missed alert <=15 min after due+grace with
  no false miss for met commitments.

### 5. Finish user-facing workflows (R5/R6)

- [~] The Flow SVG now draws directed edges from depth-one lineage rather than
  inferred transitive links, with A/B changes and stale-request protection.
  The Timeline displays bounded persisted run/update history with a node
  filter and an as-known-at timestamp.
  Complete pipeline ancestry/lens, model tables, badges and interactive
  column trace. Finish per-group filters across pages, richer run/update Timeline,
  Explorer/History, guided commitment suggestions/on-time rates, alert bell and
  historical issue/alert strip; validate accessibility and five working-day
  dashboard-only morning check. Existing tabs are not proof of these behaviors.
- [~] The read-only MCP `radar_incident` now retrieves incident history,
  downstream context and matching commitments. Complete planned
  triage/lease tools; `radar_probe_test` now invokes the approved helper
  diagnostic. `radar_today` currently reads the folder
  without a stale-data pull or
  commitment states (`internal/mcp/radar.go`). MCP acknowledgement, note,
  resolution and proposal writes now use the token-guarded localhost hub API
  instead of taking the writer lock; a running hub and
  `GOUI_RADAR_TOKEN` are required (optional `GOUI_RADAR_ADDR`).
  Confirm drafts before sending, and keep AI proposals out of impact
  until reviewed. The ten built-in classifier runbook paths now have
  repository Markdown triage guides; their recovery steps still need owner
  review and live acceptance. Finish the discovery skill's
  proposal/test/tune workflow; measure >=80% unchanged probe acceptance on
  one approved real repository.

## Decisions still needed from people / compliance

The full questions and their owners are in [plan section 13](plan-radar.md#13-open-questions-owner-you-and-compliance-where-marked).
Record decisions there or in a reviewed configuration change, not as guessed
defaults. [The recorded answers](plan-radar.md#answers-recorded-for-the-current-phase-2026-12-22)
scope the current phase: host cache under `~/goui` before bounded disktalk
transfer; no five-minute datasets, Snowflake/AWS/SFTP probes, Power BI
Scanner/Build work, automatic briefs, shared hosting, or rerun yet. Runbooks
start as repository Markdown; reports/SLAs/audiences come from a CSV not yet
identified; ETL repos will be pulled to configured host paths. Daily/slower
history is retained until an explicit prune, and future five-minute series
default to two years. Do not treat these answers as verified access or
compliance sign-off. In particular:

- **Permissions and unattended operation (13.1, 13.2, 13.7, 13.17, 13.20-23):**
  scheduled/locked-session reads, specific lease-breaking scope, AI-visible
  redacted metadata, automated alerts, Graph/HTTP probes, effective Databricks
  and UC access, and approved aggregate-table allowlists. The operator prefers
  trying a lease break without a separate state check, but no container/blob
  scope was supplied; the existing gated write must not be silently weakened.
- **Product and ownership (13.3-6, 13.8-9, 13.15-18):** rerun, report/SLA
  CSV ownership/schema, initial business groups, commitment stewardship,
  business time zone and holidays, and always-on availability. Rerun, automatic
  brief, and shared dashboard are deferred rather than approved for this stage.
- **Source capability and policy (13.4, 13.10-14, 13.19, 13.24-25):**
  actual blob-metrics source/cursor and cache format, authorized ETL repo paths,
  Power BI report definitions when that stage resumes, and pruning mechanics.

## Suggested next milestone

First close R0 on one authorized factory and one pilot report, then build a
single **failure -> full follow-up packet -> transported event -> host incident
-> report impact** path. Measure time and bytes at the link, then expand to all
six failure types and the remaining sources. Do not treat the dashboard or
scheduled watch as production-ready before transport and live acceptance tests.
