# goui

Windows GUI automation for AI agents and scripts, written in Go with no
third-party dependencies. Single static `goui.exe`; exposes a CLI and an MCP
stdio server.

**Background-first:** finding windows/controls, clicking, setting/typing text,
sending keys, scrolling, moving/resizing/hiding windows and screenshots all
work by posting Win32 messages and capturing with PrintWindow — they never take
the foreground or move the mouse, so they do not interrupt whatever the user is
doing. Foreground input is opt-in (`--foreground` / `foreground: true`) and is
serialized through one queue; a pin can hold a window in front for multi-step
foreground work.

## Agent quick start

Read this repository in this order:

1. `cmd/goui/main.go` — CLI command names, flags, dispatch, version/build metadata,
   and the `mcp` server entry point.
2. `internal/mcp/server.go` and `internal/mcp/tools.go` — MCP protocol behavior,
   tool names/schemas, target resolution, and the initialize instructions exposed
   to MCP clients.
3. `internal/automation/` — the implementation behind both CLI and MCP actions.
   Use `types.go` for result/query shapes, `window.go` for discovery, `controls.go`
   for control enumeration, and `input.go` for click/type/key behavior.
4. `internal/w32/` only when changing or debugging the Win32 syscall layer.
5. Tests beside the implementation — not every probe or package needs to be read
   for a normal feature change.

### Which partition to read

| Task | Start here | Usually also read |
| --- | --- | --- |
| Add or change a CLI command/flag | `cmd/goui/main.go` | `internal/automation/*.go`, `internal/mcp/tools.go` if MCP behavior should match |
| Add or change an MCP tool | `internal/mcp/tools.go` | `internal/mcp/server.go`, `internal/automation/engine.go`, relevant automation file |
| Change window/control discovery or matching | `internal/automation/window.go`, `internal/automation/controls.go`, `internal/automation/types.go` | `internal/automation/query.go`, `internal/w32/window.go`, `internal/w32/api.go` |
| Change click/type/key/scroll behavior | `internal/automation/input.go` | `internal/w32/input.go`, `internal/automation/controls.go` |
| Change foreground queue or pin behavior | `internal/automation/foreground.go`, `internal/automation/pin.go` | `internal/w32/api.go`, `internal/mcp/tools.go` |
| Change screenshot behavior | `internal/automation/screenshot.go` | `internal/w32/screenshot.go` |
| Change low-level Win32/window APIs | `internal/w32/api.go` and the relevant `w32/*.go` file | matching automation file and tests |
| Investigate Slack Desktop accessibility parsing | `internal/slack/parse.go` and `internal/slack/types.go` | `internal/uia/uia.go`, `internal/uia/probe_*_test.go` |
| Investigate Microsoft Teams accessibility parsing | `internal/teams/parse.go` and `internal/teams/types.go` | `internal/teams/probe_test.go`, `internal/uia/uia.go` |
| Investigate Windows App accessibility parsing | `internal/windowsapp/parse.go` and `internal/windowsapp/types.go` | `internal/windowsapp/probe_test.go`, `internal/uia/uia.go` |
| Investigate Remote Desktop Connection (mstsc) dialog parsing | `internal/remotedesktop/client.go` and `internal/remotedesktop/parse.go` | `internal/remotedesktop/probe_test.go`, `internal/remotedesktop/live_test.go` |
| Investigate Azure Storage Explorer accessibility parsing | `internal/storageexplorer/parse.go` and `internal/storageexplorer/types.go` | `internal/storageexplorer/probe_test.go`, `internal/uia/uia.go` |
| Debug raw UI Automation COM behavior | `internal/uia/uia.go` | `internal/uia/probe_*_test.go` |
| Add or update tests | test file beside the package | `go test ./...` for the final focused verification |

### Runtime architecture

```text
CLI (cmd/goui/main.go)
  or MCP (internal/mcp/server.go + tools.go)
        |
        v
automation.Engine (internal/automation/engine.go)
  +-- window/control/query/screenshot methods
  +-- foreground FIFO queue
  +-- foreground pin manager
        |
        v
raw Win32 wrappers (internal/w32/*.go)
```

- The CLI and MCP server create a new `automation.Engine` for their process.
- MCP foreground queue and pin state belong to the long-lived `goui mcp`
  process; they are **not** shared with a separate CLI process.
- Background actions go through Win32 posted/send messages or PrintWindow and
  should not activate or focus the target.
- Foreground actions go through `ForegroundQueue`, activate the target, wait for
  it to become foreground, and use `SendInput`. After the action, the queue
  restores the target's previous visible/minimized/maximized state and the
  previous foreground window.
- `internal/uia` is a separate raw UI Automation COM client used by the app
  adapters. `internal/slack` and `internal/teams` define app-specific UIA
  parsing/types and back the `goui slack`/`goui teams` CLI commands and the
  `goui_slack_*`/`goui_teams_*` MCP tools.

### Common implementation workflow

For a typical automation feature:

1. Add or confirm the public MCP/CLI contract.
2. Implement or update the behavior in `internal/automation/`.
3. Use `internal/w32/` only for new Win32 capabilities or syscall fixes.
4. Add the smallest package-level test that proves the behavior.
5. Run `go test ./...`; use `.\build.ps1 -SystemGo` or `.\build.ps1` after tests
   when a real executable needs to be produced.

For a Slack/complex UI investigation:

1. Start with `goui_windows` or the CLI `windows` command to obtain the target hwnd.
2. Use `goui_controls` or `controls` for exposed Win32 controls.
3. Use `goui_screenshot` or `screenshot` for visually rendered/custom UI.
4. Only then inspect `internal/uia` or `internal/slack` for app-specific automation.

### Interaction policy for app adapters

Every app adapter (Slack, Teams, OneNote, Excel, Word, Windows App, Storage
Explorer, and anything added later) follows one priority ladder, encoded in
`appwin.Prefer` (`internal/appwin/policy.go`):

1. **UIA patterns first** — Invoke, SelectionItem, Value, ExpandCollapse,
   ScrollItem, Text. These never activate a window or move the mouse.
2. **Posted Win32 input second** — `WM_KEYDOWN/UP`, `WM_CHAR`, posted mouse
   messages (`w32.PostMouseClick`, `w32.SendKeyBackground`). Still background.
3. **Foreground SendInput only when the first two fail** — and only when the
   caller explicitly opted in (`--foreground` / `foreground: true`), through the
   serialized foreground queue.

Adapters never take the foreground implicitly: when an app truly requires it,
the tool returns an error explaining the opt-in instead of switching.
Temporarily shown windows use `SW_SHOWNOACTIVATE` and are restored afterwards
along with the previous foreground window.

### Native and web variants (app link)

The same app can be reached natively (Slack Desktop, Teams desktop through UI
Automation) or on the web (Slack, Teams, Outlook, Excel, Word and Power BI in
Microsoft Edge through edgeai). They do not support the same things: for example
a Slack read is `brief` natively (UI Automation activates the Electron window for
a moment) and `background` on the web (Chrome DevTools Protocol).

`internal/applink` links the two variants of each app and records, per
capability (`read`, `open`, `search`, `act`, `send`, ...), which backend
supports it and in which input mode. It can then plan:

