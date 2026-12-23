# R0: gather the facts with the goui MCP tools

You are in the remote session that runs the goui helper, with the goui MCP
tools. Gather the facts below and reply with the **short report** at the end
(about 20 lines). Use the tools, not raw shell, where one exists.

Rules: read-only. Print names, counts, codes and **normalized** messages only -
never a token, a secret, a connection string or a data value. Normalize a
message by replacing numbers with `#`, quoted values with `'?'`, GUIDs with `*`
and dropping URL query strings. Cap every list.

## Context first

1. `goui_remote_adf` recipe `factories` - how many factories, and the
   `rg`/`name` of each (short).
2. Pick the SSIS factory: its name contains `theobald`
   (`adf-prd-eas-p-theobald-01`). Keep its `rg`.
3. Set the context once with `goui_remote_ctx` (`op: "set"`, `rg`, `df`), or
   pass `rg=`/`df=` in each call.

## Facts

1. **Size**: `goui_remote_adf` recipe `pipelines` for that factory. Note the
   pipeline count and the folders.
2. **Activity types and depth**: `goui_remote_adf` recipe `pipeline <name>` for
   up to 10 pipelines whose names hint at SSIS / master / exec. It returns one
   row per activity (`activity, type, after, uses`). Count the types, and
   note any `ExecutePipeline` (the depth) and any `ExecuteSSISPackage`.
3. **SSIS**: if you find an `ExecuteSSISPackage`, run
   `goui_remote_adf` recipe `why <run id>` on a recent run of that pipeline (or
   `runs pipeline=<name> since=7d status=Failed` to get an id) and read the
   `execution id` from the message.
4. **Databricks**: `goui_remote_dbx` recipe `status` (ok or needs-login per
   profile) and `jobs` (job count and a few names).
5. **Failures**: `goui_remote_adf` recipe `failures since=7d`. For the first one,
   `why <run id>`: the leaf activity type, its code, and the normalized message.
6. **SQL / SSISDB**: `goui_remote_sql` recipe `hosts` (the aliases). If an
   SSISDB alias is configured, `ssis.recent since=7d` (up to 5 rows).
7. **Blob**: only if an account/container is known to be allowlisted,
   `goui_remote_blob` recipe `ls <account/container> since=7d`. Otherwise say
   `blob-allow=no`.
8. **Power BI**: no MCP tool for it (the `map.pbi` recipe exists on the helper but has no `goui_remote_*` family) - say `pbi=skip`.

## The report (reply with exactly this shape)

```
factories=<n>
factory=<name> rg=<rg> pipelines=<n> folders=<a,b,c>
activity-types=<type=n ...> from <n> pipelines
exec-depth=<n> ssis-activities=<n> ssis-exec=<id or ->
dbx=<profile or workspace> status=<ok|needs-login> jobs=<n>
failures-7d=<n>
fail=<pipeline> <activityType> <code> <normalized message>
sql-aliases=<a,b>
blob-allow=<yes|no>
pbi=skip
```

Use `-` for anything unknown. Do not attach files: type the lines.

## Still only the human can answer (ask them, one line each)

- reports? name, SLA, audience/owner (up to 3)
- promises? dataset by when (up to 3)
- compliance? unattended watch ok? PBI token ok? volume counts ok?
- repos? where the ETL code lives
