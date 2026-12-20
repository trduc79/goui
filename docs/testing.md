# Testing

```powershell
.\build.ps1          # go vet -unsafeptr=false, all tests, build
go test ./...
```
Unit tests need no UI: frames, link (loss/reorder/burst), argcodec, jsonb
(round trip, random docs, size), codec Result, hub plan, dashboard, compact
act, helper allowlist, goodbye-while-unacked.

## Live tests (opt-in, drive real windows, do not touch keyboard/mouse)
| Env var | Enables |
|---|---|
| `GOUI_OPTICAL_LIVE=1` | optical link over a real billboard on this PC (loopback) |
| `GOUI_LIVE_TEAMS=1` | Teams steps (needs a Teams window already open) |
| `GOUI_LIVE_FULL=1` | `TestLiveFullRounds` |
| `GOUI_ROUNDS=N` | number of rounds |
| `GOUI_LINK_KEY` | key (`set -a && . ./.env && set +a`) |

```
go test -p 1 -timeout 40m -v ./cmd/goui/ -run TestLiveFullRounds
```
Run one package at a time (`-p 1`). Per round the test opens a session and
runs ping, apps, snapshots (teams, slack, onenote, storageexplorer), Chat
click, teams status/chats/read/scroll/search/clear-search/snapshot, Activity,
Calendar and Chat clicks, then a reconnect ping. It prints a per-step table of
times and sizes (counts only, no message text). Other live tests:
`TestLiveHub`, sessions, busy-light and billboard-button tests.