```powershell
goui applink                                   # the link table
goui applink -app slack                        # one app
goui applink -app slack -capability read -mode background
                                               # -> web (native needs brief)
goui applink -app slack -capability read -prefer native -fallback
                                               # -> native, then web
```

`-mode` is the maximum intrusiveness allowed (`background` < `brief` <
`foreground`), `-prefer` names a backend, `-fallback` keeps the other one as a
fallback, and `-unavailable native,web` excludes backends that are not
reachable now. `-json` and `-markdown` change the output. The MCP tool
`goui_app_link` takes the same arguments and returns the table or plan as JSON.
The planner never starts an app, Edge or a remote session; it only decides
which variant to try. The runner (`applink.Registry.Run`) falls back after an
error for read-like capabilities and stops after a mutating one unless the
caller explicitly allows it. See [docs/plan-app-link.md](docs/plan-app-link.md).

### Slack Desktop support

Slack Desktop uses Chromium UI Automation rather than exposed Win32 child
controls. Use the `goui_slack_*` MCP tools or `goui slack <subcommand>` CLI
commands for read-focused Slack workflows:

```powershell
goui slack status
goui slack channels
goui slack open --channel example-channel
goui slack read --channel example-channel
goui slack threads
goui slack open-thread --root-ts 1234567890.123456
goui slack scroll-thread --direction up --steps 3
goui slack search --query "example-service#741" --channel example-channel
goui slack open-result --index 1
goui slack clear-search
goui slack windows                    # all Slack top-level windows with hwnd/title
goui slack open-thread-window --channel C0... --root-ts 1234567890.123456
goui slack open-message-window --channel C0... --message-ts 1234567890.123456
```

Slack actions use UIA Invoke/Value/Expand/ScrollItem patterns and do not type
into the Slack composer or send messages. Sidebar/channel navigation can mark
unread items read, so agents should prefer already-read channels and restore the
workspace or Threads view afterward. `goui_slack_clear_search` also attempts
Back in history as a recovery fallback for a stuck Slack search page.

Slack navigation waits until the Slack window is no longer active or has been
idle for 10 seconds. Before a mutating UIA operation, goui captures the current
Slack view and attempts to restore it afterward, so the user's channel, thread,
search, or Threads position is preserved. Thread/message "window" operations
open the Slack permalink in the default browser rather than changing the Slack
Desktop main window.

Slack status, channel, thread, search, and navigation operations also work when
Slack is minimized. goui temporarily restores the frame with `SW_SHOWNOACTIVATE`
for UIA access, then immediately re-minimizes it and restores the previous
foreground window.

If Slack is running in the system tray (its main window hidden), goui detects
the hidden main window and restores it with `SW_SHOWNOACTIVATE` without
clicking the tray icon or stealing focus. A fully exited Slack must be started
manually; goui only finds running processes.

### Microsoft Teams support

Microsoft Teams (the WebView2-based Teams desktop app) exposes its UI through
Chromium UI Automation. Use the `goui_teams_*` MCP tools or `goui teams` CLI
commands:

```powershell
goui teams status
goui teams chats
goui teams open --chat "Example Office"
goui teams read [--chat "..."] [--limit 50]
goui teams scroll --direction up --steps 3
goui teams windows                    # all Teams windows (main, accounts, popouts)
goui teams search --query "invoice" [--tab Messages] [--search-mode auto|background|foreground]
goui teams clear-search
goui teams snapshot [-o file.json] [--max N]   # UI tree to a JSON file (for a remote session)
```

`teams search` and `teams clear-search` exist only on the CLI (and as
`goui remote teams ...`); there is no MCP tool for them. The snapshot is the
MCP tool `goui_teams_snapshot` (default file `%LOCALAPPDATA%\goui\teams-snapshot.json`).

`teams chats` lists chats, group/meeting chats, teams, channels and communities
from the left rail with unread, pinned, presence and selected state.
`teams windows` lists every Teams top-level window (main window, other
signed-in accounts, popped-out chats) with hwnd, title, class, exe, pid,
visibility, minimized and foreground state. Each hwnd is a separate target, so
parallel jobs can drive separate windows (the same applies to
`slack windows`). The order is the same best-candidate preference `Find` uses,
so it follows focus: select a window by hwnd or title, not by position.
`teams open` selects a row with the UIA SelectionItem pattern, reads the
conversation and then restores the previously open conversation. `teams read`
without `--chat` reads the open conversation. `teams scroll` moves the
virtualized message list with ScrollIntoView on the message at the viewport
edge.

Teams actions are read-focused: they never type into the compose box or send
messages. Sidebar/channel navigation can mark unread items read. Open and
scroll wait until Teams is idle and restore the previous conversation
afterwards; read-only operations work while Teams is minimized without
changing its window state.

If Teams is running in the system tray (its main window hidden), goui detects
the hidden `TeamsWebView` window and restores it with `SW_SHOWNOACTIVATE`
without clicking the tray icon or stealing focus. A fully exited Teams must be
started manually; goui only finds running processes.

### Edge windows

`goui edge windows` / `goui_edge_windows` list the local Edge browser windows
(hwnd, title, class, exe, pid, visible, minimized, foreground) best first, so
parallel tasks can target separate windows with the generic window tools. Only
visible `Chrome_WidgetWin_1` windows are listed (the undocked DevTools window is
excluded; extension popups and PWA windows are kept). Edge control through
edgeai (`goui remote edge`) is separate: it targets a profile/tab over CDP, not
an hwnd. Edge windows living in a remote session are not visible to this local
enumeration.

Native control of Edge itself (browser chrome and dialogs, no CDP):

```powershell
goui edge status
goui edge tabs
goui edge navigate --url https://example.com
goui edge activate-tab --name "Docs"
goui edge dialog
goui edge answer-dialog --field user=alice --button OK
goui edge downloads
goui edge keep-download --file release.rdp --confirm
goui edge keep-download --extension .rdp --confirm
goui edge keep-download --pattern "^approved-.*[.]rdp$" --confirm
```

`status` reads the active tab, omnibox URL, page title and any open dialog;
`tabs`/`activate-tab` work the tab strip; `navigate` drives the address bar and
verifies the change; `dialog`/`answer-dialog` read and fill modal prompts.
Credential and certificate prompts are never answered: they are returned for
the user. `downloads` lists the native Downloads flyout and `keep-download`
opens it if needed, locates the one warning-blocked file by a unique filename
substring, and requires `--confirm` before clicking **Keep**. The MCP
equivalents are `goui_edge_status`, `goui_edge_tabs`, `goui_edge_navigate`,
`goui_edge_activate_tab`, `goui_edge_answer_dialog`, `goui_edge_downloads` and
`goui_edge_keep_download` (`confirm=true`). `--extension` and `--pattern` may
be repeated. They are case-insensitive allowlists; when several selector
fields are supplied they all must match, while entries inside one list are
alternatives. The matching defaults can also come from
`GOUI_EDGE_DOWNLOAD_EXTENSIONS` and `GOUI_EDGE_DOWNLOAD_PATTERNS`
(comma/semicolon-separated, or a JSON string array); explicit parameters
override the corresponding environment list. Even with an allowlist,
`keep-download` approves only when exactly one blocked item matches.
Success is verified without screenshots: Edge must remove the **Keep** action
and the exact nonzero file must exist in `GOUI_EDGE_DOWNLOAD_DIR` (default the
standard Windows Downloads folder). Clicking stays background/stealth: UIA
Invoke first, with a posted flyout click only as a verified fallback.

