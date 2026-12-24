# Copy source failure

## Identify

Use `goui remote adf why <run-id>` and `goui remote adf copy <run-id>
<activity>` for the source type, status and bounded error details.

## Check

Separate rate limiting (`429`), server errors (`5xx`), changed requests
(`4xx`) and credential refusal (`401`/`403`). For credential errors follow
[the authentication guide](auth.md). Never paste tokens, URLs with SAS
parameters or raw response bodies into an incident.

## Recover

Coordinate backoff or a source-side fix with the owner. Rerun only the
approved period and confirm the downstream update; a successful HTTP
request alone does not prove a complete load.
