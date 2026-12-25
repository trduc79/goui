# Code map: features to code

A lookup table for finding where a feature lives, so you can read the right
files first instead of exploring. It maps features to packages, files and entry
points. It records what the code does only; for behaviour, flags and design,
follow the linked doc.

Paths are relative to the repo root. File names and `func` names are the
anchors to search for; line numbers drift, so they are not recorded.
When you add, rename or remove a feature, update the row here in the same PR.

## 1. Process layout

goui is one binary (`cmd/goui`) that plays several roles.

| Role | Entry point | Notes |
|---|---|---|
| CLI | `main()` in `cmd/goui/main.go`: one `case` per subcommand | Subcommand names: windows, find, info, controls, tree, wait, screenshot, click, type, key, settext, scroll, activate, state, move, pin, unpin, pins, queue, clean, plugins, modes, applink, slack, edge, teams, windowsapp, remotedesktop, helper, remote, disk, dashboard, storageexplorer, onenote, excel, word, mcp, version |
| MCP server (stdio, JSON-RPC) | `case "mcp"` in `main.go` -> `internal/mcp/server.go` | Tools are registered in `internal/mcp/*.go` (section 3) |
| Host hub (the one process that talks to the helper) | `cmdRemoteHub` in `cmd/goui/hub.go` | `runViaHub` is how a CLI call or MCP tool reaches it; state in `hub_stats.go` |
| Helper (runs inside the RDP session) | `cmdHelper` in `cmd/goui/remote.go` -> `internal/rdpbridge` `HelperServe` / `remote_windows.go` | Executor ops are listed in `internal/rdpbridge/ops.go` |
| Host remote client | `cmdRemote` in `cmd/goui/remote.go` | `remote` subcommands: keygen, keyimport (`linkkey.go`), ping, apps, snapshot, teams-snapshot, act, restart, teams, edge, plugin, paste, hub, keepalive, probe-input, wake-probe (`remote_wake.go`), plus the shell family (az, ps, cmd, ctx, adf, sql, recipe, job and others) routed to `cmdRemoteShell` in `remote_shell.go` |
| Radar hub / dashboard | `cmdRadar` in `cmd/goui/radar.go` (`serve`, watch via `runRadarWatch`); UI in `radar.html`, `radar.js` | `goui radar serve`; the remote families dbx, blob, radar and fix are routed in `cmdRemote` |
| Web portal / dashboard | `cmd/goui/dashboard.go`, `dashboard_hub.go` -> `internal/portal` | |

## 2. Local desktop automation (no remote session)

| Feature | Code |
|---|---|
| Win32 wrapper: window discovery, input, foreground, capture | `internal/w32` |
| Raw UI Automation COM client | `internal/uia` |
| Window listing, queries (glob match), controls, click/type/key/set text, scroll, screenshot | `internal/automation` (`window.go`, `query.go`, `controls.go`, `input.go`, `screenshot.go`) |
| Foreground action queue and the pin | `internal/automation/engine.go`, `foreground.go`, `pin.go` |
| Strict input guard (`GOUI_STRICT`, `-strict`) | `internal/automation/strict.go`; remote variant `internal/rdpbridge/strict.go` |
| Which commands need foreground / brief activation / background | `internal/inputmode`; printed by `cmd/goui/modes.go` (MCP `goui_input_modes`); doc: [input-modes.md](input-modes.md) |
| Locate an app's main window, including tray apps | `internal/appwin` |
| Read-only snapshots of any app window via UIA | `internal/appsnap` |
| Job scheduler (two lanes) | `internal/jobs`; durable view for other processes `internal/jobstore`; inter-process lock `internal/filelock` |
| MCP job queue (`goui_queue_*`, `goui queue`) | `internal/mcp/queue.go`; lane choice `lanes.go`; refuses window-close chords `guard.go` (`closesWindow`); `cmdQueue` in `main.go` |
| Stale file cleanup (`goui clean`) | `cmd/goui/clean.go` |
| Env resolution for long-lived processes; `.env` next to the exe | `internal/envx`, `internal/dotenv` |

### App adapters (all UI Automation)

