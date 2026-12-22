# Authentication or authorization failure

## Identify

Use `goui remote adf why <run-id>` to identify the failing activity and
linked-service **name**, or inspect the configured Databricks profile
status. Do not copy credentials or connection strings into Radar notes.

## Check

Distinguish an expired login, missing role, revoked secret and wrong
endpoint using approved metadata. A failed authentication check is not
proof that the dataset itself is stale or that an upstream job failed.

## Recover

Ask the credential or platform owner to renew access through the approved
secret-management flow. Recheck the read-only status, then arrange an
authorized retry and verify the intended period.
