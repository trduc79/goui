# Databricks task or job failure

## Identify

Use `goui remote adf why <run-id>` for an ADF-launched task, then inspect
the configured workspace run with `goui remote dbx run <dbx-run-id>
ws=<alias>`. A scheduled Databricks job may have no ADF parent.

## Check

Read the failed task state and redacted error/trace; distinguish code,
cluster, permission and transient infrastructure failures. Confirm the
workspace alias and downstream map before attributing impact. An expired
login or missing profile is an access problem, not evidence that the job
failed.

## Recover

Send the run and task IDs to the job owner. Retry only after they confirm
the operation is safe for the affected period; check downstream freshness
after a successful run.