Edgeai owns the CyberArk page workflow. Its MCP server exposes only
`cyberark_run`, which includes account preview, manual-auth waiting, Connect or
Request handling, and hidden `edge://downloads` automation. The lower-level
CyberArk commands remain CLI debugging surfaces but are intentionally absent
from MCP so models cannot compose a partial flow. Prefer
`goui_cyberark_connect` for the complete browser-to-mstsc connection. If
`edge://downloads` cannot keep and verify the RDP, the run stops with an error;
it does not fall back to a separate native Keep click.

### Windows App support

The Windows App (Windows 365 / Azure Virtual Desktop / remote desktop client)
is exposed through the `goui_windowsapp_*` MCP tools and `goui windowsapp` CLI
commands:

```powershell
goui windowsapp status
goui windowsapp devices
goui windowsapp open
goui windowsapp connect --device "Example Workspace"
```

`windowsapp open` starts the packaged app when it is not running (execution
alias `windows365.exe`, falling back to its `shell:AppsFolder` AUMID) and
restores its main window from the system tray without stealing the foreground.
`windowsapp devices` lists the AVD/Cloud PC/remote desktop cards with their
workspace, favorite and connectable state.

`windowsapp connect --device <name>` scrolls the device card into view, opens
its `...` menu and invokes **Connect** (falling back to the card's direct
Connect button). It waits briefly for the remote session window
(`TscShellContainerClass` / `msrdc.exe`) and reports `session_open`. If the app
presents a credential or certificate prompt, goui returns it **unanswered** as
`state: "needs_verification"` with the prompt text and buttons: the agent must
ask the user to verify, and goui never fills in or confirms such prompts.

### Remote Desktop Connection support

The classic Remote Desktop Connection client (`mstsc.exe`) is exposed through
the `goui_remotedesktop_*` MCP tools and `goui remotedesktop` CLI commands:

```powershell
goui remotedesktop status
goui remotedesktop recent
goui remotedesktop open
goui remotedesktop connect --computer desk.example.com
```

`remotedesktop open` starts `mstsc.exe` when it is not running and restores its
dialog from the tray without stealing the foreground. `remotedesktop status`
reports the Computer box text, whether **Connect** is enabled, the open
sessions and any visible prompt. `remotedesktop recent` lists the Computer box
history.

`remotedesktop connect --computer <name>` writes the name into the Computer box
with `WM_SETTEXT` (verifying it reads back), then presses **Connect** through
UI Automation, falling back to a posted `BM_CLICK`. These are all background
operations: the dialog does not need focus. It waits briefly for a new session
window (`TscShellContainerClass` owned by `mstsc.exe`) and reports
`session_open`. A credential or certificate dialog is returned **unanswered** as
`state: "needs_verification"`, exactly as with the Windows App. Only `mstsc.exe`
windows are considered, so Windows App sessions (`msrdc.exe`) are never mixed in.

The Settings tab pages are child dialogs with the same class as the Credentials
prompt. goui tells them apart by caption (the tab labels, read from UI
Automation), so a visible tab page is not reported as a prompt.

### Remote session link (helper/host)

Teams, Slack, OneNote, Storage Explorer and other UIA apps inside a Remote
Desktop session can be driven from the local PC over screen (optical codes)
and keyboard (typed base32), with encrypted, compact frames. Run
`goui helper serve` in the session and `goui remote <cmd>` locally; a hub
process reuses one session and `goui dashboard` shows performance.
`goui remote edge <command>` (and `goui remote plugin <name> ...`) drives Microsoft Edge through the edgeai
hub in the session (found, or started, by the helper). `goui remote hub -credentials` shows where the
credential variables come from (never their values) and `-reload` re-reads them (`.env`, Windows user
or machine environment) without restarting the hub. See
[docs/](docs/README.md): remote-link, protocol, input-modes, operations,
metrics-and-tuning, testing. `goui modes` (MCP `goui_input_modes`) shows which
commands of which apps need the foreground and which stay in the background.

### Azure Storage Explorer support

Microsoft Azure Storage Explorer (an Electron app) is exposed through the
`goui_storageexplorer_*` MCP tools and `goui storageexplorer` CLI commands:

```powershell
goui storageexplorer status
goui storageexplorer nodes [--limit 50]
goui storageexplorer select --node sharepoint-mirror
goui storageexplorer properties
goui storageexplorer blobs [--filter csv] [--limit 20]
goui storageexplorer open-container --node sharepoint-mirror
goui storageexplorer filter --prefix sites::finance2
goui storageexplorer sort --order desc --limit 10
goui storageexplorer break-lease --blob "path/to/file.csv"        # availability check
goui storageexplorer break-lease --blob "path/to/file.csv" --confirm  # actually break
goui storageexplorer navigate --path sharepoint-mirror/write
goui storageexplorer tree --path sharepoint-mirror [--depth 3] [--limit 500]
```

`status` reports the selected resource-tree node, the active tab, the Blob
Explorer breadcrumb path and row count, plus the Properties panel entries.
`nodes` lists the resource tree (subscriptions, storage accounts, containers)
with depth, detail, selection and offscreen state. `select` selects a node with
the UIA SelectionItem pattern, reads its Properties panel and restores the
previously selected node. `blobs` reads the active Blob Explorer grid rows
(name, kind, last modified, access tier).

`open-container` selects an account/container node and reports the tab serving
it (`tab_reused` when the app reused an existing tab), so the agent knows
whether a new tab appeared. `filter` sets the Blob Explorer prefix filter
(case-sensitive, empty clears it) by typing into the filter box; the app's
prefix search is asynchronous, so it is best-effort, while `blobs --filter`
filters the loaded rows reliably. `sort` invokes the Last Modified column
header until the grid order matches the requested direction, which brings the
newest leased file to the top.

`break-lease` right-clicks the blob row and inspects the context menu's Break
Lease item: without `--confirm` it only reports whether the action is
available (a disabled item means the blob has no active lease) and dismisses
the menu. With `--confirm` it invokes Break Lease and answers the app's
confirmation dialog. The user must have agreed to breaking the lease first.

`navigate` types a path into the Blob Explorer address bar and waits for the
breadcrumb to match. `tree` walks everything under a path (empty = current
directory) depth-first, opening directory rows, and returns each entry with
its full path, kind, last modified and access tier; the original path is
restored afterwards. `--depth` limits descent (-1 = all) and `--limit`
(default 500, `0` = all) caps the result; the same limit semantics apply to
`blobs` and `nodes`.

Assumptions in the tree/navigate implementation (not fully live-verified):

- Directory rows are opened by invoking the row element with the UIA Invoke
  pattern. The container used during development had no directory rows, so
  recursion below the current level is covered by unit tests with fixtures,
  not by a live walk.
