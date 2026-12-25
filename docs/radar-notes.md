# Radar: implementation notes

This file records the original R1 slice. For the current cross-phase inventory,
see [radar-implementation-status.md](radar-implementation-status.md).

## Bounded R0 remote sample

Read-only helper recipes sampled the currently selected remote Azure context;
no credentials, pipeline names, raw errors or customer values were copied to
these notes. This does not enumerate every subscription or establish production
acceptance:

- The factory-list recipe returned 30 rows in the visible context. The
  pipeline-list recipe returned 285 rows for the selected factory. Neither
  count establishes an in-scope cross-subscription total.
- The 24-hour ADF health result contained 64 pipeline rows, with 118
  succeeded and 4 failed runs summed from those rows. The separate top-level
  failure recipe returned 3 failures, all classified `ssis` and marked
  `recovered`. The difference is not evidence of a fourth root failure:
  the health and top-level failure recipes apply different grouping rules.
  These are bounded observations, not the required six failure-type fixtures.
- One configured SQL alias targets SSISDB. A read-only aggregate over visible
  `catalog.executions` for the preceding 24 hours returned zero rows; that
  does not prove there were no executions or that error-detail access works.
- The normal Databricks status command failed with `unknown remote subcommand
  "dbx"` in the local CLI. Routing the same read-only `dbx.status` recipe
  through the already-supported `adf` command reached the helper, which
  reported that the default `prod` workspace alias has no configured profile.
  Other aliases, login state, job reads and UC permission remain unverified.
  Do not infer that Databricks itself is down from either configuration error.

The checked-in R0 scripts were not executed because one prints the beginning
of raw pipeline JSON and the other prints full Databricks profile lines.
They have since been changed to omit those fields and raw error messages,
reporting bounded activity types/error codes and a profile count instead.
Review environment-specific names in their local output before sharing it.
Next R0 checks still need the exact authorized subscription/factory scope,
representative normalized failures, safe input/output and link-size
measurements, a configured Databricks profile alias and owner-reviewed
report/commitment data.

## ADF Execute SSIS Package details

`goui remote adf pipeline <pipeline>` now includes a `package` column for
static `ExecuteSSISPackage` activities. Expression-based paths are labeled
dynamic rather than presented as resolved packages.

`goui remote adf ssis <ADF-run-id>` lists Execute SSIS Package activity runs
with their ADF state, runtime package path (when available), execution ID,
SSISDB state, selected SQL profile alias and execution times. It uses the
activity output's numeric execution ID, or a numeric ID in the activity error;
it never guesses an execution from a package name and time. A missing ID is
reported as unavailable. When SQL returns an execution, its catalog
folder/project/package path is displayed. `goui remote sql -host <alias> ssis.status
<execution-id>` queries one execution directly.

For the combined ADF view, the helper selects among configured SQL profiles
whose database is SSISDB. It hashes each configured host/database pair locally
to reject duplicate targets, and, when ADF runtime package-location metadata
includes both server and database, uses that fingerprint to select one profile.
If ADF omits them, it searches at most four distinct configured SSISDB profiles
by the exact execution ID and rejects an ID found in multiple profiles. Host
and database endpoints do not cross the screen link; only the configured
profile alias does. SQL errors, an unknown fingerprint, or missing SQL access
are surfaced rather than silently attributed to another server. The helper
caps the ADF result at 20 SSIS activities. Real ADF input/output shapes and
SSISDB permissions still require a sanitized live acceptance check.

## Theobald/SSIS blob output candidates

`goui remote adf ssis-outputs <ADF-run-id> [activity]` reads Execute SSIS Package
activity-run metadata and returns up to three allowlisted blob candidates per
selected activity with source evidence and current lease metadata. It recognizes blob
URLs/paths in ADF output fields, output/destination package parameters and
lease errors; URL query strings (including SAS values) never enter the
candidate path. A candidate is **not proof** that this run wrote the blob.
Only a person may choose a candidate for the existing preview-and-confirm
lease-break flow. This command never reruns a pipeline or breaks a lease.

For SSIS components or packages whose output is opaque to ADF, the operator can start the helper
with `-ssis-outputs <reviewed-json>` and an existing `GOUI_BLOB_ALLOW`. The
file is local to the remote helper and has this shape (illustrative names):

