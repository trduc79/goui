# Blob lease failure

## Identify

Use the failed ADF run ID with `goui remote adf why <run-id>`. For an SSIS
activity, inspect `goui remote adf ssis-outputs <run-id> [activity]` and
`goui remote adf ssis <run-id>`. An output candidate is not proof that this
run wrote the blob. Confirm the exact container, path and intended writer
against the package or pipeline configuration.

## Check

Use `goui remote blob show <account/container/blob>` to read its current
lease metadata. For a reviewed narrow folder, use
`goui remote blob leased <account/container> <prefix>`. Both require the
helper's blob read allowlist. Check whether a legitimate writer is still
active; a locked lease alone does not establish that it is stale.

## Recover

Only an authorized operator should use the existing `goui remote fix lease`
preview and explicit confirmation for the **exact** blob. The helper has a
separate write allowlist and audits the before/after state. If permissions
or the lease state prevent the break, record the error and escalate; do not
try a broader container or guess another output. Rerun only under the
pipeline owner's recovery procedure, and verify the resulting output.