- The address bar accepts the breadcrumb path text; suffix paths are matched
  as a suffix of the resulting breadcrumb. Only navigating to the current
  path was verified live.
- Per-row metadata is limited to the grid's default columns (name, kind, last
  modified, access tier). Size, content type or lease status would require
  changing the app's column layout, which goui does not do.
- Directory rows are assumed to use kind `directory` or `folder`; both are
  treated as directories.

Storage Explorer operations are read-focused except `break-lease --confirm`:
they never delete, upload or edit storage resources, and they use only UIA
patterns and posted Win32 messages (never the foreground queue). Selecting a
node can open a tab in the app, and node selection is restored afterwards.

### OneNote support

```powershell
goui onenote status
goui onenote open --name "Meeting Notes"
goui onenote read
goui onenote write --name "Working notes [W]" --text "Status update"
goui onenote write --name "Working notes [W]" --text "Follow-up" --append
```

If a name matches multiple pages, `onenote open` returns an `ambiguous`
response with `candidates[].id`. Re-run with `--id` to select the exact page:

```powershell
goui onenote open --name wifi
goui onenote open --id "listitem:12"
```

MCP equivalents are `goui_onenote_status`, `goui_onenote_open`,
`goui_onenote_read`, and `goui_onenote_write`. The OneNote adapter opens the
app through the `onenote:` protocol when no window is found. Writing is blocked
unless the active tab name contains `[W]`; this prevents writes to read-only or
unapproved note tabs.

Minimized OneNote windows are temporarily restored with `SW_SHOWNOACTIVATE`,
so status, navigation, read, and write operations can use UIA while the app
remains minimized and no foreground window is changed. The adapter restores the
minimized state immediately after the operation. If OneNote's main window is
hidden (for example closed to the notification area), it is restored the same
way without changing the foreground window; when no OneNote window exists at
all, the app is opened through the `onenote:` protocol.

### Excel support

```powershell
goui excel status
goui excel sheets
goui excel open --sheet "Invoices"
goui excel read --sheet "Invoices" --range A1:D20
goui excel select --cell B7
goui excel snapshot --max 200
```

MCP equivalents are `goui_excel_status`, `goui_excel_sheets`,
`goui_excel_open`, `goui_excel_read`, `goui_excel_select` and
`goui_excel_snapshot`. The adapter is read-focused: it lists the sheet tabs,
selects a sheet or a cell through UI Automation patterns, and reads the cells the
accessibility tree exposes (address, row, column, value) plus the formula bar. It
never types into or edits a workbook, and it never starts Excel: open a workbook
first. A minimized Excel window is temporarily restored with
`SW_SHOWNOACTIVATE` and put back, so reads do not change the foreground window.

Excel on the web is the other variant of the same app in the link table
(`goui applink -app excel`): Edge through edgeai can read the page and act on it
over the Chrome DevTools Protocol, while desktop Excel exposes the structured
grid through UI Automation.

### Word support

```powershell
goui word status
goui word read
goui word read --max 50000
goui word snapshot --max 200
```

MCP equivalents are `goui_word_status`, `goui_word_read` and
`goui_word_snapshot`. The adapter is read-focused: it reports the open document
and the status bar's word count, and reads the document text through the
TextPattern Word exposes on its document element (returned as text, paragraphs,
words and characters). It never types into or edits a document, and it never
starts Word: open a document first. A minimized Word window is temporarily
restored with `SW_SHOWNOACTIVATE` and put back, so reads do not change the
foreground window.

Word on the web is the other variant of the same app in the link table
(`goui applink -app word`): Edge through edgeai can read the page and act on it
over the Chrome DevTools Protocol.

## Build

```powershell
.\build.ps1                 # portable Go downloaded into .tools\ on first run
.\build.ps1 -SystemGo       # use a Go (1.22+) already on PATH
.\build.ps1 -SkipTests      # build without running go test (vet still runs)
.\build.ps1 -SkipVet -SkipTests  # fastest local build
```

The script runs `go vet -unsafeptr=false ./...` (only vet's unsafeptr check is
off: the COM/UIA layer converts uintptr to pointers on purpose), `go test ./...`
and `go build` with `CGO_ENABLED=0`, loads a `.env` from the repo root first (so
tests see `GOUI_*` settings), and stamps the git commit into the exe (shown by
`goui version`). `-Out <path>` changes the output and `-GoVersion` picks the
portable Go (default `latest`). The module needs Go 1.22+.