```json
{
  "packages": {
    "Ops/Load/Orders.dtsx": ["acct/raw/orders/file.csv", "acct/raw/orders/daily/"]
  },
  "components": {
    "PL_Load_Orders": {
      "extract_orders": ["acct/raw/orders/file.csv"]
    }
  }
}
```

The `components` map is keyed by the exact ADF pipeline (including a child
pipeline name) and then by its exact `ExecuteSSISPackage` activity/component
name. Use it when the investigation confirms which blob belongs to that
specific component. Component mappings are consulted first and are reported as
`reviewed component map`; package mappings remain available as a broader
fallback for reused packages.

Each package or component has one to three exact blob paths or narrow prefixes
ending in `/`. Startup rejects malformed, duplicate or non-allowlisted paths.
A prefix lists metadata and returns at most three currently locked blobs; a result
marked `more` is incomplete. Missing mapping/evidence is reported explicitly,
not inferred from a similarly named file or a later successful rerun. Runtime
package paths are preferred; a static pipeline definition supplies a path
only when the runtime omits it. Dynamic expressions remain unresolved.

The SSIS package source/actual output configuration is not present in this
checkout. Some ADF definitions were readable, but no live output-to-lease
acceptance has been run. The operator must compare real package code and a
few representative run outputs before installing paths. A second execution
can take up to 45 minutes and is deliberately **not** used to discover them.

### Operator-supplied Theobald CSV review

The local, git-ignored `bin/map_theobald_output.csv` contains 57 data rows.
Its pipeline/component, storage URL, folder and optional filename columns
were cross-checked without copying the raw CSV into Git. Thirteen rows have
an ADF component-to-package association confirmed by read-only pipeline
definitions in the selected factory (ten direct activities and three child
pipelines). Their CSV destinations match the 13 entries in the local,
git-ignored [candidate map](../bin/theobald-outputs.review.json). Five of
those entries are prefixes rather than exact filenames. **Only the ADF
component/package association and CSV transcription were verified**: the
SSIS package internals and actual blob writes were not. A metadata lookup
for one candidate was refused because its container is not currently in
`GOUI_BLOB_ALLOW`; the map must not be installed until a reviewed read
allowlist is configured on the remote helper.

The other 44 CSV rows are not promoted to package mappings. Thirteen rows
lack at least one of pipeline, storage URL or output folder; five use a DFS
account URL with no filesystem/container in the URL, one has a bare account
instead of a URL, and there are filename/folder inconsistencies. Some rows
name parent pipelines or downstream landing locations rather than the SSIS
activity that writes a blob. A later successful run or similarly named file
would not resolve those ambiguities. A further child-pipeline definition
probe timed out; no rerun or lease break was attempted.

The selected factory's Azure CLI presents `packageLocation` directly on
`ExecuteSSISPackage` activities, unlike the nested `typeProperties` shape
in the initial synthetic fixtures. The static package extractor now accepts
both layouts, including the fallback used by `adf.ssis-outputs`.

The local `goui remote` dispatcher previously rejected `dbx`, `blob`, `radar`
and `fix` before their existing recipe planner could run. It now routes those
families, and `goui remote sql ssis.recent`/`ssis.errors` preserve their
registered `ssis.` prefix instead of incorrectly prepending `sql.`. The
dispatch and recipe-shape tests use no remote session. Rebuild/install the
local CLI before retrying the DBX status probe; this code change alone does
not verify the remote profile or its permissions.

## ADF watch packets (2026-12-22)

The helper watch now turns each newly seen top-level failed ADF run into one
`packet` event in `events.jsonl` (`internal/shellx/radarjobs.go`,
`radarpacket.go`). It reuses the `adf.failures` walk rather than making a second
root-cause query. Each packet has the full run id, pipeline, failed/recovered
state, a capped chain, last classified leaf's category/signature/rule, redacted
message and input/output summary, runbook, follow-up results and a `more` flag.
The packet JSON is at most 1200 bytes; overflow removes follow-up detail first,
then whole follow-ups/older chain steps, and sets `more`. The event envelope is
additional bytes; the complete link size still needs a live measurement.

