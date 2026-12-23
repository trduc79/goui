# App Link Plan: native and web variants of the same app

Status: implemented in this branch (registry, planner, runner, CLI and MCP
surface). Scope: describe one logical app (Slack, Teams, Outlook, ...) once and
link its **native** desktop adapter and its **web** adapter (Microsoft Edge
through edgeai), so a caller can fall back from one to the other or pick the one
that supports the input mode it needs.

## The problem

The same app is automated in two places:

- **Native**: `internal/slack`, `internal/teams`, `internal/onenote`,
  `internal/storageexplorer`, ... drive the desktop app through UI Automation
  and posted Win32 input.
- **Web**: the `edge` plugin (`edgeai`, Chrome DevTools Protocol) drives Teams,
  Slack, Outlook and Power BI in Microsoft Edge. Its commands are exposed as
  `goui remote edge ...` / MCP `goui_remote_edge`.

Today the two are unrelated names in different tables:

- `goui_slack_*` tools know nothing about `edgeai slack ...`.
- `goui modes` lists concrete backends (`slack`, `edge plugin`) separately.
- Nothing says that `slack read` and `edgeai slack read` are the same purpose,
  so an agent cannot ask for "read Slack in the background, whichever way
  works".

They do not support the same things. A concrete example from
`docs/input-modes.md`:

| Purpose | Native Slack | Web Slack (edgeai) |
|---|---|---|
| read | brief (UIA activates the Electron window for a moment) | background (CDP) |
| open | brief | brief |
| search | brief | background |

So "background only" is possible for Slack reads on the web and not natively,
while other operations are only available natively.

## Goals

- One place that says, for a logical app and a capability, which backend
  supports it and in which input mode.
- A **planner** that returns the backends to try, in order, honoring:
  - a maximum allowed input mode (background only, brief allowed, ...),
  - a preferred backend,
  - whether fallback to the other backend is allowed,
  - which backends are reachable right now.
- A **runner** that executes the plan and falls back on error only when that is
  safe (read-like capabilities), or when the caller explicitly allows it for a
  mutating one.
- Read-only surfaces: `goui applink` (CLI) and `goui_app_link` (MCP), so an
  agent can inspect the link and ask for a plan before doing anything.
- Keep the data honest: every capability entry is validated against the app's
  declared variants, and unknown/duplicated entries are errors.

Non-goals (this milestone): automatically rewiring every existing tool to the
router, starting Edge or a remote session, and deciding whether a message may be
sent. The link is the routing layer; callers still own side-effect policy
(see `appwin.Prefer` for the same principle inside one backend).

## Current state

- `internal/inputmode`: a flat table of concrete apps and commands with
  `background` / `brief` / `foreground` and `measured` / `code` evidence.
  Feeds `goui modes`, `goui_input_modes` and `docs/input-modes.md`.
- `internal/appwin.Prefer`: tries interaction steps in order inside one app
  (UIA pattern, posted input, foreground).
- Native adapters: Slack, Teams, OneNote, Excel, Word, Storage Explorer, Windows App,
  Remote Desktop.
- Web adapters: the `edge` plugin manifest (`internal/plugin/edge_manifest.go`)
  allows `teams`, `slack`, `mail`, `powerbi` commands in edgeai.
- `cmd/goui/apps.go`: `remoteApps` maps a snapshot name to a native window
  finder; no web entry.

## Model

New package `internal/applink` (pure Go, no Windows dependency, so it is
testable everywhere):

```go
type Backend string // "native" | "web"

type App struct {
    Name    string   // logical name: slack, teams, outlook, powerbi, ...
    Aliases []string // e.g. mail -> outlook
    Native  string   // description of the desktop variant ("" = none known)
    Web     string   // description of the Edge/edgeai variant ("" = none known)
}

type Support struct {
    App        string
    Backend    Backend
    Capability string          // shared purpose: status, list, open, read, ...
    Mode       inputmode.Mode  // background | brief | foreground
    Mutating   bool            // fallback after an error may repeat a side effect
    Notes      string
}
```

Capabilities are strings, not a closed enum, but the common ones have constants
and a documented meaning: `status`, `list`, `open`, `read`, `search`, `threads`,
`snapshot`, `act`, `send`, `write`, `connect`, `model`, `break-lease`.

Two backends are linked only when they use the **same app name and the same
capability string**: that is the contract that `slack read` and
`edgeai slack read` mean the same thing. Anything app-specific stays a
separate capability (for example Slack `threads` is native-only today).

## Initial link table

| App | Native | Web (edgeai) | Shared capabilities |
|---|---|---|---|
| slack | Slack Desktop | Slack on the web | list, open, read, search, act |
| teams | Teams desktop | Teams on the web | list, open, read, search, act |
| outlook (`mail`) | not implemented here | Outlook on the web | list, open, read, search, act |
| powerbi | none | Power BI in Edge | open, read, model |
| excel (`xlsx`) | Excel desktop | Excel on the web | open, read, act |
| word (`docx`) | Word desktop | Word on the web | read, open (web), act (web) |
| onenote | OneNote desktop | none | status, open, read, write |
| storageexplorer | Azure Storage Explorer | none | status, list, open, act, break-lease |

