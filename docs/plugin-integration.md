# Integrating edgeai and other plugins

A **plugin** lets the goui helper drive another program that is installed in the
remote session (or on this host) and send its output back over the screen link.
goui ships two built-in plugins:

| Plugin | Program | Drives |
|---|---|---|
| `edge` | `edgeai.exe` | Microsoft Edge over the Chrome DevTools Protocol: tabs, page DOM, Teams/Slack/Outlook on the web, Power BI, bookmarks, profiles |
| `godisktalk` | `godisktalk.exe` | read operations on blobs, parquet/delta tables, local files and databases |

This page is the **setup and integration** guide. For the manifest format, how
the helper enforces it, and how to add your own plugin, see
[plugins.md](plugins.md); this page assumes that reference and focuses on getting
each integration working end to end.

## How goui reaches a plugin

```
host command  ->  hub  ->  helper (in the session)  ->  plugin program (CLI)
goui remote edge tabs                                    edgeai.exe tabs
```

goui invokes the plugin program as a **command line** and reads its stdout. It
does **not** speak to the program over MCP or any other RPC. The helper enforces
the plugin's manifest (which commands and flags are allowed) before running
anything; the host command line cannot widen that.

A plugin may also have a **hub**: a long-running background process the program
talks to. The helper detects it from a state file and starts it if needed. Only
`edge` has one (edgeai's orchestrator); `godisktalk` is one-shot.

## The `edge` plugin (edgeai)

edgeai is a **separate program**. goui ships only the plugin manifest that drives
it, not edgeai itself — install edgeai first.

### 1. Place `edgeai.exe` where the helper can find it

The plugin searches, in order:

1. `GOUI_EDGEAI` (an explicit path), or the helper flag `-plugin-exe edge=<path>`
2. next to `goui.exe` (`$EXEDIR`) and `$EXEDIR\bin`
3. `~/.edgeai`
4. `%LOCALAPPDATA%\edgeai`
5. anything on `PATH`

For the remote helper, the simplest is to drop `edgeai.exe` beside the helper's
`goui.exe`, or set `GOUI_EDGEAI` in the `.env` next to it.

### 2. Start the hub

edgeai uses a background **orchestrator** ("hub"). The helper reads its port from
`~/.edgeai/orchestrator.json` (`EDGEAI_STATE_DIR` moves that folder). Three ways
to bring it up:

- **Automatic (default).** Run any edge command and the helper starts the hub if
  it is not answering, waits up to 60 s, then runs the command:

  ```
  goui remote edge tabs
  ```

  Starting the hub runs edgeai's `serve`, which brings up the **orchestrator
  group only — it does not open Edge**. Automatic start is on unless the helper
  was started with `-plugin-start=false`.

- **Yourself, directly.** In the environment where `edgeai.exe` lives (the remote
  session for the helper case, or this host for local Edge):

  ```
  edgeai serve
  ```

  You cannot do this through goui as `goui remote edge serve`: `serve` is not on
  the plugin's allowlist and the helper refuses it. The helper only runs `serve`
  as its internal hub-start step.

- **From the billboard.** The **Restart plugins** button runs `edgeai stop` then
  `serve` for the `edge` plugin, stopping the group but leaving Edge and its tabs
  open. See [plugins.md](plugins.md#restart-plugins-button).

### If you already run `edgeai mcp`

edgeai's `mcp` and `serve` are two **front-ends over the same orchestrator**.
goui drives edgeai through its **CLI**, not its MCP server, so:

- goui and your MCP server are **independent clients** of the same orchestrator.
  They share Edge state (profiles, open tabs, sessions) through it, not with each
  other.
- If the orchestrator is already up, the helper detects it via
  `orchestrator.json` and reuses it — no second hub, no conflict. If `edgeai mcp`
  runs the orchestrator in-process without writing a live port to that file, the
  helper will not see a hub and will start its own `serve` group (same binary,
  same `~/.edgeai` profile store, so still fine). `goui plugins -name edge -check`
  tells you whether goui sees the hub.
- You still need `edgeai.exe` findable by the helper, because goui uses the CLI
  path regardless of the MCP server.
- goui never starts or proxies `edgeai mcp` — that command is blocked by the
  manifest.

If your Edge is **local** and you have wired the edgeai MCP server to your client
directly, you may not need the `edge` plugin at all. Use the `edge` plugin when
you need Edge driven **inside the remote session** through the goui helper.

### 3. Choose a profile

edgeai is profile-scoped. With one profile it uses that one; with several you
must say which:

- **Per call:** `goui remote edge -ep work tabs`, or the `profile` input on the
  `goui_remote_edge` MCP tool, or `--use work` inside the edgeai arguments.
- **Default:** start the helper with `-ep work` (alias `-edgeai-profile`), or put
  `GOUI_EDGEAI_PROFILE=work` in the `.env` next to the helper's `goui.exe`.
- Otherwise edgeai answers `NO PROFILE SELECTED` and lists the choices.

The `.env` only loads `GOUI_`- and `EDGEAI_`-prefixed names and never overrides a
variable already set in the environment.

### 4. Enable opt-in capabilities (off by default)

Reads and basic page control are allowed out of the box. The riskier commands
need the helper started with `-plugin-allow`:

| Capability | Adds | Helper flag |
|---|---|---|
| `edge:eval` | `eval <js>` | `-plugin-allow edge:eval` |
| `edge:clone` | `profile-open clone …` | `-plugin-allow edge:clone` |
| `edge:screenshot` | `screenshot` | `-plugin-allow edge:screenshot` |

`-plugin-allow` and the other `-plugin-*` / `-ep` flags are read **at helper
start** — restart the helper (billboard **Restart**) after changing them.
Environment values are re-read on every call. Cloning a profile is covered in
[plugins.md](plugins.md#cloning-an-edge-profile-through-the-link).

### 5. Verify

```
goui plugins -name edge -check     # finds edgeai.exe and its hub on this machine
goui remote edge profiles          # lists Edge profiles through the helper
goui remote edge status
goui remote edge tabs              # first real drive
```

With the helper started `-debug`, the billboard shows a line like
`plugin edge: edgeai.exe found, hub up on port 9222`, and per-call metrics.

### Minimal remote `.env` (next to the helper's `goui.exe`)

```
GOUI_LINK_KEY=...                  # required for any remote use
GOUI_EDGEAI=C:\path\edgeai.exe     # optional if edgeai is on PATH or beside goui.exe
GOUI_EDGEAI_PROFILE=work           # optional default profile
```

## The `godisktalk` plugin

godisktalk is also a **separate program**; goui ships only the manifest. It has
**no hub** — every call starts the program, which reads its own `.env` next to it
and exits.

### Place `godisktalk.exe`

Searched in order: `GOUI_GODISKTALK`, next to `goui.exe` (`$EXEDIR`) and
`$EXEDIR\bin`, `~/godisktalk`, `%LOCALAPPDATA%\godisktalk`, then `PATH`.

### Use it

```
goui remote plugin godisktalk ops
goui remote plugin godisktalk version
goui remote plugin godisktalk -- op --json '{"op":"blob.head","args":{...}}'
```

Only `ops`, `version` and `op --json '...'` are allowed. godisktalk itself
refuses `powershell.run`, `agent.update`, and any operation that writes unless
`--allow-write` is given. The one opt-in, `godisktalk:write`, lets `--allow-write`
through for the rare data fix (for example breaking a blob lease):

```
# on the remote
goui helper serve -plugin-allow godisktalk:write
```

## Other plugins

More plugins can be added as JSON manifests without changing goui — put a file in
`plugins\` next to `goui.exe`, or in `~/goui/plugins`. See
[plugins.md](plugins.md#adding-a-plugin) for the manifest fields and a minimal
example, then drive it with `goui remote plugin <name> [options] [-- <args>]`.

To see what is known and switch plugins on or off:

```
goui plugins                 # what is known: commands and opt-ins
goui plugins -json
```

A plugin can be disabled without editing its manifest, via a names list in
`plugins-disabled.json` under `~/goui` (or `GOUI_PLUGIN_BLOCKLIST`), or the
plugins tab of the portal.

## Reference: flags and environment

| Name | Where | Meaning |
|---|---|---|
| `-plugin-allow <plugin>:<cap>` | helper, at start | turn on an opt-in capability; repeatable |
| `-plugin-exe <plugin>=<path>` | helper, at start | the program's path; repeatable |
| `-plugin-start` (default true) | helper, at start | start a plugin's hub when it is not running |
| `-ep <name>` / `-edgeai-profile <name>` | helper, at start | default edgeai profile |
| `-plugin-profile <plugin>=<profile>` | helper, at start | default profile for any plugin with a `profile_flag` |
| `GOUI_EDGEAI` | env / `.env` | path to `edgeai.exe` |
| `GOUI_EDGEAI_PROFILE` | env / `.env` | default edgeai profile (the flag wins) |
| `EDGEAI_STATE_DIR` | env / `.env` | folder holding `orchestrator.json` (default `~/.edgeai`) |
| `GOUI_GODISKTALK` | env / `.env` | path to `godisktalk.exe` |
| `GOUI_PLUGIN_BLOCKLIST` | env / `.env` | path to the disabled-plugins list |

## See also

- [plugins.md](plugins.md) — manifest format, helper enforcement, capabilities, cloning a profile, adding a plugin.
- [remote-link.md](remote-link.md) — the remote-session link, the host/helper model, and running it.
- [portal.md](portal.md) — the web portal, including the plugins on/off switch.