The rule's follow-up names are not executed as arbitrary commands: a fixed
read-only adapter binds the leaf's helper-side run/activity, SSIS execution id,
configured Databricks workspace URL, allowlisted Azure blob URL, or configured
SQL sink alias. Supported names are `adf.copy`, `adf.deps`, `adf.ir`,
`dbx.run`, `ssis.errors`, `blob.show`, `blob.leased` and `sql.pk`. Missing or
untrusted identifiers are reported as notes rather than guessed. Calls use
existing recipe validation/allowlists and now write a helper audit entry;
returned cells and errors are redacted and bounded. Defaults are at most 20
listed follow-ups per failure and 200 calls per hour; lower positive limits
from `radar.json` apply. Results are marked delivered in memory only after
the event-file write succeeds. A later successful run emits a `recovered`
event instead of repeating an already-delivered failed packet.

The default SSIS activity and SSIS lease rules now run the read-only
`adf.ssis-outputs` follow-up for the **failed activity in its own pipeline
run**. The optional reviewed component/package map is used only when installed
on the helper with a matching blob read allowlist; ADF output evidence can also
supply candidates. Packets include bounded candidate paths and lease states,
or an explicit missing-evidence note. They do not query another activity's
blobs, rerun the SSIS package or break a lease. An operator must inspect the
full `adf.ssis-outputs` result before acting on a candidate; packet size
truncation is indicated by `more`. A custom `-radar-rules` file replaces the
defaults and must opt into this named follow-up separately.

The opt-in `fix.theobald-recover <run-id> [activity]` recipe (MCP:
`recover_theobald`) turns a confirmed component/file mapping into one
deterministic recovery operation. It requires both `-fix lease` and
`-shell-adf-write`, follows child runs to the top-level failed run, and refuses
unless the root failure chain resolves to one failed SSIS component with one
exact mapped filename and a currently locked lease. Its first call is a
read-only, state-bound preview. The one-time confirmation rechecks that plan,
breaks and verifies the lease, then starts a **from failure** rerun of the root
pipeline. Prefix mappings are deliberately rejected for this operation because
it must identify one exact blob. If the lease break succeeds but rerun is
refused, the result reports partial recovery instead of retrying the write.

The ten runbook paths in the built-in rules now point to repository Markdown
guides under `docs/runbooks/`. They distinguish read-only triage from
operator-approved recovery and contain no environment-specific endpoints or
credentials. These are starter guides, not owner-reviewed production
procedures; validate them with the representative R0 failures before relying
on their recovery steps.

Focused tests cover packet shape/byte bound/redaction, repeat suppression,
untrusted Databricks URLs and sink-write acknowledgement. The sealed disk
transport is described below; live link latency and byte measurements remain.
The watch still scans at most ten failed runs per tick, with no production
latency/byte measurement. Validate all identifiers and the six real failure
types against sanitized remote fixtures before relying on follow-up coverage.
The plan's one-command/<30 s/<=1.5 KB acceptance criterion remains open.

`adf.failures` and the watch now mark a failure `recovered` only if a later
successful run of the same pipeline belongs to its nonempty ADF run group and
is marked latest. A separate scheduled execution may cover another period,
so its success cannot close the earlier failure. Missing run-group metadata
leaves the failure open rather than guessing; a fake-CLI test covers both
different and missing groups. Actual rerun semantics still need R0 fixtures.

## Watch restart recovery (2026-12-22)

`StartRadarWatch` now replays complete lines of the helper's `events.jsonl`
before the first tick. It restores the last sequence number and the last
delivered packet/recovered state per run, so a restart continues at the next
number and does not repeat already-written failures. Only a final
unterminated (torn) line is truncated; malformed complete JSON, a duplicate
or decreasing sequence, and an invalid packet run/state stop startup with a
location-specific error. The file sink opens read/write and seeks to EOF
under its mutex for each write: Windows append-only handles cannot truncate
a torn tail. Replay accepts increasing sequence numbers with gaps, since a
failed write can leave an unwritten number. Tests cover two restarts, skip of
an already-delivered failure, torn-tail repair and rejection of corrupt
complete lines.

This cursor means **written to the helper event file**, not delivered to the
host. The separate hub-applied acknowledgement is described below. Deliberate
removal of the local log loses this cursor; keep the file until transport has
independently acknowledged it.

## Host packet ingestion (2026-12-22)

