# Metrics and tuning

## Metrics
`rdpbridge.Stats` counts and times every stage (`type.send`, `type.check`,
`type.prelude`, `link.tx.data/ack/resend`, `link.rx.*`, call, goodbye, task,
connect). The host prints a report after each direct command (`-stats`); both
sides write one snapshot per second to `~/goui/metrics/*.jsonl` (4 MB cap,
rotated to `.1`).

## Dashboard
`goui dashboard [-addr localhost:8787] [-dir ~/goui/metrics]` serves a page
with host and helper metrics, tuning hints and the last 60 log lines (follows
the bottom unless you scroll up). It can be started any time after the
helper/host; it only reads the metrics files (`/api/state`).

## Performance history (10-round loopback, 0 failures each)
| Step | per round |
|---|---|
| first clean run | about 75 s |
| burst link, focus/goodbye fixes, compact frames, in-process Teams, compact act | about 53 s |
| compact request encoding | about 46 s |
| compact results (jsonb) | see latest 5-round run in the README summary |

Shell commands (synthetic 50 ADF pipeline runs; `TestWireSizeOfADFRuns`):
az printed 41,911 bytes; the request was 16 bytes and the reply 862 bytes
(13 of 50 rows within the default 6KB budget), or 77 bytes and 782 bytes with
six columns picked (all 50 rows). A pipeline-list request is 12 bytes instead
of 76 as JSON. These are sizes before the link's own framing and deflate.

Where time went before the optimisations: typing 46%, dwell 24%, helper task 24%.

## Tuning
- `-type-delay`: lower is faster, but the remote client may drop keys; the
  remote has slower screenshots, so try 4ms and watch `link.rx.bad` / resends.
- `-dwell` (helper): lower is faster; raise it if the host misses codes
  (many `link.tx.resend`).
- `-module` / `-quiet`: bigger code means more bytes per screenshot but needs
  more screen; must match on both sides.
- Reuse sessions through the hub; avoid `-direct` for scripts.