Output: `bin\goui.exe`. `.tools\` and `bin\` are gitignored. To reuse an
existing portable toolchain, put it at `.tools\` in the repo root (or make a
junction to it); `scripts\Use-PortableGo.ps1` is also usable standalone:

```powershell
. .\scripts\Use-PortableGo.ps1
go test ./...
```

### VS Code

`.vscode\settings.json` points the Go extension (`go.goroot` / `go.gopath`) and
the integrated terminal at the portable toolchain in `.tools\`, so no Go
installation is needed on the machine. Run `.\build.ps1` or
`.\scripts\Use-PortableGo.ps1` once to populate `.tools\` (or make a junction to
an existing one), then open the folder and install the recommended Go
extension. `.vscode\extensions.json` recommends it.

## First-time setup

### Quick start (copy-paste)

`goui` is not on `PATH`: run it as `.\bin\goui.exe` from the repo root, or add
`bin\` to `PATH`. Everything below is PowerShell.

**1. On this PC (the host)** - local window automation needs only the build:

```powershell
.\build.ps1                         # builds bin\goui.exe (downloads a portable Go once)
.\bin\goui.exe help                 # lists every command
.\bin\goui.exe windows              # checks it works: lists your windows as JSON
```

**2. Remote use only** - copy `goui.exe` into a folder on the remote machine (inside
the RDP session, clipboard redirection on) and make the link key there:

```powershell
.\goui.exe remote keygen             # on the remote: sets the key and copies it
.\bin\goui.exe remote keyimport     # on this PC, right after: takes it from the clipboard
```

The key is never shown: `keygen` stores it in your Windows user environment
(`GOUI_LINK_KEY`), `keyimport` does the same here and clears the clipboard. Both print
a fingerprint, which must match. Settings other than the key go in `.env`
(`Copy-Item .env.example bin\.env`). Details and rotation:
[docs/operations.md](docs/operations.md#the-link-key).

**3. On the remote machine** start the helper:

```powershell
.\goui.exe helper serve -shell az,sql    # leave it running; add -disk <path> for big results
```

Copy `goui.exe` by hand only this first time: start the helper with
`-disk <path> -disk-update` and later builds reach it from this PC with
`goui remote update` (step 7 below).

**4. Back on this PC** - check the link (the first command starts the hub by itself):

```powershell
.\bin\goui.exe remote ping
```

Keep the RDP window visible and not minimized while a remote command runs: the host
types into it, and pressing **Insert five times** stops the host or helper at once.

**5. Use it from an AI client (MCP)** - the repo's `.mcp.json` already registers the
server (`scripts\Start-GouiMCP.cmd` runs `bin\goui.exe mcp`). Build first, open the
repo folder in Claude Code (or reload MCP), and the `goui_*` tools appear. After you
rebuild, restart the MCP server and the hub (`goui.exe` processes started from `bin\`),
because a running process keeps the old binary, then update the helper in the session
with `goui remote update` (MCP `goui_remote_update`).

### The steps in detail

1. **Get `goui.exe`** - build it (`.\build.ps1`, see above) or copy it from another machine.
2. **Make the link key**: `goui remote keygen` on one machine, then `goui remote keyimport`
   on the other while the key is still on the clipboard. Running them again rotates the key.
3. **Configure** - copy `.env.example` to `.env` next to `goui.exe` and fill in
   what you use (`GOUI_SQL_<ALIAS>_*`, `GOUI_DISK` on the remote / `GOUI_DISK_DIR` on this
   PC, `GOUI_SHELL`). The same names also work in the Windows user environment; the `.env` next to
   the exe is read at startup.
4. **On the remote machine** (inside the RDP session) start the helper:
   `goui.exe helper serve -shell az,sql`
   Add `-disk \\tsclient\G\goui-disk` for big results over the redirected drive (docs\disk.md).
5. **On this PC** check it: `goui remote ping` (the first command starts the hub by itself). For
   the disk path, also run `goui disk collect -disk-dir G:\goui-disk` (or give the hub
   `-disk-dir`).
6. **Optional**: `goui dashboard` (http://localhost:8787) shows the link and disk performance,
   `goui help` lists every command, and the guides are in `docs\` (shell.md, disk.md, ...).
7. **Keep the helper up to date** - the helper should run the same goui build as this PC.
   `goui remote update -check` compares the two; `goui remote update` sends this `goui.exe`
   over the redirected drive, swaps it in (the old exe stays as `.old`), restarts the helper
   and waits until it answers on the new build. The helper needs `-disk <path> -disk-update`
   and this PC `GOUI_DISK_DIR`. A remote command whose helper runs another build says so.
   From an AI client the same is the `goui_remote_update` tool. See docs\operations.md.

## CLI

Run `goui help` for the full list. Output is JSON; all window/control options are
flags (double-dash and single-dash forms both work).

### Window discovery and inspection (background)

```powershell
goui windows [-a]                      # visible titled top-level windows (-a: all)
goui find --title notepad --exe notepad.exe
goui info --hwnd 0x1234
goui controls --hwnd 0x1234 --control-type edit
goui controls --title Notepad --control-text Save
goui tree --title Notepad
goui wait --title Notepad --timeout 30s
```

Window targets: `-w/--window <target>` where target is `0x1234` / `1234`,
`title=...`, `exact-title=...`, `class=...`, `exe=...`, `pid=...`, or plain
title text. Structured flags: `--hwnd`, `--title`, `--exact-title`, `--class`,
`--exe`, `--pid`, `--hidden`.

Control selectors (for actions): `--control <hwnd>`, `--control-text`,
`--control-exact-text`, `--control-class`, `--control-type`
(`button`, `edit`, `combobox`, `listbox`, `list`, `tree`, `text`, ...),
`--control-id`, `--control-hidden`. Text matching is case-insensitive,
supports `*`/`?`, and ignores button accelerators (`&`).

### Background actions (do not take focus)

```powershell
goui click --hwnd 0x1234 --control-text "Save"     # BM_CLICK on standard buttons
goui click --hwnd 0x1234 --x 500 --y 300           # posted mouse messages
goui click --hwnd 0x1234 --control 0x5678 --button right
goui settext --hwnd 0x1234 --control 0x5678 --text "hello"
goui type --hwnd 0x1234 --control 0x5678 --text "hello" [--append] [--submit]
goui type --hwnd 0x1234 --text "hello"             # single visible edit control
goui key --hwnd 0x1234 --control 0x5678 --chord "Control+A"
goui scroll --hwnd 0x1234 --delta -3
goui screenshot --hwnd 0x1234 -o window.png        # PrintWindow
goui screenshot --rect 0,0,800,600 -o screen.png   # screen capture
goui state --hwnd 0x1234 --action hide|show|maximize|minimize|restore|close
goui move --hwnd 0x1234 --x 100 --y 100 --width 800 --height 600
```

How background control works:

- **Click:** standard `Button` left clicks use `BM_CLICK` (buttons, checkboxes,
  radio buttons toggle/fire without focus). Other targets get posted
  `WM_MOUSEMOVE` / `WM_LBUTTONDOWN|UP` (right/middle likewise), with coordinates
  converted to the target window's client space.
- **Type / set text:** `WM_SETTEXT` with optional append. With only a window
  and no control selector, `type` uses the window's single visible enabled edit
  control; if there are zero or several edits it returns an error asking for a
  control selector instead of falling back to the foreground.
- **Key:** posts `WM_KEYDOWN`/`WM_KEYUP` (chord modifiers pressed/released in
  order) to the selected control or window. Chord examples: `Enter`, `Escape`,
  `Tab`, `Control+A`, `Shift+Tab`, `Alt+F4`, `Ctrl++`. A window is required.
- **Scroll:** posts `WM_MOUSEWHEEL` (`--delta` in notches, default `-3`).
- **Screenshots:** window capture uses `PrintWindow(PW_RENDERFULLCONTENT)` with
  a BitBlt fallback; screen capture uses a DIB section. PNG is encoded with
  stdlib `image/png`.

Background calls with no target window (e.g. `type/--text` or `key` without
`-w`, `scroll` without `-w`) return an error; they never silently take focus.

### Strict mode (`GOUI_STRICT`, `-strict`)

When `GOUI_STRICT` is set (or `-strict` is passed to `goui remote` /
`goui remote hub`), goui never presses Enter unless the target was just
verified in the foreground. For remote typing that means the billboard code
must have been seen right before the final Enter; for local foreground typing
the target window must still own the foreground. When the check fails, Enter is
not sent and the text that may have gone to another app (Word, Excel, VS Code,
...) is undone there with Ctrl+Z. `.env` can set it like any other `GOUI_*`
variable.

### Foreground actions (opt-in, serialized)

```powershell
goui activate --hwnd 0x1234
goui click --hwnd 0x1234 --x 500 --y 300 --foreground
goui type --hwnd 0x1234 --control 0x5678 --text "hello" --foreground
goui key --hwnd 0x1234 --chord "Control+S" --foreground
goui scroll --hwnd 0x1234 --delta -3 --foreground
```

These activate the target window via `SetForegroundWindow`/thread-attach/
`SwitchToThisWindow`/Alt-tap/synthetic title-bar-click fallbacks, then use
`SendInput` (Unicode key events for text) through a single FIFO queue. Each job
waits until its window is actually foreground; 3 s activation timeout. They
appear in `goui queue` only within the process running them.

### Pin (always in foreground)

```powershell
goui pin --hwnd 0x1234 [--seconds N]   # defaults to 300 seconds; 0 waits for Ctrl+C
```

Pinning makes the window topmost and a 75 ms watchdog re-activates it whenever
another window/process steals focus (windows/dialogs of the same process are
allowed in front while pinned). While pinned, foreground jobs targeting a
different process are refused; background actions still run. Unpin restores the
previous topmost state. Pins automatically expire after five minutes unless a
different duration is explicitly requested. Pin and queue state live in the process running them —
the MCP server is the intended long-lived home; standalone CLI `pin` blocks and
`unpin` only affects that process.

### Cleaning stale data

```powershell
goui clean                  # dry run: list stale goui/edgeai files
goui clean --older-than 100h
goui clean --what edgeai --apply
goui clean --json
```

`clean` only considers a fixed allowlist under goui's and edgeai's data folders
(`%USERPROFILE%\goui`, `%LOCALAPPDATA%\goui`, `%USERPROFILE%\.edgeai`,
`%LOCALAPPDATA%\edgeai`): hub and orchestrator logs, edgeai cache and expired
leases, old saved snapshots, disk results and metrics, and edgeai session
files. Profiles and sign-ins, configuration (`orchestrator.json`,
`profiles.json`, `com.edgeai.host.json`), `.env`, locks, sockets and the audit
log are never deleted no matter how old they are. Nothing is deleted without
`--apply`, symlinks/junctions are never followed, and a file in use is reported
instead of being forced.

### Other commands

`goui help` is the full list; the ones not described above:

```powershell
goui plugins [-name n] [-json] [-check]   # tools the helper can drive in the remote session (docs/plugins.md)
goui modes [-app name] [-json|-markdown]  # which commands need the foreground (docs/input-modes.md)
goui applink [-app name] [-capability c]  # native vs web variants of an app
goui dashboard [-addr localhost:8787] [-dir d] [-token t]   # the web portal (docs/portal.md)
goui disk collect|ls|get|drop|bench       # the bulk data path over the redirected drive (docs/disk.md)
goui helper serve ...                     # inside the remote session (docs/operations.md)
goui remote <sub> ...                     # from this PC: keygen, keyimport, ping, apps, snapshot, act, teams, edge, plugin,
                                          # az, ps, cmd, ctx, adf, sql, recipe, job, disk, update, hub, paste, restart
