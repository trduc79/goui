# Dependency or readiness check failure

## Identify

Use `goui remote adf why <run-id>` and
`goui remote adf deps <pipeline> <run-id>` to identify the check, its
expected upstream dataset and the failed period.

## Check

Confirm the upstream run and actual arrival/completeness evidence. A failed
wait or Fail activity may only be a symptom; do not mark the downstream
pipeline as the root cause without checking its input.

## Recover

Address or wait for the upstream owner. When the expected period is
complete, have the pipeline owner authorize a retry and confirm the
downstream commitment.