| App | Package | CLI | MCP prefix |
|---|---|---|---|
| Slack Desktop | `internal/slack` | `goui slack` (`cmdSlack` in `main.go`) | `goui_slack_*` |
| Microsoft Teams | `internal/teams` | `goui teams` (`runTeams`) | `goui_teams_*` |
| Windows App (W365 / AVD) | `internal/windowsapp` | `goui windowsapp` | `goui_windowsapp_*` |
| Remote Desktop Connection (mstsc) | `internal/remotedesktop` | `goui remotedesktop` (`cmdRemoteDesktop`) | `goui_remotedesktop_*` |
| Azure Storage Explorer | `internal/storageexplorer` | `goui storageexplorer` | `goui_storageexplorer_*` |
| OneNote | `internal/onenote` | `goui onenote` | `goui_onenote_*` |
| Excel | `internal/excel` | `goui excel` | `goui_excel_*` |
| Word | `internal/word` | `goui word` | `goui_word_*` |
| Edge windows and tabs | `internal/edge` | `goui edge` | `goui_edge_*` |
| Native/web variants of one app | `internal/applink`; `cmd/goui/applink.go`; plan [plan-app-link.md](plan-app-link.md) | `goui applink` | `goui_app_link` |

## 3. MCP tools to files

All registered in `internal/mcp`. The portal's view of the MCP process is in
`portal.go`.

| Tools | File |
|---|---|
| `goui_slack_*`, `goui_teams_*`, `goui_windowsapp_*`, `goui_remotedesktop_*`, `goui_storageexplorer_*`, `goui_edge_*`, `goui_onenote_*`, `goui_excel_*`, `goui_word_*`, generic window tools (`goui_windows`, `goui_find_window`, `goui_window_info`, `goui_controls`, `goui_screenshot`, `goui_click`, `goui_type`, `goui_key`, `goui_set_text`, `goui_activate`, `goui_window_state`, `goui_move_window`, `goui_scroll`, `goui_wait_window`, `goui_pin`, `goui_unpin`, `goui_status`), `goui_input_modes` | `tools.go` |
| `goui_app_link` | `applink.go` |
| `goui_queue_submit/status/cancel/input` | `queue.go` |
| `goui_remote_adf/dbx/blob/az/sql/ps/cmd/job/ctx` | `remote_shell.go` (runs `goui remote <family> -json`) |
| `goui_remote_disk`, `goui_disk_received` | `remote_disk.go` |
| `goui_remote_edge` | `remote_edge.go` |
| `goui_remote_update` | `remote_update.go` (also `cmd/goui/remote_update.go`) |
| `goui_remote_keepalive` | `remote_keepalive.go` (also `cmd/goui/hub_keepalive.go`) |
| `radar_find/lineage/eta/why/today/impact/ack/note/resolve/brief/alerts/propose` | `radar.go` (reads the folder in `GOUI_RADAR_DIR`) |

## 4. Remote-session link (host <-> helper)

Docs: [remote-link.md](remote-link.md), [protocol.md](protocol.md),
[plan-stealth-input.md](plan-stealth-input.md), [WINDOWS_APP_PLAN.md](WINDOWS_APP_PLAN.md).

| Layer / feature | Code (`internal/rdpbridge` unless noted) |
|---|---|
| Optical code, host -> typed lines, helper -> screen | `optical.go`, `optical_windows.go`, `typer_windows.go`; code format `internal/visualcode` (GVC-1); billboard window `billboard_windows.go` |
| Frames, reliable link (ack, NACK, dedupe) | `frame.go`, `link.go`, `transport.go` |
| Encryption and authentication of payloads | `secure.go` (key from `GOUI_LINK_KEY`) |
| Connection start (knock) | `knock.go`, `session.go` |
| Messages, chunking, compact encodings | `codec.go`, `chunk.go`, `argcodec.go`, `shellcodec.go`, `dicts.go`; lossless binary JSON `internal/jsonb` |
| Input delivery: real input vs posted (background) | `inputmode.go`, `foreground_windows.go`, `posted_windows.go`, `gates.go` |
| Technique ladder before a background knock | `ladder.go` |
| Probes (decoy input probes 13.7, probe 7b focus) | `probeinput.go`, `probeinput_windows.go`, `probeclick_windows.go`, `echo.go`; CLI `cmd/goui/remote_probe.go`, `remote_probefocus.go` |
| Which executor ops may drive windows (code turns yellow) | `windowops.go` (`DrivesWindows`), `ops.go` |
| Pause / emergency stop | `pause.go` |
| Metrics and run records (`~/goui/metrics`) | `metrics.go`, `record.go`; doc [metrics-and-tuning.md](metrics-and-tuning.md) |
| Remote audit log (host side) | `cmd/goui/remote_audit.go` |
| Paste into the session | `cmd/goui/paste.go` |
| Helper-side app snapshots (`apps`, `snapshot`) | `cmd/goui/apps.go` (`remoteApps`) |
| Updating the helper (`goui remote update`) | `cmd/goui/remote_update.go`, `internal/mcp/remote_update.go`; doc [operations.md](operations.md) |
| Keep-alive: the hub pings the helper while goui is quiet (`goui remote keepalive`, hub `-keep-alive`) | `cmd/goui/hub_keepalive.go` (`keepAlive`, `keepAliveTick`, `cmdRemoteKeepAlive`), `internal/mcp/remote_keepalive.go`; doc [operations.md](operations.md) |