The Radar hub now accepts `POST /api/radar/events` under its existing token
guard. The body is `{"source":"<stable helper id>","events":[...]}` with
1-100 increasing-sequence, bounded helper event records. It validates the
entire batch before writing, persists each record to `radar-events`, applies
`packet` events to the incident/commitment triage model, then appends that
source's acknowledged sequence to `radar-ingest`. The response contains
`upto`, `accepted`, and `ignored`; retries of acknowledged events do not
repeat incidents or alerts, even after a hub restart. `recovered` events
close an incident only when all of its known member runs have recovered;
already-recovered packets do not raise at-risk alerts. Other known event
kinds are retained for future consumers and counted as ignored, not
mistaken for triage packets. Fresh alerts use the existing notification
routing; historical batches do not produce old desktop toasts.

The host can receive and acknowledge a batch from HTTP or a verified disk
transfer. The idle-pull fallback is not wired. No production remote-to-host
test has been run.

## Sealed disk event delivery (2026-12-22)

With `-radar <radar.json> -disk <redirected-share>` on the helper, the watch
sender reads at most 100 complete records after the last Radar-applied
sequence and exports them as a sealed disktalk text transfer. Its source is
the helper's stable key-derived disk namespace. A sender keeps one batch in
flight and does not advance on the disk byte ACK alone. With
`goui radar serve -disk-dir <host-share>` on the host (same `GOUI_LINK_KEY`),
the collector verifies the transfer SHA, reads bounded gzip JSON lines,
checks the source against the namespace, and feeds the same one-writer
`IngestBatch` path used by `POST /api/radar/events`. It persists each applied
transfer and sends the hub's `upto` in the sealed ACK. Failed hub ingestion
leaves the transfer pending; the collector retries it, including after
restart. A failed disk transfer can be re-exported, while a helper restart
may export an overlapping batch; host cursor deduplication handles it.
`-disk-dir` must have one exclusive collector (do not simultaneously run
the hub disk collector on that share). No foreground typing is added.

Tests cover invalid and retried batches, full helper-to-hub sealed transfer,
disk-received-before-hub-applied acknowledgement, and collector restart.
**Remaining:** production drive/locked-session acceptance, explicit source
and transfer retention/compaction policy, large-backlog performance, and
the approved idle-pull/config-delivery fallback. The helper's event file is
not yet compacted, so it must be monitored for disk usage. Neither disk ACK
nor synthetic end-to-end tests prove the morning packet deadline.

Pending reads now use sparse in-memory offsets (one per 100 events) instead of
rescanning all acknowledged history for every transfer. Replay rebuilds the
offsets from the event file after a helper restart. This improves the read
cost for a large acknowledged backlog, but does **not** compact the file or
set a retention policy; disk growth remains an open operational issue.

## Flow map edge rendering (2026-12-22)

The dashboard Flow view now requests depth-one lineage for displayed nodes
and draws directed, actual graph edges instead of visually connecting all
transitively reachable nodes. It places nodes by graph distance, highlights
A/B node and edge differences, caps the visible graph at 60 nodes, and ignores
stale asynchronous responses after a selection change. The graph scrolls
horizontally when needed. This is a bounded R5 visual improvement, not the
complete report/column/pipeline ancestry experience; edge-kind metadata and
the other dashboard workflows remain open.

## ADF direction and watched Map rows (2026-12-22)

`map.adf` now reports separate `reads` and `writes` alongside its legacy
`datasets` column. It walks nested ForEach/If/Switch/Until activities up to
the existing ADF depth limit, retaining static child calls and dataset
references; unresolved expression references are not invented as nodes.
The host draws input dataset -> pipeline `reads` and pipeline -> output
dataset `writes` edges. Old `datasets`-only rows still ingest as conservative
reads. Tests cover nested references, output direction and legacy rows.

The watch now emits bounded, redacted JSON map rows rather than a shortened
description. The hub validates them before writing and applies each ADF or
Power BI node/edge to its persistent graph before advancing the same durable
source cursor. Oversized rows fail the watch job explicitly rather than
silently losing lineage. This does not yet include all SQL/Databricks harvest
paths, incremental versions, column lineage or the three owner-reviewed pilot
reports.

An operator can opt into a nightly `map.sql` harvest with
`"map_sql_host":"<approved SQL alias>"` in the helper's `radar.json`. Startup
rejects an alias not present in the helper's SQL allowlist or a missing SQL
family. The job runs the existing read-only procedure-reference recipe and
exports each directional SQL table/procedure row as a watched observed edge;
the host applies those rows via the same durable Map ingestion path. ADF
factory context and SQL metadata access must be configured on the helper.
This does not imply that all procedure calls, dynamic SQL, Databricks lineage
or production report links are mapped.

