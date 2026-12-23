---
name: radar-discover
description: Turn ETL code and logs into a Radar crawler setup. Use when onboarding a source or repo into Radar, when the user asks what to watch, how to detect that a dataset is fresh, which timestamp to trust, or wants probes.json / cadence / period rules proposed. Reads code and metadata only; it never runs pipelines.
---

# Radar discover

Writing `probes.json`, cadences and period rules by hand for hundreds of
datasets is the slowest part of onboarding. Do the reading, then propose; a
person reviews and installs.

## Inputs

1. **The ETL code**, from repos cloned on the host: ADF ARM/JSON (pipelines,
   datasets, linked services, triggers), Databricks bundles and job JSON,
   notebooks, dbt projects (`sources.yml` with `loaded_at_field` and
   `freshness`), SQL procedures, Snowflake tasks/pipes/stages, Python and
   PowerShell scripts (scrapers, `robocopy`, SFTP jobs), Task Scheduler or SQL
   Agent definitions.
2. **What Radar already sees**, through the MCP tools (read-only):
   `radar_find`, `radar_lineage`, `radar_eta`, the run history and the update
   log with `how` and `seen`. A probe-test tool is **planned and does not exist yet**
   (`goui remote radar probe-test <id>`); once it does, use it: it returns the last 10
   observations and what each rule decided, and records nothing.

## Steps

1. **Inventory the writers.** For every pipeline, job, notebook, procedure and
   script: what it reads and **writes** (Copy sinks, `saveAsTable`, `MERGE INTO`,
   `COPY INTO`, `INSERT INTO`, `to_csv`, `robocopy` targets, SFTP `put`), with
   file and line as evidence.
2. **Name the datasets** with the plan's keys (`sql:alias/db/schema.table`,
   `blob:account/container/path`, `delta:catalog.schema.table`, `api:host/path`,
   `file:system/path`) and give each a layer (source, landing, staging,
   persistent).
3. **Find the schedule** where it exists (trigger recurrences, cron, job
   schedules, Task Scheduler) and compare it with the observed arrivals. Where
   no schedule is visible, say so: those are candidates for a commitment.
4. **Choose the timestamp** per dataset, best first: the writer run end, the
   Delta commit (`DESCRIBE HISTORY`, skipping `OPTIMIZE`/`VACUUM`), the blob
   listing time or blob metrics, `MAX(updated_at)` **only if the load sets it**,
   the file arrival (`max(CreationTime, LastWriteTime)`). Flag Delta tables with
   scheduled maintenance.
5. **Choose completeness and period rules**: marker files the code writes
   (`_SUCCESS`, `.done`), date patterns in paths and names, run parameters
   (`run_date`, `windowStart`), and which period a path partition covers.
6. **Try it** (when probe-test exists; until then say the probes are untried and
   lower their confidence): run it on each proposed probe and compare with the run
   history. A mismatch lowers the confidence and must be explained.
7. **Write the proposal**: `proposals/probes-<date>.json` and a review report,
   one row per dataset: probe, `how`, completeness, period rule, window,
   confidence, evidence links, open questions. Install nothing.

## Tune mode

On an installed setup, read the monitoring-quality metrics (detection lag,
probes per detection, wasted probes, disagreements, precision gaps) and
suggest: open the window later, use a feed instead of a probe, add a settle
check, replace a weak signal with a better one, or review a commitment whose
normal arrival is after its due time.

## Guardrails

- Reads code and metadata. It **never runs** pipelines, notebooks or scripts,
  and never queries data beyond metadata and allowlisted counts.
- Connection strings, keys, passwords and SAS tokens found in code are **never**
  copied into the proposal or the report: name the linked service or secret
  scope instead, and mask anything quoted.
- Probe kinds the helper can run today: `fs`, `blob`, `sql` (others are accepted in
  `probes.json` but have no prober yet): say so in the report.
- The output is a proposal. A person reviews it and installs it on the remote
  (`probes.json` is installed by a person, never over the link).
