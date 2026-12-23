# Testing

```powershell
.\build.ps1          # go vet -unsafeptr=false ./..., go test ./..., build bin\goui.exe
.\build.ps1 -SkipVet -SkipTests   # build only
go test ./...
```
`build.ps1` loads `.env` from the repo root first, so tests see the `GOUI_*` settings
(for example `GOUI_PS_EXE`). Use `-SystemGo` to build with a Go already on PATH.
Unit tests need no UI: frames, link (loss/reorder/burst), argcodec, jsonb
(round trip, random docs, size), codec Result, hub plan, dashboard, compact
act, helper allowlist, goodbye-while-unacked.

Also without UI: the job scheduler and queue lanes (`internal/jobs`, `internal/mcp`:
lanes, guard, queue history and input), the job store and audit log
(`internal/jobstore`, `internal/audit`, `internal/filelock`), the web portal API with
fake sources (`internal/portal`, `cmd/goui/dashboard_test.go`), plugin manifests and
the blocklist (`internal/plugin`), the disk path with a simulated slow drive
(`internal/disktalk`), `goui remote update` and the helper-build check
(`cmd/goui/remote_update_test.go`), and Radar (`internal/radar`,
`cmd/goui/radar_test.go`).

Shell commands (`internal/shellx`, `internal/rdpbridge/shellcodec*`, `cmd/goui`):
az allowlist and refusals, table shaping (columns, short ids, times, budget),
context store, redaction, compact az/ctx round trips and sizes, host-side
validation, and a loopback link test with a real `Link`/`Executor`
(`TestShellOpsOverTheLink`, `TestWireSizeOfADFRuns`). On Windows these also run
the real Windows PowerShell 5.1 (text/table/json, injection safety, errors,
redaction, TTL, Constrained Language, process-tree kill, temp files removed) and
the real `az version` through the Python in the Azure CLI install; the az test
skips when Azure CLI is not installed. No Azure sign-in or network is needed.

## Live tests (opt-in, drive real windows, do not touch keyboard/mouse)
| Env var | Enables |
|---|---|
| `GOUI_OPTICAL_LIVE=1` | optical link over a real billboard on this PC (loopback) |
| `GOUI_PROBE_LIVE=1` | `TestLiveDecoyRows`: the decoy probes (rows 10, 11, 12) against goui's own windows. It takes the foreground for a few seconds, presses Shift and types into those windows |
| `GOUI_LIVE_FOREGROUND=1` | `TestLiveForegroundSurvey*` and `TestLiveForegroundGivenBack` (`cmd/goui`, needs `bin\goui.exe` and a VS Code window): sample the foreground while app commands run. `TestLiveForegroundGivenBack` fails when Teams, Slack or Excel stays in front after a command or for more than 4 s. It takes the foreground for VS Code between cases. Its cases need `GOUI_LIVE_TEAMS_CHAT` (a chat that is not open; the previous one is restored), `GOUI_LIVE_EXCEL_SHEET` (a sheet that is not active; the active one is restored) and `GOUI_LIVE_EXCEL_CELL` (changes the selection); slack channels runs whenever Slack is open |
| `GOUI_LIVE_TEAMS=1` | Teams steps (needs a Teams window already open) |
| `GOUI_LIVE_FULL=1` | `TestLiveFullRounds` |
| `GOUI_ROUNDS=N` | number of rounds |
| `GOUI_LINK_KEY` | key (`set -a && . ./.env && set +a`) |
| `GOUITEAMS_LIVE=1` | Teams adapter live tests (`internal/teams`) |
| `GOUISLACK_LIVE=1` | Slack adapter live tests (`internal/slack`) |
| `GOUIASE_LIVE=1` | Azure Storage Explorer live tests (`internal/storageexplorer`) |
| `GOUIWINAPP_LIVE=1` | Windows App live tests (`internal/windowsapp`) |
| `GOUIRDP_LIVE=1` | Remote Desktop Connection live tests (`internal/remotedesktop`; they never press Connect) |
| `GOUIEDGE_LIVE=1` | lists the running Edge windows (`internal/edge`) |
| `GOUI_EXCEL_LIVE=1`, `GOUI_WORD_LIVE=1` | Excel and Word read-only live tests (`internal/excel`, `internal/word`; the app must be open with a workbook or document) |
| `GOUITEAMS_LIVE_NAV=1` | with `GOUITEAMS_LIVE=1`, also exercises open/restore navigation (selects chats) |
| `GOUI_LIVE_TEAMS_BG=1` | `TestLiveTeamsBackgroundSearch` (`cmd/goui`, needs `bin\goui.exe` and an open Teams window) |
| `GOUI_COMPARE_LIVE=1` | with `GOUI_OPTICAL_LIVE=1` and `GOUI_EDGE_PROFILE=<edgeai profile>`: compares Teams over the optical link with edgeai in the helper (test-only variable) |
| `GOUI_TYPE_DELAY=<duration>` | typing delay used by the busy-light live test (`remote_busy_live_test.go`; test-only, the product flag is `-type-delay`) |
| `GOUI_PLUGIN_LIVE=1` | plugin live test: finds edgeai, starts its hub (`internal/plugin`; needs edgeai installed) |
| `GOUI_KEY_LIVE=1` | stop-key watcher live test (`internal/w32`; presses Insert on this PC) |
| `GOUI_TEST_AZ_LIVE=1` | read-only `az` calls against the signed-in Azure CLI (`internal/shellx`) |
| `GOUI_TEST_SQL_ADDR`, `GOUI_TEST_SQL_PW` (`GOUI_TEST_SQL_ROWS`) | SQL streaming test against a SQL Server container (`internal/shellx`; skipped when unset; keep the password out of `.env` files you share) |

Adapter probes also dump live UIA trees when enabled: `GOUITEAMS_PROBE=1`,
`GOUIASE_PROBE=1`, `GOUIRDP_PROBE=1` and `GOUIWINAPP_PROBE=1`; see each package's
`probe_test.go`.

```
go test -p 1 -timeout 40m -v ./cmd/goui/ -run TestLiveFullRounds
```
Run one package at a time (`-p 1`). Per round the test opens a session and
runs ping, apps, snapshots (teams, slack, onenote, storageexplorer), Chat
click, teams status/chats/read/scroll/search/clear-search/snapshot, Activity,
Calendar and Chat clicks, then a reconnect ping. It prints a per-step table of
times and sizes (counts only, no message text). Other live tests:
`TestLiveHub`, sessions, busy-light and billboard-button tests.
