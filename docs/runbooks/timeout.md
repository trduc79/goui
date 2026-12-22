# Activity timeout

## Identify

Use `goui remote adf why <run-id>` for the exact failed activity and
duration. Read its recent comparable run durations and intended period.

## Check

Compare volume, source availability, integration-runtime capacity and
dependencies with successful runs. Do not increase a timeout merely
because this one run exceeded it.

## Recover

Have the owner resolve the bottleneck or approve a justified timeout
change. Before retrying, establish whether a partial output needs cleanup
or can safely be resumed; verify the complete update afterward.
