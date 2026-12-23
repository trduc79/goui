# Plan: stealth (background) mode per app

Status: plan only, for review. Source of truth for the per-command classification
is `internal/inputmode/inputmode.go` (`goui modes`, docs/input-modes.md) on
`origin/main` (the table below was checked against it at `1f54bb6` and again against the current `goui modes`; it still matches). "Stealth" here means **Background**: the app is
neither activated nor given real input. **Brief** (activates for a moment) and
**Foreground** are not stealth.

The detailed audit, the live measurements and the plans for Excel cell and
VBA writes are in [plan-native-stealth.md](plan-native-stealth.md).

## Where each app stands

| App | Background (stealth) | Brief / Foreground (not stealth) | Fully stealth? |
| --- | --- | --- | --- |
| Teams | status, chats, read, scroll, snapshot, windows, search | open: brief (measured, about 0.4 s); write (send a message): foreground, needs confirmation | reads: yes; sending: no by design |
| Slack | status, threads, clear-search, windows | channels; open, read, open-thread, read-thread, scroll-thread, search, open-result, open-*-window | reads only, navigation is brief |
| OneNote | status, read, open, write | - | **yes** |
| Excel (native) | status, sheets, read, snapshot | open sheet, select cell | reads: yes |
| Excel (web via edge plugin) | read, act | open | reads: yes |
| Word (native) | status, read, snapshot | - | **yes** (read) |
| Word (web via edge plugin) | read, act | open | reads: yes |
| Outlook | **no goui adapter** | - | not supported |
| Edge (native) | windows, status, tabs, dialog | navigate, activate-tab, answer-dialog | reads: yes |
| Edge plugin (edgeai) | tabs, text, query, snapshot, app reads, click, type, press, scroll, goto | select, open | most: yes |
| Storage Explorer | status, nodes, properties, blobs, select, open-container, navigate, tree, filter, sort, break-lease | - | **yes** |
| Windows App | status, devices | open, connect | reads: yes |
| Remote Desktop (mstsc) | status, recent, open, connect | - | **yes** |
| RDP session input | posted keys/digits/space/Enter with the `focus` technique (probe) | plain posting while behind; real modifier chords | improved, not complete |

## Checklist

Already fully stealth (nothing to do)
- [x] OneNote (status, read, open, write)
- [x] Storage Explorer (all commands)
- [x] Remote Desktop Connection (status, recent, open, connect)
- [x] Word native reads, Excel native reads, Teams/Slack reads, Edge reads

Worth improving (target: move Brief to Background where possible)
- [ ] Slack navigation (open/read/search): try pure posted input instead of UIA Select/Invoke
- [ ] Excel/Word "open" via the edge plugin: keep the tab in the background instead of bringing it forward
- [ ] Edge `navigate`/`activate-tab`/`answer-dialog`: verify whether the focus technique removes the brief activation
- [ ] Windows App `open`/`connect`: launching an app necessarily shows it; document as inherently brief
- [ ] Edge plugin `select`/`open`: same tab-front question

Cannot be stealth (by policy or nature)
- [ ] Teams "write (send a message)": foreground and confirmation by design
- [ ] Anything on a lock or credential screen

Needs a goui adapter first
- [ ] Outlook desktop: no adapter exists; would start from `internal/mcp/tools.go` + a UIA probe

Live checks (each marked when run)
- [x] Teams window open + `goui teams status` (background, measured 2026-12-23; `open` found brief, see plan-native-stealth.md 6.1)
- [x] Slack window open + `goui slack status` (background, measured 2026-12-23)
- [x] Excel window open + `goui excel status` (background, measured 2026-12-23; `open`/`select` brief)
- [x] Word window open + `goui word status` (background, measured 2026-12-23; `read` not run, no document open)
- [ ] Edge window open + `goui edge status`
- [ ] Storage Explorer + `goui storageexplorer status`
- [ ] RDP session + posted-input ping with the session behind (already probed: works with `focus`)

## What "implement it" means per item

For a Brief row, the implementation task is to replace the pattern that
activates the window (usually UIA `Invoke`/`Select` or a launch) with posted
input that does not, then measure with `goui modes` and `docs/input-modes.md`.
For Outlook it is a new adapter. Every change follows the repo loop: branch
from `origin/main`, `go build ./...` + `go test ./...`, PR.
