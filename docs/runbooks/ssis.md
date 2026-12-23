# SSIS package failure

## Identify

Start with `goui remote adf why <run-id>` and
`goui remote adf ssis <run-id>` to locate the failed activity, package path
and exact SSISDB execution ID. A missing ID is not a reason to match a
different execution by name and time.

## Check

With the configured SQL profile, read `goui remote sql ssis.status
<execution-id>` and `goui remote sql ssis.errors <execution-id>` for the
first OnError/OnTaskFailed event. If the error concerns output storage,
follow [the lease guide](lease.md); mapped outputs remain candidates until
the package source or run output confirms them.

## Recover

Ask the package owner to address the specific failure. Do not automatically
rerun a long package or break a lease; preserve the failed execution ID and
verify the resulting run after an approved recovery.
