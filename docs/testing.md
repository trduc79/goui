# Testing

```powershell
.\build.ps1          # go vet -unsafeptr=false, all tests, build
go test ./...
```
Unit tests need no UI: frames, link (loss/reorder/burst), argcodec, jsonb
(round trip, random docs, size), codec Result, hub plan, dashboard, compact
act, helper allowlist, goodbye-while-unacked.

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

Adapter probes also dump live UIA trees when enabled: `GOUITEAMS_PROBE=1`,
`GOUIASE_PROBE=1` and `GOUIWINAPP_PROBE=1`; see each package's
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