`map.dbx <job-id> [ws=alias]` is a manual read-only recipe for one explicitly
selected job in a configured Databricks profile. It uses the existing checked
`jobs get` path, emits an observed Map job node, task nodes, `calls` links and
prerequisite-to-dependent `depends` links; notebook source paths stay on the
helper. The helper rejects duplicate/unknown task keys and jobs over 100
tasks instead of emitting a misleading partial graph. A fake-CLI test checks
one job read, durable-ingest-compatible rows and edge direction. It does not
enumerate jobs, run unattended, infer data-table lineage or prove UC access.

Background shell recipes already spool their results locally in the remote
helper's `~/goui/shell/jobs` by default (or under its configured state
directory). `goui remote job export <id>` explicitly stages a selected
finished result for disktalk; an ordinary background run does not write its
whole result to that slow drive. A distinct host-side `~/goui` cache was
requested but needs its result format and synchronization semantics settled.

## Watched run timing (2026-12-22)

The ADF and Databricks watch jobs now emit bounded structured run records
with stable run ID, source node, start, duration-derived end and normalized
status. Unknown statuses or malformed timestamps fail explicitly. The hub
validates those records, appends them to the run history before acknowledging
the helper sequence, and the timing model loads them for duration statistics
and ETA. Older compact `run` events remain retained but do not masquerade
as timing evidence. Tests cover a persisted successful run and its 90-second
median, malformed IDs and helper serialization. Source-specific completion
timestamps and live ETA accuracy still need real acceptance.

The watch now preserves structured run, map and update JSON instead of cutting
it to 300 bytes; records above 1300 bytes fail explicitly before being written
to the helper event log. Compact human-readable event kinds retain their
300-byte limit. This prevents a larger valid row from turning into malformed
JSON during transport.

## Dataset updates and local commitments (2026-12-22)

The hub validates watched `update` records with dataset, event and observation
times, period, provenance and precision, persists them before acknowledging the
source sequence, and replays them into dataset state. The opt-in
`goui radar serve -evaluate -zone <IANA time zone>` evaluates commitments at
startup and every minute using locally ingested update evidence, without
starting remote reads or sending notifications. It persists missed and critical
at-risk transitions, and one landed transition after a previously raised
miss/at-risk, keyed by commitment, period and kind to suppress repeats across
ticks and restarts. A dataset with no update evidence does not produce a
confirmed miss. Tests cover no-evidence behavior, deduplication, late arrival,
local-zone due/grace boundaries and a simulated ten-working-day series with
exactly one missed transition per missed day within the 15-minute window and
no false miss for met days. This does not establish that the source
was actually observed on time: production probe configuration, evidence
quality, owner-approved routing and observed-day acceptance remain open.

An opt-in helper filesystem probe path is available when operator-installed
`radar.json` names `"probes":"probes.json"` and an allowlisted `"targets"`
object mapping aliases to `{ "alias": "...", "kind": "fs",
"root": "<absolute approved folder>" }`. Only `fs.arrived` with
`period: "name:yyyyMMdd"` is accepted by the watch; unsupported probe kinds,
period rules and cross-checks fail startup rather than silently producing no
evidence. The relative probe catalogue is loaded next to `radar.json`.
Every five minutes (or `every.probes`), a complete matching file produces an
`update` event with its filename-derived period, event and observation times,
probe ID and opaque observation fingerprint. A missing marker or file not yet
stable produces no update. The fingerprint suppresses repeat observations
after a helper restart without sending the filename. A target path escaping
its approved root is rejected. This is a narrow metadata-only filesystem
path, not approval for unattended reads: non-filesystem sources, feed-first
short-circuiting, per-period scheduling, volume semantics, source budgets,
quality checks and real arrival-lag measurement remain open.

`goui remote radar probe-test <id>` is a manual read-only diagnostic for one
probe from the running helper watch's approved `probes.json`. It reports up to
50 observations with opaque object IDs, arrival times, sizes and completeness
without sending update events or changing probe deduplication state. Unknown
IDs, missing watches/catalogues and unsupported probers fail explicitly.
The `radar_probe_test` MCP tool calls the same helper recipe through the
existing remote-shell link; it does not bypass the helper allowlist.
Only the currently enabled fs probe type is supported; this is not approval
to run network probes or proof of a real source's timestamp semantics.

