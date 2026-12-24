# goui documentation

| Document | Contents |
|---|---|
| [code-map.md](code-map.md) | Feature-to-code map: which package, file and function implements each feature, so code can be found without exploring |
| [remote-link.md](remote-link.md) | The remote-session link: what it is, the host/helper model, how to run it, security |
| [protocol.md](protocol.md) | Wire formats: optical code, typed lines, frames v2, burst/NACK link, messages, compact requests, compact results (jsonb) |
| [input-modes.md](input-modes.md) | Which commands of which apps need the foreground, a brief activation, or stay in the background (`goui modes`, MCP `goui_input_modes`) |
| [plan-app-stealth.md](plan-app-stealth.md) | Plan: background (stealth) mode per app, where each app stands against `internal/inputmode` |
| [plan-native-stealth.md](plan-native-stealth.md) | Native apps without the foreground: audit and live measurements, the restore fixes for Teams, Slack and Excel (B1-B3), the gaps (`act` on non-web-view apps, modifier chords), the remote-session case, and the plans for Excel cell writes over COM and VBA writes (blocked by a security setting) |
| [plan-stealth-input.md](plan-stealth-input.md) | Plan and status: background control of a Remote Desktop session (`-input background\|auto`, `-technique`, the decoy probes `goui remote probe-input`, the ladder guard, queue lanes, window-driving commands on the helper) |
| [plan-app-link.md](plan-app-link.md) | Native and web variants of the same app linked in one table, with capability-based planning and safe fallback (`goui applink`, MCP `goui_app_link`) |
| [plan-edge-native.md](plan-edge-native.md) | Plan and status: native Edge control through UI Automation, without CDP (`goui edge`, MCP `goui_edge_*`; milestones 1-4 partly built) |
| [plugins.md](plugins.md) | Driving other tools in the remote session: plugin manifests, the edge (edgeai) and godisktalk plugins, opt-in capabilities, cloning a profile, adding a plugin |
| [plugin-integration.md](plugin-integration.md) | Setup companion to plugins.md: getting edgeai and godisktalk working end to end — placing the program, starting the edgeai hub, the `edgeai mcp` vs hub relationship, profiles, capabilities, verifying, and the env/flags reference |
| [operations.md](operations.md) | Commands and flags, environment variables, billboard, safe typing, emergency stop, hub, updating the helper, deployment |
| [remote-offline-tools.md](remote-offline-tools.md) | Bringing a portable tool (a zip) onto a hardened, offline remote session with `disk unzip`: verify, send, unpack, wire the environment, restart. The `powershell-portable` and `git-portable` skills follow it |
| [metrics-and-tuning.md](metrics-and-tuning.md) | Metrics, dashboard, test runs, performance history, tuning |
| [portal.md](portal.md) | Web portal hub (`goui dashboard`): API, job store, tabs, and the feature map for status, jobs, history, plugins, logs, hub control |
| [testing.md](testing.md) | Unit and live tests, environment variables, how to run them |
| [disk.md](disk.md) | **Phases D1-D2 (implemented, not yet run on the real drive):** big results over the redirected drive: sealed chunks, drive watchdog, collector, `job export`, `-to disk` for sql, az and recipes, `goui disk` |
| [shell.md](shell.md) | **Implemented:** Azure CLI (read-only allowlist), ADF/Databricks/blob recipes, SQL, PowerShell and cmd, jobs and the saved context through the helper: usage, compact results, short ids, helper flags, limits, audit log |
| [plan-powershell-helper.md](plan-powershell-helper.md) | Plan for the shell work: the design behind shell.md (families, wire format, jobs, audit), with the parts still open |
| [plan-gitbash-shell.md](plan-gitbash-shell.md) | Plan only, not implemented: a Git Bash shell family (`-shell bash`) modelled on the `cmd` family |
| [plan-disktalk.md](plan-disktalk.md) | Plan for the bulk data path: large job results over the RDP-redirected drive (sealed chunks, drive worker with watchdog, host collector), phases D0-D4 and compliance questions |
| [radar-notes.md](radar-notes.md) | Radar implementation notes, real-environment observations, operational gaps and cross-phase additions |
| [plan-radar.md](plan-radar.md) | Plan for Radar: ADF failure triage tools (root-cause walk, Databricks, SSIS, copy, leases, dependency checks), the data map (lineage to Power BI, timings, SLAs), the helper-side watch, incidents and impact, the local web dashboard and the `radar_*` MCP tools |
| [radar-r0.md](radar-r0.md) | Radar phase R0: the checklist of what the remote session needs (az, extensions, Databricks, SQL, Power BI) and the short commands that prove each one |
| [r0-gather.md](r0-gather.md) | Radar phase R0: a read-only prompt for a model in the remote session to gather the environment facts with the goui MCP tools and reply with a short report |
| [mockups/radar-flow.html](mockups/radar-flow.html) | Static HTML mockup of the Radar flow map |
| [radar-implementation-status.md](radar-implementation-status.md) | Current Radar code inventory, implementation gaps, real-environment facts and decisions required before completion |

Plans kept at the repository root (not in `docs/`):

| Document | Contents |
|---|---|
| [JOB_QUEUE_PLAN.md](JOB_QUEUE_PLAN.md) | The job queue and dispatcher (`goui_queue_*`, two lanes, resource locks); implemented, with the notes on what changed |
| [WINDOWS_APP_PLAN.md](WINDOWS_APP_PLAN.md) | The Windows App RDP bridge plan; its core is implemented under other names (`internal/rdpbridge`, `goui helper`, `goui remote`) |

The base project (UI Automation adapters for Slack, Teams, Windows App, mstsc,
Storage Explorer, OneNote, Excel, Word, Edge, plus the CLI and MCP server) is
described in the top-level [README](../README.md).
