# Radar: implementation notes

These notes go with [plan-radar.md](plan-radar.md) (the full design; its
"Implementation status" table is the current overview). The plan is large
(phases R0-R6). Everything below was built without the real remote
environment, so it is tested on fixtures. The first table is the R1 core and the
host storage; the second lists what was added later.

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