The named MCP triage tools (`adf_copy`, `dbx_run`, `dbx_runs`,
`ssis_errors`, `blob_show`, `blob_leased`, `sql_dups`) are thin read-only
adapters to the already checked remote recipes. They retain the helper's
allowlists, query budgets and remote job behavior. They are not verified
against live ADF, Databricks, SSIS, blob or SQL sources.
`fix_break_lease` uses the existing opt-in helper recipe: no confirmation
token previews the state and proposed action; a token from that preview must
only be supplied after explicit human approval. The helper rechecks the
lease state and allowlist and keeps its existing audit path. No production
lease has been changed or tested here.

An operator can also opt into `radar.json` `"heartbeat":true`. The helper
emits a payload-free heartbeat every minute through the same durable event
transport; the hub acknowledges it and exposes each source's last event time
through `/api/radar/health`, including after a hub restart. This is raw
monitoring evidence, not a `blind` alert: the critical commitment window and
notification policy still need owner decisions and real disconnected-session
acceptance.

## MCP incident context (2026-12-22)

The read-only `radar_incident` tool now retrieves a current incident with
its notes, earlier incidents sharing its signature, mapped downstream nodes
and matching commitments. Tests exercise current and unknown IDs, missing
configuration, an active hub writer lock, and replay of an updated incident.
This is context retrieval only: it does not refresh stale remote data, perform
actions, invent runbook links or complete the remaining R6 triage workflows.

The `radar_ack`, `radar_note`, `radar_resolve` and `radar_propose` MCP tools
now POST to the running hub's localhost API rather than opening a second
writer. Set `GOUI_RADAR_TOKEN` to the hub token; the default address is
`127.0.0.1:8788`, overridable via `GOUI_RADAR_ADDR` for another loopback
address. Remote addresses, missing tokens and non-success responses are
rejected explicitly. The active-hub test checks incident transitions, a
pending proposal, and token/address rejection. Read-only MCP tools still use
`GOUI_RADAR_DIR`. This does not authorize or send a draft message.

## Host CLI through the Radar hub (2026-12-22)

`goui radar find|eta|map up|down` queries the localhost hub; `goui radar
config export|import <name> -file <path>` reads or changes a named
configuration there. `goui radar incident list [-day YYYY-MM-DD]` lists
incidents; `incident ack|note|resolve <id>` writes a transition through the
hub (`note` requires `-text`; resolve accepts `-text` and `-jira`).
These commands require `-token` (and accept `-addr`);
config imports also require `-reason`. The hub, not the CLI, validates and
audits the change. The client refuses non-loopback addresses, bounds responses
to 1 MiB, and surfaces HTTP and audit errors. The top-level `goui radar`
dispatcher is wired into the executable; prior to that fix, `radar serve`
returned "unknown command" despite passing package-level tests. This is not a replacement for
testing group scopes, override/version history or real pilot graph quality.

## Timeline run and update history (2026-12-22)

The hub's `GET /api/radar/history` returns up to 100 newest runs and dataset
updates per collection, with exact node/dataset and as-known-at filters.
Malformed limits and timestamps return explicit errors; result memory stays
bounded while replaying the logs. The Timeline tab now shows both histories
beside its existing ETA controls. Browser validation against a temporary hub
covered the empty page and a synthetic watched dataset update; no live source
or dashboard-only morning acceptance is implied. Empty incident, suggestion
and alert lists also render instead of failing on a `null` API response.

The Reports tab also has a reviewed commitments JSON editor. A save requires
an explicit reason, goes through the hub's existing validation and audit path,
and supplies the ETag returned on load so a stale editor cannot overwrite a
newer change. Browser validation on a temporary hub covered editing and
displaying a commitment. This is a raw JSON editor, not the planned guided
per-group commitment and suggestion workflow.

## Reviewed helper classifier rules (2026-12-22)

The helper accepts `-radar-rules <path-to-rules.json>` when started with
`-shell az`. It loads and validates the operator-reviewed file once at
startup; a missing or invalid explicit file prevents startup rather than
silently switching to built-in categories. Without the flag, the embedded
rules remain the default. Both interactive `adf.why` and `adf.failures` use
the selected set, and the watch reuses the failures path, so its packets
inherit the same classification and follow-up names. Tests exercise both
recipes with a replacement category and reject missing/invalid files. Rules
are not hot-reloaded; restart the helper after reviewing a replacement.
Real-failure fixtures and approval of the replacement rules remain R0/R1
gates.

