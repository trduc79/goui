# goui documentation

| Document | Contents |
|---|---|
| [remote-link.md](remote-link.md) | The remote-session link: what it is, the host/helper model, how to run it, security |
| [protocol.md](protocol.md) | Wire formats: optical code, typed lines, frames v2, burst/NACK link, messages, compact requests, compact results (jsonb) |
| [input-modes.md](input-modes.md) | Which commands of which apps need the foreground, a brief activation, or stay in the background (`goui modes`, MCP `goui_input_modes`) |
| [plan-native-stealth.md](plan-native-stealth.md) | Native apps without the foreground: audit and live measurements, the restore fixes for Teams, Slack and Excel (B1-B3), the gaps (`act` on non-web-view apps, modifier chords), the remote-session case, and the plans for Excel cell writes over COM and VBA writes (blocked by a security setting) |
| [plan-app-link.md](plan-app-link.md) | Native and web variants of the same app linked in one table, with capability-based planning and safe fallback (`goui applink`, MCP `goui_app_link`) |
| [plugins.md](plugins.md) | Driving other tools in the remote session: plugin manifests, the edge (edgeai) plugin, opt-in capabilities, cloning a profile, adding a plugin |
| [operations.md](operations.md) | Commands and flags, billboard, safe typing, emergency stop, hub, deployment |
| [metrics-and-tuning.md](metrics-and-tuning.md) | Metrics, dashboard, test runs, performance history, tuning |
| [portal.md](portal.md) | Web portal hub: API, job store, tabs, and the feature map for status, jobs, history, plugins, logs, hub control |
| [testing.md](testing.md) | Unit and live tests, environment variables, how to run them |
| [disk.md](disk.md) | **Phases D1-D2 (implemented, not yet run on the real drive):** big results over the redirected drive: sealed chunks, drive watchdog, collector, `job export`, `-to disk` for sql, az and recipes, `goui disk` |
| [shell.md](shell.md) | **Phase 1 (implemented):** Azure CLI (read-only allowlist), PowerShell and the saved context through the helper: usage, compact results, short ids, helper flags, limits, audit log |
| [plan-powershell-helper.md](plan-powershell-helper.md) | Plan for the shell work: Phase 1 done, SQL, ADF recipes, jobs, MCP tools, godisktalk plugin and compliance questions still open |
| [plan-disktalk.md](plan-disktalk.md) | Plan for the bulk data path: large job results over the RDP-redirected drive (sealed chunks, drive worker with watchdog, host collector), phases D0-D4 and compliance questions |
| [radar-notes.md](radar-notes.md) | Radar: what is implemented in this branch (R1 core: classifier, redaction, `adf.why`, `adf.copy`, `adf.failures`, SQL/SSIS triage recipes), the concerns, and what is next |
| [plan-radar.md](plan-radar.md) | Plan for Radar: ADF failure triage tools (root-cause walk, Databricks, SSIS, copy, leases, dependency checks), the data map (lineage to Power BI, timings, SLAs), the helper-side watch, incidents and impact, the local web dashboard and the Claude layer |


The base project (UI Automation adapters for Slack, Teams, Windows App, mstsc,
Storage Explorer, OneNote, plus the CLI and MCP server) is described in the
top-level [README](../README.md).