goui version                              # version, commit, platform, Go version
```

## MCP server

`goui mcp` speaks MCP (JSON-RPC 2.0, newline-delimited) on stdin/stdout; logs
and errors go to stderr, stdout is protocol-only.

### OpenCode (configured in this repo)

This repo ships `.opencode/opencode.json`, which registers a project-local
`goui` MCP server. Restart or reload OpenCode in the repo and the tools appear
as `goui_*` (in Code Mode: `tools.goui.*`). The launcher
`scripts\Start-GouiMCP.cmd` resolves `bin\goui.exe` relative to the repo and
starts `goui mcp` over stdio (it uses `cmd.exe`, so it works even where
`powershell.exe` is broken; `scripts\Start-GouiMCP.ps1` is the PowerShell
equivalent):

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "servers": {
      "goui": {
        "type": "local",
        "command": [
          "cmd.exe", "/d", "/s", "/c", "scripts\\Start-GouiMCP.cmd"
        ],
        "cwd": ".",
        "protocol": "legacy"
      }
    }
  }
}
```

Build first (`.\build.ps1`); the launcher exits with a clear stderr message if
`bin\goui.exe` is missing. `protocol: "legacy"` skips OpenCode's probe for the
newer 2026-07-28 revision, which goui does not implement. The pin and
foreground queue belong to that server process, so one OpenCode connection
holds the pin for its lifetime.

Example config for other MCP clients:

```json
{
  "mcpServers": {
    "goui": {
      "command": "Y:\\Documents\\clone\\goui\\bin\\goui.exe",
      "args": ["mcp"]
    }
  }
}
```

The repository ships `.mcp.json` in the same `mcpServers` format for clients
that read it (Claude Code and others): it launches
`scripts\Start-GouiMCP.cmd` through `cmd.exe`, which resolves `bin\goui.exe`
relative to the repository and keeps the protocol on stdio without needing
PowerShell. Build first with `.\build.ps1`.

Tools (prefixed `goui_`, except the Radar tools, which are prefixed `radar_`):