## 5. Shell operations in the session (helper side)

Package `internal/shellx`; request types in `internal/shellreq`. Docs:
[shell.md](shell.md), [plan-powershell-helper.md](plan-powershell-helper.md).
Host side: `cmd/goui/remote_shell.go`, `scriptcache.go`, `stdin_forward.go`.

| Feature | Files in `internal/shellx` |
|---|---|
| Service entry, process spawning, kill-on-close job object | `service.go`, `proc.go`, `procjob_windows.go` |
| Azure CLI, read-only allowlist | `az.go`, `azrules.go`, `arm.go` (ADF fast path) |
| PowerShell, script cache, prelude | `ps.go`, `scriptcache.go` (also host `cmd/goui/scriptcache.go`) |
| Classic command shell (`cmd`) | `plainshell.go` |
| Saved context | `ctx.go` |
| SQL (SELECT-only guard), recipes | `sql.go`, `sqlguard.go`, `sql_recipes.go` |
| Databricks, blob | `dbx.go`, `dbx_recipes.go`, `blob.go`, `blobfix.go` (lease fix) |
| Recipes, "changed since last reply" | `recipes.go`, `changed.go` |
| ADF: why / failures / copy / deps / rerun | `why.go`, `adf_failures.go`, `copy.go`, `deps.go`, `adfwrite.go` |
| Failure classifier, runbook drafts | `classify.go`, `runbook.go` |
| Redaction (cards and similar, by default) | `redact.go`, `todisk.go` (`diskRedact`) |
| Columnar reply format | `table.go` (helper), `render.go` (host) |
| Long calls as jobs | `jobs.go` |
| Audit log on the remote | `audit.go` |
| Map harvesters (ADF, SQL, Power BI, observed) | `mapadf.go`, `mapsql.go`, `pbimap.go`, `mapobserved.go` |
| Radar watch on the helper | `radarwatch.go`, `radarjobs.go`, `radarprobe.go`, `radarcontrol.go`; host driver `runRadarWatch` in `cmd/goui/radar.go` |

## 6. Bulk results over the redirected drive

Package `internal/disktalk`. Docs: [disk.md](disk.md) (current),
[plan-disktalk.md](plan-disktalk.md) (design, phases D0-D4).
Host CLI `cmd/goui/disk.go` (`goui disk`); MCP `goui_remote_disk`,
`goui_disk_received`; helper side `internal/shellx/psdisk.go`, `sqlstream.go`,
`todisk.go`.

| Part | Files |
|---|---|
| Drive worker with watchdog, health | `drive.go`, `drive_windows.go`, `health.go` |
| Sealed chunks, output formats | `cutter.go`, `format.go`, `helper.go`, `op.go`, `sizing.go` |
| Host collector | `collector.go`, `watch_windows.go` |
| Request queue (D4) | `queue.go` |
| Benchmark (D0) | `bench.go` |

## 7. Plugins

`internal/plugin`: manifests (`manifest.go`), built-ins (`edge_manifest.go`,
`godisktalk_manifest.go`), argument checks (`check.go`), blocklist
(`blocklist.go`), stats (`stats.go`). CLI `cmd/goui/plugins.go`,
`plugin_debug.go`. Doc: [plugins.md](plugins.md). Edge control from the host:
`goui remote edge` / `goui_remote_edge`; plan [plan-edge-native.md](plan-edge-native.md).

