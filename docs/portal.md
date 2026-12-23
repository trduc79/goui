# Web Portal Hub Plan

Status: first slice implemented. Scope: one local web hub (`goui dashboard`)
that shows the agent's state and lets an operator act on it without a terminal.

## Goals

- One page for everything the agent is doing: status, jobs, history, plugins,
  logs, metrics, hub control.
- Read-mostly by default; every mutating action is explicit and named.
- Works beside the agent, not inside it: the portal only reads files and talks
  to the hub socket, so it can start before or after the agent and survive its
  restarts.
- Same API under the UI, so scripts and tests use the same surface.

## Current state (implemented)

`internal/portal` serves the JSON API over pluggable sources; `cmd/goui`
provides them from the job store, plugin registry, hub and run records.

| Endpoint | Shows |
| --- | --- |
| `GET /api` | the endpoints this process mounts |
| `GET /api/status` | version, platform, uptime, hub state |
| `GET /api/jobs` | queued and running jobs (live snapshot) |
| `GET /api/history?limit=` | finished jobs, newest last |
| `GET /api/plugins` | manifests: source, commands, opt-in capabilities, disabled |
| `GET /api/plugins/check` | per plugin: program found, hub running and port |
| `POST /api/plugins/{name}/enable` / `disable` | the persisted blocklist (manifests are never edited) |
| `GET /api/logs?source=&lines=` | hub / host / helper log tails |
| `POST /api/control` | `hub-status`, `hub-start`, `hub-stop`, `hub-restart` |
| `GET /api/metrics` | the host/helper performance records |
| `POST /api/jobs` | submit a tool call as a job (`tool`, `arguments`, `mode`, `resources`, ...) |
| `POST /api/jobs/{id}/cancel` | cancel a queued or running job |
| `POST /api/jobs/{id}/input` | send extra input to a running, input-safe job |
| `GET /api/audit?limit=` | the newest recorded actions (time, remote, action, target, outcome, and for remote commands the input mode and technique) from `audit.jsonl` (`GOUI_AUDIT_FILE`) |
| `GET /api/sessions` | the hub's state and the remote desktop session windows |
| `GET /api/disk` | results received over the disk path (job, id, progress, rows, bytes) |
| `GET /api/alerts` | banners worth showing: a recent failed job, no hub, a stale record |
| `GET /api/radar` | the Radar hub's brief, incidents, alerts and map counts (`GOUI_RADAR_URL`, default `http://127.0.0.1:8788`, and `GOUI_RADAR_TOKEN`); the hub itself is `goui radar serve` (`cmd/goui/radar.go`, not yet dispatched by `main.go`, see plan-radar.md) |

`GET /` serves the page (`internal/portal/page.html`); it hides the tabs whose
endpoints are not mounted, so the same page works in both places.

Two deployments share the code:

- `goui dashboard [-addr localhost:8787] [-dir <records>] [-token <secret>]` - a
  standalone portal process: status, the job store (read-only: it shows the
  jobs of every agent that shares the folder, but has no submit, cancel or input
  routes), plugins, logs, hub control, performance records, sessions, disk,
  alerts, audit and Radar.
- The portal served by the agent itself (`mcp.ServeWith` with
  `ServeOptions.PortalAddr`, `internal/mcp/portal.go`), with the live queue:
  submit, cancel and input for running jobs, plus status, audit and the sources
  the caller provides. **Not reachable from the command line yet:** `goui mcp`
  takes no flags and reads no address variable (there is no `-portal` flag and
  no `GOUI_PORTAL_ADDR`); it calls `mcp.Serve`, which starts no portal. Only
  tests and embedding code use it.

The dashboard takes `-token <secret>` (or `GOUI_PORTAL_TOKEN`): when set, actions
need `Authorization: Bearer <secret>`, while reads and the page stay open. The
page keeps the token in the browser's local storage. Prefer the environment
variable over `-token`, since command lines are visible to other processes; and
note the portal speaks plain HTTP, so a token only protects actions from other
programs, not from someone watching the network. Listening on an address that is
not loopback prints a warning at start. The in-process portal takes its token
from `ServeOptions.Token`.

Supporting pieces:
- `internal/jobstore`: `active-<instance>.json` (this process's snapshot,
  merged on read) and `history.jsonl` (finished jobs, trimmed under a lock)
  under `$GOUI_JOBS_DIR` or `<home>\goui\jobs`.
- `internal/jobs`: `Options.OnEvent` reports each lifecycle change
  (queued, running, done, failed, canceled) with the job's error.
