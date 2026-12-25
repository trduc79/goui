---
name: theobald-triage
description: Investigate a failed Theobald ADF/SSIS run, match it to the local output CSV and reviewed SSIS package map, and identify a possible leased blob without changing storage. Use for Theobald failures, output mapping questions, and lease-break requests.
---

# Theobald failure triage

Start from the failed run, not a similarly named file. Use the goui MCP
read-only ADF, SQL and blob tools. ADF times are UTC; state the user's local
date and time zone when saying "today."

## Find the failure

1. Use `goui_remote_adf` `health` or `failures` with a window covering today
   in the user's time zone. Check `runs status=Failed` for the named pipeline;
   distinguish a successful parent from a failed child. Keep the failed run
   ID, activity and trigger.
2. Use `goui_remote_adf why <run-id>` and `ssis <run-id>` for an
   `ExecuteSSISPackage` failure. Get the exact package path and SSISDB
   execution ID. Read `ssis.errors <execution-id>` for the first OnError;
   "Package execution failed" alone does not establish a lease problem.
   If SQL access fails, report that limitation rather than guessing from
   another run.

## Match the output

1. If present, search the local, git-ignored
   `bin/map_theobald_output.csv` for the exact pipeline and component. Its
   `Related Dataset` is a downstream label, **not** a blob path; the storage
   URL may omit the container and `Output File name` may be blank. Do not
   construct a lease target from that row alone.
2. Read the pipeline definition for the failed activity's static SSIS
   `packageLocation.packagePath`. For a subsequent Copy activity, inspect
   its input dataset reference and filename/folder parameters. Resolve the
   dataset location's `fileSystem` and the linked service's storage URL
   using read-only ADF metadata. Distinguish this Copy **source** from the
   downstream Copy sink. Check runtime metadata when paths are dynamic.
3. If available, `goui_remote_adf ssis-outputs <run-id> [activity]` combines
   run evidence with the reviewed component/package map. The local, git-ignored
   `bin/theobald-outputs.review.json` maps the exact child pipeline and SSIS
   activity under `components[pipeline][activity]`, or an exact SSIS package
   path under `packages`, to at most three allowlisted blob paths or narrow
   prefixes. Prefer a component mapping when a package can have more than one
   output context. An entry or a Copy
   source is only a **candidate**, not proof the failed package wrote it.
   Review the package configuration or run output before installing a new
   mapping. If the remote recipe is missing, the local JSON is not loaded,
   or the read allowlist rejects the container, say so explicitly; a local
   edit does not configure a running helper.

## Update the reviewed map

- Record only relationships confirmed from the failed run, SSIS package
  configuration or a verified ADF Copy source. Do not infer them from a CSV
  row, a similarly named file or a successful later run.
- Add exact output filenames when known. Add a trailing-slash prefix only when
  the exact name is genuinely dynamic and the prefix is narrow enough for
  `GOUI_BLOB_ALLOW`.
- After editing the local JSON, restart the helper with `-ssis-outputs` so
  startup validation accepts/rejects the complete map. A malformed or
  non-allowlisted entry must stop helper startup; do not bypass validation.
- Keep the failed run, pipeline, activity, package, source evidence and blob
  path in the investigation notes so later mappings remain reviewable.

## Check a candidate lease

- For an exact candidate use `blob_show`; for an approved narrow prefix use
  `blob_leased` and identify the exact file. Both require the remote
  `GOUI_BLOB_ALLOW` read scope. Never widen the scope just to find a lease.
- Check the lease state, modification time, failed execution's error and
  whether another writer is active. A locked blob alone does not prove a
  stale lease or explain an SSIS failure.
- Report the pipeline/run, package/execution ID, related dataset, candidate
  path and evidence, lease state, uncertainty and next action. If no exact
  candidate or no lease evidence is available, say **no lease target
  identified**.

## Recovery boundary

This skill does not break leases or rerun packages. Do not call a lease-break
confirmation based solely on a CSV row, mapping or locked state. An
authorized operator must review the exact blob and active-writer status,
use the helper's allowlisted preview and explicit confirmation, then follow
the pipeline owner's rerun procedure and verify the output.

When a confirmed lease is broken:

- Rerun the **top-most/root pipeline**, not merely the child pipeline that
  failed when it was invoked by another pipeline. Use the failure chain to
  identify the root pipeline run.
- Use **rerun from failure**, not rerun from the beginning. Rerunning from the
  beginning repeats extraction activities that already succeeded and is
  unnecessary.
- Preserve the original failed run ID in the investigation notes and verify
  the replacement run, failed activity recovery and final output.

For a deterministic recovery, use `recover_theobald` with the failed top-level
or child run ID. The helper must have `-fix lease`, `-shell-adf-write` and the
reviewed component map loaded. The first call is a read-only preview and must
resolve exactly one failed `ExecuteSSISPackage` component to one exact mapped
filename; show that preview to the operator. After explicit approval, repeat
with its one-time confirmation token. The helper then rechecks the plan, breaks
the exact locked lease, verifies it, and reruns the resolved root pipeline from
failure. If the lease breaks but the rerun fails, report that partial recovery
explicitly and do not repeat the lease break automatically.

Never claim a lease was broken unless the write and resulting state were
verified.