| Tool | Purpose |
| --- | --- |
| `goui_windows` | List top-level windows (Z order, metadata) |
| `goui_find_window` | Find windows by `window`/`hwnd`/`title`/`class`/`exe`/`pid` |
| `goui_window_info` | Details of one window |
| `goui_controls` | List/filter child controls (`control_type`, `control_text`, ...) |
| `goui_screenshot` | PNG image content of a window or screen rect (+ optional `save_path`) |
| `goui_click` | Background click (control, window or x/y); `foreground:true` opts in |
| `goui_type` | Background WM_SETTEXT (control or single edit) with append/submit; `foreground:true` types via SendInput |
| `goui_set_text` | Explicit background WM_SETTEXT on a control |
| `goui_key` | Background posted key chord; `foreground:true` sends via the queue |
| `goui_scroll` | Background WM_MOUSEWHEEL; `foreground:true` wheel via queue |
| `goui_activate` | Bring a window to the foreground via the queue |
| `goui_window_state` | show/hide/maximize/minimize/restore/activate/close |
| `goui_move_window` | Move/resize |
| `goui_wait_window` | Wait for a matching window to appear (default 30 s) |
| `goui_pin` / `goui_unpin` | Always-foreground pin; expires after five minutes by default |
| `goui_status` | Foreground queue status, current pin, current foreground window |
| `goui_queue_submit` | Submit any goui tool call as a scheduled job (foreground lane or parallel background lane) |
| `goui_queue_status` | Scheduler overview, or one job's state and result |
| `goui_queue_input` | Send input lines to a running batch job |
| `goui_queue_cancel` | Cancel a queued or running job |
| `goui_slack_status` | Current Slack view/workspace/channel/thread/search state |
| `goui_slack_channels` | Slack sidebar channels, DMs, links and unread state |
| `goui_slack_open_channel` / `goui_slack_read_channel` | Navigate to or read a Slack channel |
| `goui_slack_threads` | Slack Threads view activity |
| `goui_slack_open_thread` / `goui_slack_read_thread` | Open or read the Slack thread pane |
| `goui_slack_scroll_thread` | Scroll a thread with UIA ScrollIntoView |
| `goui_slack_search` | Set Slack search query and return structured results |
| `goui_slack_open_search_result` | Invoke a search result |
| `goui_slack_clear_search` | Clear search and recover to workspace via history fallback |
| `goui_slack_open_thread_window` | Open a Slack thread permalink in a browser window |
| `goui_slack_open_message_window` | Open an individual Slack message permalink in a browser window |
| `goui_teams_status` | Current Teams view/conversation/search/compose state |
| `goui_teams_windows` | Teams top-level windows (main, accounts, popouts) for parallel targets |
| `goui_slack_windows` | Slack top-level windows for parallel targets |
| `goui_edge_windows` | Edge browser windows as separate parallel targets |
| `goui_teams_chats` | Teams left-rail chats, teams, channels, communities and state |
| `goui_teams_open_chat` / `goui_teams_read_chat` | Navigate to or read a Teams conversation |
| `goui_teams_scroll_messages` | Scroll the Teams message list with UIA ScrollIntoView |
| `goui_windowsapp_status` | Windows App page, devices, verification prompt state |
| `goui_windowsapp_devices` | Windows App device/resource cards |
| `goui_windowsapp_open` | Start or restore the Windows App |
| `goui_windowsapp_connect` | Connect to a device by name (prompts returned unanswered) |
| `goui_remotedesktop_status` | Remote Desktop Connection Computer box, Connect state, sessions, prompt state |
| `goui_remotedesktop_recent` | Computer box history |
| `goui_remotedesktop_open` | Start or restore Remote Desktop Connection |
| `goui_remotedesktop_connect` | Connect to a computer name or IP (prompts returned unanswered) |
| `goui_storageexplorer_status` | Storage Explorer selection, tab, blob path and properties |
| `goui_storageexplorer_nodes` | Storage Explorer resource tree |
| `goui_storageexplorer_select_node` | Select a node, read properties, restore selection |
| `goui_storageexplorer_properties` | Properties panel of the current selection |
| `goui_storageexplorer_blobs` | Blob Explorer grid rows with optional filter |
| `goui_storageexplorer_open_container` | Open/reuse a container tab, report tab and path |
| `goui_storageexplorer_filter_blobs` | Set the Blob Explorer prefix filter |
| `goui_storageexplorer_sort_blobs` | Sort by Last Modified (desc default) |
| `goui_storageexplorer_break_lease` | Check or (with confirm) break a blob lease |
| `goui_storageexplorer_navigate` | Type a path into the Blob Explorer address bar |
| `goui_storageexplorer_tree` | Recursive folder/file listing with metadata |
| `goui_teams_snapshot` | Write the Teams UI Automation tree to a JSON file and return only a summary (for a remote session; the file can hold chat text) |
| `goui_edge_status` / `goui_edge_tabs` / `goui_edge_navigate` / `goui_edge_activate_tab` / `goui_edge_answer_dialog` / `goui_edge_downloads` / `goui_edge_keep_download` | Native Edge (UI Automation): tabs, browser chrome, modal prompts and confirmed download-warning overrides |
| `goui_onenote_status` / `goui_onenote_open` / `goui_onenote_read` / `goui_onenote_write` | OneNote pages (writes only on tabs whose name contains `[W]`) |
| `goui_excel_status` / `goui_excel_sheets` / `goui_excel_open` / `goui_excel_read` / `goui_excel_select` / `goui_excel_snapshot` | Excel sheets and cells (read-focused) |
| `goui_word_status` / `goui_word_read` / `goui_word_snapshot` | Word document text (read-focused) |
| `goui_input_modes` | Which commands of which apps stay in the background, need a brief activation or the foreground |
| `goui_app_link` | Native/web variants per app: capability table, or an ordered backend plan for a capability |
| `goui_remote_update` | Check (`check`) or install (`install`) the goui helper in the remote session so it runs this build; see docs/operations.md |
| `goui_remote_adf` / `goui_remote_dbx` / `goui_remote_blob` | Read-only recipes through the helper: Azure Data Factory, Databricks, blob metadata |
| `goui_remote_az` / `goui_remote_sql` | One read-only Azure CLI command / SQL SELECT through the helper |
| `goui_remote_ps` / `goui_remote_cmd` | High risk: a PowerShell script / a cmd.exe line, only when the helper was started with `-shell ps` / `-shell cmd` |
| `goui_remote_job` / `goui_remote_ctx` | The helper's background jobs; its saved context (subscription, factory, SQL alias, ...) |
| `goui_remote_disk` / `goui_disk_received` | Move a big result over the redirected drive and list what this PC received (docs/disk.md) |
| `goui_remote_edge` | One edgeai command in the remote session through the helper (plugins.md) |
| `radar_find` / `radar_lineage` / `radar_eta` / `radar_impact` | Radar map (read from `GOUI_RADAR_DIR`): search, upstream/downstream walk, expected finish, what a node affects |
| `radar_why` | Live root-cause walk of one ADF run through the helper (needs `-shell az`) |
| `radar_today` / `radar_brief` / `radar_alerts` | Radar incidents of a day, the morning brief (not posted anywhere) and the alerts raised |
| `radar_ack` / `radar_note` / `radar_resolve` / `radar_propose` | Write to the Radar folder (refused while the Radar hub holds it): acknowledge, note, resolve an incident; file a proposed map edge or classifier rule for review |

Screenshots return a text metadata block plus a base64 `image/png` content
block. `goui_pin` expires after five minutes by default (configurable with
`timeout_ms`; `0` means until `goui_unpin`); foreground actions on other
processes are rejected while it remains active.

### Job queue

`goui_queue_submit` runs any other goui tool as a job (see
`docs/JOB_QUEUE_PLAN.md`). There are two lanes. The foreground lane runs one job at
a time, alone: it waits for all running jobs to finish and blocks new starts.
The background lane runs up to 2 jobs at once, but never at the same time as an
incompatible job: each job holds resource locks, shared readers may overlap and
exclusive holders run alone.

Without `mode` and `resources`, both come from the tool
([internal/mcp/lanes.go](internal/mcp/lanes.go)):

- Foreground lane: real input (`foreground: true`), activation (`goui_activate`,
  `goui_pin`, `goui_window_state` activate), the commands `goui_input_modes`
  calls brief (Slack reads, Edge navigation, ...), and remote tools when
  `GOUI_REMOTE_INPUT` is `foreground` or `auto` (the default, background,
  keeps them in the background lane).
- Locks: `window:<hwnd>` when the arguments name a window, else the tool's app
  (`app:slack`, `app:teams`, ...). A remote tool holds its target alone
  (`remote:sql`, `remote:edge/<profile>`) and shares `session:remote` with the
  other remote tools; `goui_remotedesktop_open` and `_connect`, and
  `goui_remote_update`, hold the session alone. Reads that touch nothing
  (`goui_windows`, `goui_screenshot` of the screen) lock nothing; anything else
  without a window falls back to `app:goui`.

`mode` and `resources` given by the caller win. `goui_queue_status`
reads the scheduler or one job's state/result and `goui_queue_cancel` stops a
queued or running job.

```json
{"name":"goui_queue_submit","arguments":{"tool":"goui_slack_search","arguments":{"query":"invoices"},"resources":["window:0x1234"]}}
```

With `batch_argument`, the job is input-safe: each `goui_queue_input` line re-runs
the tool with that argument replaced by the line, and a `batch_end` line
(default `END`) finishes the batch. The end-marker line is consumed, not passed
to the tool (a batch without it runs until cancelled). Per-line errors are
recorded in the results but do not fail the job (`failed` counts both tool
errors and invalid lines), and the retained results are a bounded prefix
(100 entries / about 1 MiB) with `processed`, `failed` and `truncated`
counters. Batching over a window-targeting argument (`hwnd`, `control_hwnd`,
`window`) requires explicit `resources`, since each line can touch a different
window; app-specific targets such as `chat` or `node` inherit the base
arguments' locks, so pass explicit `resources` when those lines may touch
different windows too:

```json
{"name":"goui_queue_submit","arguments":{"tool":"goui_teams_read_chat","batch_argument":"chat"}}
{"name":"goui_queue_input","arguments":{"job_id":3,"input":"Project Alpha"}}
{"name":"goui_queue_input","arguments":{"job_id":3,"input":"END"}}
```

With `stream: true` the tool runs once and the input lines go to its stdin
instead of being substituted into an argument (mutually exclusive with
`batch_argument`). `goui_remote_ps` supports it: the PowerShell script reads
the lines with `[Console]::In.ReadLine()`. Sending `eof: true` with
`goui_queue_input` closes the stream so the script sees end-of-input (give
either `input` or `eof`, not both).

## Layout

- `cmd/goui/` — public executable entry point and CLI dispatch.
- `internal/automation/` — high-level engine, window/control models, query
  matching, background/foreground actions, queue, pinning, and screenshots.
- `internal/mcp/` — newline-delimited JSON-RPC/MCP server, tool schemas, argument
  validation, target resolution, and result encoding.
- `internal/w32/` — raw Win32 syscall declarations and wrappers for windows,
  controls, messages, input, activation, and capture.
- `internal/uia/` — raw COM UI Automation client used by Slack and other future
  app-specific adapters.
- `internal/slack/` — Slack window discovery, UIA actions, snapshot parsers, and
  structured sidebar/channel/thread/search types exposed by `goui slack` and
  `goui_slack_*`.
- `internal/appwin/` — shared main-window discovery for app adapters: process,
  class and title matching, multi-window listing, plus system-tray (hidden
  window) restore that never changes the foreground window.
- `internal/edge/` — Edge browser window discovery (`appwin.List`) so parallel tasks can target separate windows.
- `internal/jobs/` — two-lane job scheduler: exclusive foreground lane,
  parallel background lane with per-resource compatibility, input mailboxes,
  cancellation and status.
- `internal/applink/` — links the native and web variant of each app, records
  per-capability input modes, and plans/executes backend fallback
  (`goui applink`, MCP `goui_app_link`).
- `internal/teams/` — Microsoft Teams window discovery, UIA actions, snapshot
  parsers, and structured rail/conversation types exposed by `goui teams` and
  `goui_teams_*`; `probe_test.go` dumps the live UIA tree for adapter
  development when enabled.
- `internal/windowsapp/` — Windows App (Windows 365/AVD) launch, device card
  parsing, menu-driven connect and verification-prompt surfacing exposed by
  `goui windowsapp` and `goui_windowsapp_*`.
- `internal/remotedesktop/` — classic Remote Desktop Connection (`mstsc.exe`)
  Computer-box connect, history, session listing and prompt surfacing exposed
  by `goui remotedesktop` and `goui_remotedesktop_*`.
- `internal/storageexplorer/` — Azure Storage Explorer resource-tree, blob grid
  and property-panel parsers plus UIA selection exposed by
  `goui storageexplorer` and `goui_storageexplorer_*`.
- `internal/rdpbridge/` — remote link: GVC billboard, typing, frames, burst link, codecs,
  helper/host sessions, metrics. `internal/jsonb/` — lossless compact binary JSON for
  results. `internal/appsnap/` — generic app snapshot/act. `internal/visualcode/` — GVC code.
- `internal/onenote/`, `internal/excel/`, `internal/word/` — OneNote, Excel and Word
  UIA adapters behind `goui onenote|excel|word` and the matching MCP tools.
- `internal/shellx/`, `internal/shellreq/` — the helper's shell families (Azure CLI,
  SQL, PowerShell, cmd, the ADF/Databricks/blob recipes) and their request types
  (docs/shell.md). `internal/disktalk/` — the bulk data path over the redirected
  drive (docs/disk.md).
- `internal/plugin/` — plugin manifests and the helper-side plugin runner
  (docs/plugins.md); `internal/inputmode/` — the table behind `goui modes`.
- `internal/portal/`, `internal/jobstore/`, `internal/audit/`, `internal/filelock/` —
  the web portal (`goui dashboard`), the on-disk job store and the audit log it
  reads, and the lock they share (docs/portal.md).
- `internal/radar/`, `internal/notify/` — Radar (map, incidents, hub API, desktop
  toasts); see docs/plan-radar.md and docs/radar-notes.md.
- `internal/dotenv/`, `internal/envx/` — `.env` loading next to `goui.exe` and
  environment lookup for long-lived processes (docs/operations.md).
- `docs/` — project documentation (remote link, protocol, operations, metrics, testing).
- `scripts/` — portable-Go setup and the project-local MCP launcher.
- `.opencode/opencode.json` — project-local OpenCode MCP registration.
- `bin/` — generated executable output; gitignored and rebuilt by `build.ps1`.
- `.tools/` — downloaded portable Go toolchain; gitignored.

## Test map

- `internal/automation/query_test.go` — window/control glob matching and target parsing.
- `internal/automation/background_windows_test.go` — off-screen hidden-window
  integration test for background clicks, text, keys, scroll, move/show/hide,
  and foreground-queue isolation.
- `internal/automation/` unit tests cover parser/query behavior and low-level
  automation where no visible UI is required.
- `internal/w32/input_test.go` — chord parsing and input struct layout.
- `internal/mcp/server_test.go` — initialize/ping/tools protocol and result encoding.
- `internal/appwin/appwin_test.go` — candidate scoring for main-window
  selection (visible vs tray-hidden vs helper windows).
- `internal/teams/parse_test.go` — Teams rail/conversation/quote/reaction parser
  fixtures. `internal/teams/probe_test.go` and `live_test.go` are opt-in probes
  (`GOUITEAMS_PROBE=1` / `GOUITEAMS_LIVE=1`) against a running Teams window.
- `internal/windowsapp/parse_test.go` — Windows App device/menu/prompt parser
  fixtures; `live_test.go` and `probe_test.go` are opt-in read-only checks
  (`GOUIWINAPP_LIVE=1` / `GOUIWINAPP_PROBE=1`) against a running Windows App.
- `internal/remotedesktop/parse_test.go` — Remote Desktop host/title, caption,
  computer-name and prompt-text helper fixtures (no Windows needed);
  `live_test.go` and `probe_test.go` are opt-in read-only checks
  (`GOUIRDP_LIVE=1` / `GOUIRDP_PROBE=1`) against a running mstsc window. Neither
  presses Connect.
- `internal/storageexplorer/parse_test.go` — Storage Explorer tree depth, blob
  grid and breadcrumb fixtures; `live_test.go`/`probe_test.go` are opt-in
  read-only checks (`GOUIASE_LIVE=1` / `GOUIASE_PROBE=1`).
- `internal/uia/` has no live probe suite; live Slack behavior should be verified
  with the CLI/MCP tools and unit-tested with pure parser fixtures.

## Tests

```powershell
go test ./...
```

Includes Win32 unit tests and a hidden-window integration test
(`internal/automation/background_windows_test.go`) that creates an off-screen
test window in its own message-loop thread and verifies background button/
checkbox clicks, WM_SETTEXT/append, posted keys, coordinate mouse clicks,
wheel scroll, move/hide and that no foreground queue job is ever enqueued.
It never shows a window or takes focus.