- `internal/mcp`: the queue records every event to the store, so the portal
  shows the jobs of every agent process that shares the folder.

Several agents can share a store folder: each process writes its own
`active-<instance>.json` snapshot (merged on read, snapshots of dead processes
pruned), every record carries the instance - so `(instance, id)` is the global
key - and the history append/trim runs under an inter-process lock.

The plugin blocklist is per machine and user
(`plugins-disabled.json`); the plugin itself runs where the helper runs, so
disable it on the machine that runs it.

The page (`internal/portal/page.html`) has tabs: Overview, Jobs, History,
Plugins, Audit, Sessions, Radar, Metrics, Logs. Mutating endpoints require a JSON content type and
refuse a foreign `Origin`.

## Feature map (what the hub can grow into)

### Agent

- Status: version, commit, platform, uptime, memory, goroutines, open MCP
  sessions, active engine.
- Restart / reload: restart the MCP server, reload tools and plugins, reload
  configuration (with a confirmation and an audit entry).
- Capabilities: which tools are enabled, their schemas and permissions.

### Jobs and the queue

- Live jobs: state, lane (foreground/background), resources, age, progress.
- Submit a tool call from the page with its arguments (validated against the
  tool schema) and a mode/priority/resources.
- Cancel one job, drain the queue, pause/resume the background lane.
- Send input to a running input-safe job (answers to prompts, extra files).
- History: filter by state/tool/time, search, per-job detail with the result
  or error, duration and the resources it held.
- Queue metrics: wait time vs run time, per-tool throughput, failures.

### Plugins

- List manifests with source folder, commands and opt-in capabilities.
- Check each plugin: program found, hub running, port.
- Enable/disable a plugin or a capability (with a restart), edit its manifest.
- Start/stop a plugin's hub.

### Sessions and remote

- Hub status: session open, last command, idle countdown, commands and
  connections so far.
- Remote sessions: which RDP session windows exist, their state, which hub
  owns them.
- Foreground lane: what holds the user's screen right now.
- Disk collector: watched folder, received results, last chunk.

### Logs and metrics

- Tail hub, host and helper logs; filter by level or text; download.
- Performance cards per side: phases, counts, hints (already in the Metrics
  tab).
- Link health: sent/received/resend/damaged counters over time.

### Radar and maps

- The radar map as a graph: nodes, edges, deltas, snapshot age.
- Cadence and dependencies; which sources are stale.
- Commitments and their status.

### Operations

- Health endpoint (`/healthz`) for watches and scripts.
- Audit trail: who did what from the page, when (done: `GET /api/audit`, Audit tab).
- Auth: a token (or localhost-only by default) before any mutating action.
- Themes/refresh rate; a compact mobile layout.
- Alerts: a banner when a job fails, the hub dies or a record goes stale (done: `GET /api/alerts`).

## API rules

- GET is read-only; every change is a POST with a named action.
- With `-token`, every POST also needs `Authorization: Bearer <token>`; a wrong
  or missing token is 401.
- Unknown actions and bad bodies are 400 with `{"error": ...}`.
- A source that is not provided has no route (404), so the same portal works
  in the agent, the dashboard and tests.
- Responses are JSON, `Cache-Control: no-store`.

## Testing

- Unit: `internal/portal` with fake sources (routes, limits, errors, method
  checks); `internal/jobstore` (round trip, atomic replace, damaged lines);
  `internal/jobs` (event order, failure, cancellation); `internal/mcp` (active
  snapshot and history for a real submitted job).
- Manual: `goui dashboard`, then open the page and each tab.

## Milestones

1. Portal API + job store + scheduler events + tabs (done).
2. In-process portal: the MCP process can serve the same API and page
   (`mcp.ServeWith`, done in the library; `goui mcp` does not expose it yet).
3. Several agents per store: per-process snapshots, instance-keyed ids and an
   inter-process lock (done).
4. Input for long jobs: a tool can opt into the job's input channel
   (`runInput`) and is then submitted input-safe, fed by `goui_queue_input` and
   `POST /api/jobs/{id}/input` (the interface and endpoints are done; no
   shipped tool opts in yet).
5. Plugin management: enable/disable and checks are done; editing manifests
   and restarting a plugin's hub from the page are not.
6. Radar, disk collector and session views: the hub/session, disk received
   and Radar views are done (Radar reads the running hub's JSON API; the map is
   summarized as counts).
7. Auth and audit: an optional action token, an audit log of every mutation
   (in `audit.jsonl`, shown in the Audit tab) and banner alerts are done;
   per-user accounts are not.