These notes go with [plan-radar.md](plan-radar.md) (the full design). The plan
is large (phases R0-R6); the sections below describe the original R1 slice.
The later cross-phase additions are described above, and the remaining work is
tracked in [radar-implementation-status.md](radar-implementation-status.md).

## What is implemented

| Area | Code | Tests |
|---|---|---|
| Failure classifier: rules as data, first match by priority, named-group extraction, stable signature | `internal/shellx/classify.go`, `rules_default.json` | `classify_test.go` |
| Seed rules for every category of the plan's section 4 | `rules_default.json` | `classify_test.go` |
| Redaction: URL query strings (SAS), bearer/key=value secrets, duplicate key values, long digit runs; stack lines cut to 200 | `internal/shellx/redact.go` | `redact_test.go` |
| `adf.why`: failure chain through Execute Pipeline, ForEach (grouped), IfCondition/Switch/Until, Fail dependency; skipped/cancelled never roots; depth limit; resource extraction | `internal/shellx/why.go` | `why_test.go` |
| `adf.copy`: read/written rows, durations, IR, source/sink types and stores, mapping count, pre-copy script presence | `internal/shellx/copy.go` | `copy_test.go` |
| `adf.failures`: top-level failures only, root cause, recovered runs, capped why walks | `internal/shellx/adf_failures.go` | `adf_failures_test.go` |
| `adf.deps`: static check activities, what they read, dependsOn order, `waitOnCompletion`; with a run, the Lookup row/columns and the Fail message | `internal/shellx/deps.go` | `deps_test.go` |
| SQL triage: `sql.pk`, `sql.dups`, `sql.refs`, `sql.fresh`, `ssis.errors`, `ssis.recent` | `internal/shellx/sql_recipes.go` | `sql_recipes_test.go` |
| Host storage: append-only monthly JSONL with torn-line recovery, gob snapshots + log tail, atomic JSON config with line-numbered errors and last-good fallback, one-writer hub lock | `internal/radar/store.go`, `snapshot.go`, `config.go`, `lock_windows.go` | `internal/radar/store_test.go` |
| Cadence inference (5m, 1h, 1d with weekends, 1w, 1M with business day, in the business time zone across DST) and `overrides.json` rules that win over it | `internal/radar/cadence.go` | `internal/radar/cadence_test.go` |
| State at T: the period that should be there vs the newest one that arrived, deciding fresh, waiting, late, missing or failed for 5m, 1h, 1d, 1w and 1M | `internal/radar/state.go` | `internal/radar/state_test.go` |
| Graph store: nodes and typed edges with `src`/`conf`/`first_seen`/`last_seen`, idempotent upserts, both-way index, upstream/downstream walks, group scope | `internal/radar/graph.go` | `internal/radar/graph_test.go` |

