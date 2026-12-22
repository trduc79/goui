# Copy connection failure

## Identify

Use `goui remote adf why <run-id>` and `goui remote adf copy <run-id>
<activity>` to identify the source, sink and integration runtime without
copying connection secrets.

## Check

Read the integration-runtime status and the same activity's recent runs.
Distinguish a transient timeout from a recurring host, firewall, DNS or
service outage. Check upstream availability before labeling it a local
network problem.

## Recover

Escalate repeated failures to the runtime or connection owner. Retry only
with the pipeline owner's approval and verify the intended period loaded
once.