Native-only extras: Slack `status`, `threads`, `snapshot`; Teams `status`,
`snapshot`; Excel `status`, `list`, `snapshot`; Word `status`, `snapshot`; OneNote `act`; Storage Explorer `act`.
Web-only extras: Slack `send`; Teams `send`; Outlook `send`; Power BI `act`; Excel `write`; Word `write`.
(Excel and Word share only the capabilities both variants list: Excel `open`, `read`, `act`; Word `read`.
`goui applink -app excel` shows the exact entries.)

A `send` entry is marked `mutating`. So are `act` (a click or typed key can
submit a form; the native Excel `act`, a cell selection, is the exception), `write` (OneNote, Excel web, Word web)
and `break-lease` (Storage Explorer). "Open"
is treated as non-mutating even though navigating a sidebar can mark an item
read; that is documented in the Slack/Teams README sections.

## Planning rules

`Registry.Plan(Request)` returns a `Plan` with ordered `Candidates` and the
`Skipped` backends with a reason.

```
Request{App, Capability, Prefer, MaxMode, AllowFallback, FallbackOnError, Unavailable}
```

1. Resolve the app name or alias.
2. Collect every support entry for (app, capability).
3. Skip a backend that is in `Unavailable` (not reachable now: no Edge, no
   remote session, app not running).
4. If `MaxMode` is set, skip entries that need a more intrusive mode. Order is
   background < brief < foreground.
5. If `AllowFallback` is false, keep exactly one candidate: the best one. If a
   preferred backend was given but did not survive the filters, return an
   error instead of silently using the other backend.
6. Order the candidates:
   - a preferred backend first,
   - then by mode (least intrusive first),
   - then native before web (stable tie-break).
7. No candidates: return an error that names, for every backend, why it was
   skipped (unsupported, unavailable, needs a more intrusive mode).

Examples:

- `slack read`, max mode background -> web (native needs brief).
- `slack read`, prefer native, fallback allowed -> native, then web.
- `slack read`, prefer native, no fallback -> native only.
- `teams search`, max mode background -> native or web, both background;
  native first by tie-break.
- `slack send`, max mode background -> web (mutating).

## Fallback rules

`Registry.Run(ctx, req, executors)` runs the plan:

- Try the candidates in order.
- A backend with no executor is skipped and the next one is tried.
- On error:
  - if the candidate is **not mutating**, try the next backend;
  - if it is mutating, stop unless `FallbackOnError` was set explicitly;
  - a canceled context always stops.
- Return the first success with the backend and mode that produced it, plus
  every attempt (backend, mode, error) for the caller's report.
- If everything failed, return one error that includes each attempt.

`FallbackOnError` is deliberately opt-in for mutating capabilities: retrying a
half-done "send" on another backend could send twice. A fallback needs a second
candidate, so `Run` only tries the other backend when `AllowFallback` was set.

## Integration

- `internal/applink`:
  - `applink.go`: types, default registry, validation, lookup, matrix.
  - `plan.go`: `Plan`, `Run`, mode ranking, rendering helpers.
  - tests next to them.
- CLI `goui applink`:
  - no `-capability`: the link matrix (text, `-json` or `-markdown`);
  - `-app`, `-capability`, `-mode`, `-prefer`, `-fallback`, `-unavailable`:
    one plan (`-fallback-on-error` is a runner option, not a CLI flag);
  - read-only, never starts an app.
- MCP `goui_app_link`: the same matrix or plan as structured JSON. Read-only.
- Docs: this plan, `docs/README.md` index, README CLI/MCP tables.

The existing `goui modes` table stays as the per-command evidence table; the
link table answers a different question ("which variant for this purpose") and
links to it through shared mode names.

## Testing

Unit tests (no UI, no Windows):

- the default registry validates: unique apps and aliases, known backends,
  valid modes, declared variant for every support entry, no duplicates;
- validation rejects a duplicate (app, backend, capability), an unknown app, a
  bad mode and a native entry for an app without a native variant;
- alias resolution (`mail` -> `outlook`);
- plan ordering by mode and by preference;
- `MaxMode` excludes brief/foreground entries;
- `AllowFallback=false` returns exactly one candidate;
- `Unavailable` removes a backend and is reported in `Skipped`;
- an impossible request returns a helpful error;
- `Run` falls back after a read error, stops after a mutating error, continues
  when `FallbackOnError` is set, skips a missing executor, and reports every
  attempt;
- CLI rendering (text, JSON, Markdown) and the MCP tool arguments.

Live tests are not needed for the registry. A future integration that actually
drives both backends would reuse the existing opt-in live suites
(`GOUI_LIVE_...`) and the edge hub.

## Milestones

1. Registry, validation and planner with tests. (done)
2. Runner with safe fallback and tests. (done)
3. CLI and MCP read-only surfaces. (done)
4. Wire native tools to the router where an edge backend exists and the
   session is reachable; keep the current behavior when it is not. (next; not
   started: only `goui applink` and `goui_app_link` call the registry today)
5. Add app pairs as they appear (`outlook` native, OneNote web, ...): one line in
   the app table and one support entry per capability.