## 8. Radar

Docs: [plan-radar.md](plan-radar.md), [radar-notes.md](radar-notes.md),
[radar-r0.md](radar-r0.md), [r0-gather.md](r0-gather.md). Skills:
`.claude/skills/radar-discover`, `radar-triage`.

| Part | Code |
|---|---|
| Hub, the one writer of a Radar folder; read-only open | `internal/radar/api.go`, `lock_windows.go` / `lock_other.go`, `session.go` |
| Store, snapshot | `store.go`, `snapshot.go` |
| Map graph and persistence, ingest of harvested rows | `graph.go`, `graph_store.go`, `ingest.go` |
| Column lineage, Power BI report definitions | `columns.go`, `report.go` |
| Cadence, timing model, normal behaviour, warnings | `cadence.go`, `timing.go`, `normal.go`, `warnings.go` |
| Commits (promises), holidays calendar, dataset state at time T | `commit.go`, `holidays.go`, `state.go` |
| Triage loop, incidents, morning brief | `triage.go`, `incidents.go`, `brief.go` |
| Suggestions waiting for a person | `suggest.go` |
| Alert delivery and desktop toast | `notify.go`; `internal/notify` |
| Config files (JSON) | `config.go` |
| Host CLI, dashboard | `cmd/goui/radar.go`, `radar.html`, `radar.js` |
| Helper-side recipes and watch | section 5 |
| MCP tools | `internal/mcp/radar.go` |

## 9. Portal, audit, dashboards

| Feature | Code |
|---|---|
| Web hub JSON API (status, jobs, history, plugins, logs, hub control) | `internal/portal`; wiring `cmd/goui/dashboard.go`, `dashboard_hub.go` (Windows) / `dashboard_hub_other.go`; doc [portal.md](portal.md) |
| Append-only audit log (`GOUI_AUDIT_FILE`, default `~/goui/audit.jsonl`): portal actions and remote commands | `internal/audit`; writers `internal/portal`, `cmd/goui/remote_audit.go` |
| Dashboard of run metrics | `cmd/goui/dashboard.go`; doc [metrics-and-tuning.md](metrics-and-tuning.md) |

## 10. Tests, build, scripts

| Item | Where |
|---|---|
| Unit tests | `*_test.go` next to the code; live tests are gated by `GOUI_LIVE_*`-style env vars and live in `*_live_test.go` (`nolive_test.go` covers the non-live build). Doc: [testing.md](testing.md) |
| Build | `build.ps1`; `go build ./...`, `go test ./...` |
| Helper scripts | `scripts/` (`Start-GouiMCP.*`, `Use-PortableGo.ps1`, `Import-DotEnv.ps1`, `Measure-Disk.ps1`, `radar-r0-*.ps1`) |
| Repo rules for agents | `AGENTS.md` (branches, paths in output, helper update) |

## 11. Where to look first, by question

- "How does a typed line reach the session?" -> `internal/rdpbridge/typer_windows.go`, `inputmode.go`, `foreground_windows.go`.
- "Why was a remote command refused?" -> `internal/rdpbridge/ops.go` (op set), `gates.go`, `internal/shellx/azrules.go`, `sqlguard.go`.
- "Add an MCP tool" -> `internal/mcp/tools.go` (local), `remote_shell.go` (remote), then the CLI `case` in `cmd/goui/main.go` or `remote.go`, then `input-modes.md` and `modes.go`.
- "Add a helper operation" -> `internal/rdpbridge/ops.go`, the executor, `argcodec.go` / `shellcodec.go`, `windowops.go` if it drives windows, then update the helper in the session (AGENTS.md).
- "Add a Radar recipe" -> `internal/shellx/recipes.go` and the recipe's own file, `radarjobs.go` if the watch should run it, `internal/radar/ingest.go` if it feeds the map.

## 12. Known wiring gaps

The in-process portal (`mcp.ServeWith`, `ServeOptions.PortalAddr`) has no caller
outside tests, so `goui mcp` does not serve it; the portal runs through
`goui dashboard`. `cmd/goui/dispatch_test.go` fails when a command that has code
behind it is not dispatched.
