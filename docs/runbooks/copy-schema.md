# Copy schema or mapping failure

## Identify

Use `goui remote adf why <run-id>` and `goui remote adf copy <run-id>
<activity>` to identify the mapping and affected dataset.

## Check

Compare approved source and sink column metadata and the ADF mapping
definition. Record column names/types, not row values. Confirm whether the
source changed, the sink changed, or a parameter selected the wrong dataset.

## Recover

Have the owning team review and deploy a compatible mapping or schema
change. Validate a representative approved run and downstream consumers
before declaring the incident resolved.
