# Copy sink duplicate key

## Identify

Read `goui remote adf why <run-id>` and `goui remote adf copy <run-id>
<activity>` for the failed Copy sink and its input/output counts.

## Check

For an approved SQL alias, `goui remote sql pk <schema.table>` identifies
the key columns. An allowlisted aggregate duplicate check may be used for
the affected period; do not return key values or raw production rows. A
duplicate in the source batch, a prior partial load and an incorrect sink
key require different fixes.

## Recover

Have the data owner confirm the period and idempotent retry strategy before
deduplicating or rerunning. Verify the sink and downstream commitments after
the approved correction.
