# Metrics and tuning

## Metrics
`rdpbridge.Stats` counts and times every stage (`type.send`, `type.check`,
`type.prelude`, `link.tx.data/ack/resend`, `link.rx.*`, call, goodbye, task,
connect). The host prints a report after each direct command (`-stats`); both
sides write one snapshot per second to `~/goui/metrics/*.jsonl` (4 MB cap,
rotated to `.1`).

### Plugin metrics
`goui helper serve -debug` also logs how each plugin is doing (what it is, a line per call with
its time, hub start and output size, and totals every minute); see
[plugins.md](plugins.md#plugin-metrics--debug).

## Dashboard
`goui dashboard [-addr localhost:8787] [-dir ~/goui/metrics] [-token t]` serves the
web portal ([portal.md](portal.md)); its Metrics tab shows host and helper
metrics, tuning hints and the last 60 log lines (follows the bottom unless you
scroll up). It can be started any time after the helper/host; the metrics come
from the record files only (`/api/metrics`, and `/api/state` for the raw state).

## Performance history (10-round loopback, 0 failures each)
| Step | per round |
|---|---|
| first clean run | about 75 s |
| burst link, focus/goodbye fixes, compact frames, in-process Teams, compact act | about 53 s |
| compact request encoding | about 46 s |
| compact results (jsonb) | not recorded here; run `TestLiveFullRounds` (testing.md) for current numbers |

Shell commands (synthetic 50 ADF pipeline runs; `TestWireSizeOfADFRuns`):
az printed 41,911 bytes; the request was 16 bytes and the reply 862 bytes
(13 of 50 rows within the default 6KB budget), or 77 bytes and 782 bytes with
six columns picked (all 50 rows). A pipeline-list request is 12 bytes instead
of 76 as JSON. These are sizes before the link's own framing and deflate.

Where time went before the optimisations: typing 46%, dwell 24%, helper task 24%.

## Tuning
- `-type-delay` (default 8ms): lower is faster, but the remote client may drop keys; the
  remote has slower screenshots, so try 4ms and watch `link.rx.bad` / resends.
- `-dwell` (helper): lower is faster; raise it if the host misses codes
  (many `link.tx.resend`).
- `-module` / `-quiet`: bigger code means more bytes per screenshot but needs
  more screen; must match on both sides.
- Reuse sessions through the hub; avoid `-direct` for scripts.

## Shell calls (az, adf, sql, ps)
Request sizes on the link after `Pack`, measured by the tests (`go test ./cmd/goui ./internal/rdpbridge -v`):

| Request | JSON | On the link |
|---|---|---|
| `adf runs since=24h status=Failed` (compact form) | 62 B | about 5 B |
| SQL `SELECT TOP ...` (dictionary friendly) | 138 B | 56 B (dictionary 3) |
| PowerShell one-liner (dictionary friendly) | 188 B | 86 B (dictionary 2) |
| 285-byte PowerShell script, first call | 328 B | 158 B |
| the same script again (script cache, hash) | 40 B | 45 B |

Other things that save time rather than bytes: the ADF REST fast path avoids the 1-3 s start of
az per call (a call is one HTTPS request to ARM, about 0.3-1 s once the token is cached; the
first call also asks az once for the token, about 2 s); `-changed` cuts a repeated watch from a
full table to the few changed rows; every reply is columnar and budgeted (6 KB, 200 rows by
default) and the rest stays on the helper as a job. Typing is the bottleneck (about 60-80 B/s
host to helper), so the preview line `goui: request N bytes on the link ... about Xs of typing`
tells what a command will cost before it is sent.