Added since (all in the plan's status table):

| Area | Code |
|---|---|
| `dbx` and `blob` families, `fix.lease` (helper `-fix lease`) | `internal/shellx/dbx*.go`, `blob.go`, `blobfix.go` |
| Harvesters `map.adf`, `map.observed`, `map.sql`, `map.pbi`; host ingest | `internal/shellx/map*.go`, `pbimap.go`, `internal/radar/ingest.go` |
| Helper watch from `radar.json` (jobs `failures`, `runs`, `dbx`, `pbi`, `map`), `events.jsonl`, `goui remote radar pause\|resume\|now`; probes and crawler as libraries | `internal/shellx/radar/`, `radarwatch.go` |
| Timing model and ETA, business calendar, commitments, state "as known then", column lineage parsers, volume and run-time warnings | `internal/radar/timing.go`, `holidays.go`, `commit.go`, `state.go`, `columns.go`, `report.go`, `normal.go`, `warnings.go` |
| Incidents, triage loop, alerts and delivery rules, suggestions, morning brief | `internal/radar/incidents.go`, `triage.go`, `notify.go`, `suggest.go`, `brief.go` |
| The hub (`goui radar serve`), its JSON API and the dashboard page | `internal/radar/api.go`, `cmd/goui/radar.go`, `radar.html`, `radar.js` |
| MCP tools `radar_find`, `radar_lineage`, `radar_eta`, `radar_why`, `radar_today`, `radar_impact`, `radar_ack`, `radar_note`, `radar_resolve`, `radar_brief`, `radar_alerts`, `radar_propose`; the two skills | `internal/mcp/radar.go`, `.claude/skills/radar-*` |

Everything on the helper is read-only (except the opt-in lease fix) and goes
through the existing families, allowlists, guards and byte budgets. No new
dependency was added.

## Concerns and what I am not confident about

1. **Real ADF JSON shapes (the biggest one).** The walker and the resource
   extractor were written against the documented shape of activity runs
   (`input`, `output`, `error.errorCode`, `pipelineRunId`, ...) and tested with
   fixtures. Phase R0 exists exactly to check these against the real factories.
   If the real `input` nests the source/sink differently, only
   `resFrom`/`storeOf` need adjusting; the walk and the classifier do not.
2. **Container windows.** Inner activities are matched to a ForEach/If/Switch/
   Until by time window (the plan's own rule for ForEach). Parallel sibling
   activities that overlap the window can be picked up as children. Runs do not
   carry a parent activity id, so without the pipeline definition this cannot be
   perfect. In the tests the windows are disjoint; real factories may need the
   definition to disambiguate.
3. **The Fail dependency** is a heuristic: the activity that ended last before
   the Fail started. With the pipeline definition's `dependsOn` it would be
   exact.
4. **Lease/error extract.** The blob URL comes from the message text; when a
   message has no URL, only `blob.leased` under a prefix from `rules.json` can
   find it. That mapping (`ssisout`) is not implemented yet.
5. **`sql.dups` returns counts only.** The plan allows key values in raw mode,
   but raw mode must be enabled on the helper (compliance). There is no helper
   setting for that yet, so the detail rows are not offered at all rather than
   offered without the gate.
6. **`sql.dups where=`** is a predicate pasted into the SELECT. It goes through
   the read-only guard (one statement, SELECT only), but it can still change the
   query's meaning (a UNION, an OR). Bind values where possible.
7. **`ssis.*`** assume the SQL alias points at SSISDB (or its database is set)
   and that the login has `ssis_logreader`. The execution id is a parameter, but
   which column carries it in real ADF error text is an R0 question.
8. **`adf.failures` recovery** is "a later run of the same pipeline succeeded and
   is latest". The plan also distinguishes a rerun by `runGroupId`; the field is
   read but the check is the simpler one.
9. **`adf.deps` stops at the checked thing.** It says what a check reads and
   what the run saw, but mapping a control-table row or file path to the upstream
   pipeline (and that pipeline's status today) needs the Map (R3). The Fail
   dependency heuristic of `adf.why` applies here too.
10. **The host store, cadence inference, state at T, the graph store, the timing
    model, commitments and the hub API are in place.** The hub lock is `LockFileEx` on Windows (released by the system on a
    crash) and `flock` elsewhere. The map's logs use the store's monthly
    `map-nodes`/`map-edges` kinds instead of the plan's flat `map\nodes.jsonl`:
    a save appends only the records that changed, then a gob snapshot, so a
    start is snapshot + tail. A manually removed edge is a tombstone that
    survives a restart, but time travel treats it as gone at every T (it is not
    drawn before its removal).
11. **Holidays and "as known then" are done** (`holidays.json`, `StateAtAsKnown`).
    The state engine still has no `running` state, and nothing on the host yet
    writes the `runs` or `updates` logs: the helper-to-host transport (disktalk
    stream or idle pull) is not built, so the timing model and the warnings read
    logs that only tests fill.
12. **Rules path.** `LoadRules` exists, but nothing yet points the helper at a
    `rules.json` (still true): the recipes use the compiled-in defaults. The plan
    wants the file next to `goui.exe` (or a flag), which belongs with the helper
    flags in `cmd/goui/remote.go`.
13. **The crawler, the probes and the alert evaluation are not live.** The
    crawler and the `fs`, `blob` and `sql` probers are libraries, not called by
    the watch; there is no `probe-test`. Only `at-risk` and `missed` alerts are
    raised, from a failure packet.

## Next steps, in the plan's order

1. R0: collect the real shapes and messages; turn 20-30 real failures into rules
   and fixtures.
2. Wire `rules.json` into the helper flags.
3. The helper-to-host transport (events to `runs` and `updates`), then run the
   crawler and probes inside the watch, add `probe-test` and the per-minute
   alert evaluation.
4. The missing dashboard pages (Explorer, History, commitment edit form), the
   `fix_break_lease` and `radar_incident` MCP tools, `goui radar config
   export|import`.
