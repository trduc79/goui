# Offline ADF baselines

These are **sanitized, partial ADF CLI response shapes**, sampled read-only
through the remote helper on 2026-12-22 UTC. They can be replayed by
`TestADFOfflineBaselines` without an Azure login. No pipeline was started,
rerun or changed.

| Fixture | Observed run window (UTC) | Behavior retained |
| --- | --- | --- |
| `theobald.json` | 2026-12-22 01:08-01:23 | Failed SSIS package (2906), later successful run in the same run group, SSIS operation ID under `output.SsisDBOperationId`, then Copy |
| `dap03.json` | 2026-12-20 11:17-13:04; 2026-12-22 17:32-17:34 | Empty Filter output followed by InvalidTemplate index failure; successful two-item Filter/Copy; Databricks 3204 followed by explicit Fail |
| `amimo.json` | 2026-12-19 22:54-22:56; 2026-12-20 19:55-19:58 | Offline self-hosted IR (2015) on stored procedure, later success with Copy and logging |

Run IDs, run-group IDs, pipeline/activity names, SSIS operation IDs and
downstream values were replaced with synthetic values. Error text was
minimized; runtime names, endpoints, URLs, parameters, file names, row data,
connection details and raw notebook output are **not** included. Empty
objects in the successful Filter's two-element `Value` are placeholders,
not observed file metadata. Omitted fields must not be interpreted as
absent from real ADF responses; timing is rounded to seconds.

These fixtures cover only the listed examples, not an exhaustive failure
inventory, and are not suitable for testing secrets, payload contents,
pagination, upstream pipeline chains or performance. Add separately
reviewed samples for other failure categories before claiming coverage.

## Local raw nested-run replay

Complete response fields for selected root runs and their failure/success
branches are kept only in `bin/adf-baseline-raw/`, which is git-ignored.
`manifest.json` starts each branch at a named schedule trigger or `Manual`
root, then lists the actual parent-to-child pipeline run IDs. Each run has a
`<run-id>.run.json` response and a `<run-id>.activities.json` response; the
original helper disk exports are also retained as `.jsonl.gz`. These are full
returned run/activity **rows**, not byte-for-byte Azure HTTP responses:
the helper's table export drops the API envelope and any continuation token,
and the `.json` files reconstruct the nested row fields for replay. Root activity
lists include sibling statuses, but only the listed descendant branches are
captured. The Theobald capture also includes the separate manual SSIS
failure/rerun pair used by the portable fixture. The AMI MO manual root
covers several days; its successful comparison branch does not make that
failed root a successful run. The DAP03
successful copy comes from a different scheduled root than the failed copy,
so it is a shape comparison, not evidence of a recovery.

To replay the local capture without contacting Azure:

```powershell
$env:GOUI_ADF_RAW_DIR = (Resolve-Path .\bin\adf-baseline-raw).Path
go test ./internal/shellx -run TestADFRawOfflineReplay -count=1
```

Run this from the worktree root. Without `GOUI_ADF_RAW_DIR`, the raw replay
test skips. The raw directory can contain production payload values,
connection details or signed links: keep it on this machine, do not commit
or push it, and do not copy it to a synced folder. The checked-in sanitized
fixtures remain the portable test baseline.
