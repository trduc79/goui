# Foreground and background: which commands need what

Some commands leave the window you are working in alone; others bring the app to
the front and send real keyboard or mouse input, so nothing else can use the
keyboard or mouse while they run. This page lists it for every supported app. The
same table is available from the tool itself:

```
goui modes            # everything
goui modes -app teams # one app
goui modes -json
```
and from MCP as `goui_input_modes` (optional `app`). To choose between the
native and the web variant of the same app by mode, use `goui applink`
(MCP `goui_app_link`), described in [plan-app-link.md](plan-app-link.md).

Modes:
- **background**: the app never comes to the front and takes no keyboard focus.
- **brief**: UI Automation calls on a Chromium window make it activate for a moment;
  goui puts the previous window back (a flash of a few hundred milliseconds).
- **foreground**: the app is brought to the front and real input is sent.

"Known by" is **measured** when the foreground window was sampled every 10 ms while
the command ran on a live app with another window in front (see
`TestLiveForegroundSurveyTeams` and `TestLiveForegroundSurveyApps`, enabled with
`GOUI_LIVE_FOREGROUND=1`), or **code** when it was read from the implementation
and not measured.

| App | Commands | Mode | How | Known by |
|---|---|---|---|---|
| teams | status, chats, read, scroll, snapshot, windows | **background** | UI Automation reads and scroll-into-view; no input is sent | measured |
| teams | open | **brief** | UI Automation selection of a chat row activates Teams for about 0.4 s; the previous window is put back at once and the previous chat afterwards | measured |
| teams | teams, channels, read-team, find-team | **background** | posted input to the Teams WebView and UI Automation reads; `-team-input-mode background` is the strict default, `auto` permits foreground fallback after a background click fails, and `foreground` forces real input | code |
| teams | search, clear-search | **background** | default -search-mode auto: a posted click focuses the search box (verified through UI Automation before anything is typed), the query is posted as characters and Enter as a key; the results tab and Clear query/Back are posted clicks. Falls back to the foreground way only in auto mode when this fails; -search-mode background never falls back, -search-mode foreground forces real keystrokes (Ctrl+E, text, Enter), which need Teams in front | measured |
| teams | write-team, email-team, create-team | **background** | previews are inert; the caller must pass confirmation to mutate. Strict background is the default; foreground navigation is available only with explicit `-team-input-mode auto` or `foreground` | code |
| slack | status, threads, clear-search, windows | **background** | UI Automation reads | measured |
| slack | channels | **brief** | expands sidebar sections through UI Automation; Slack activates for about a tenth of a second and the previous window is put back | measured |
| slack | open, read, open-thread, read-thread, scroll-thread, search, open-result, open-*-window | **brief** | UI Automation Invoke/Select/SetValue on an Electron window | code |
| onenote | status, read | **background** | UI Automation reads | measured |
| onenote | open, write | **background** | UI Automation selection and SetValue; write needs confirmation by the caller | code |
| excel (native) | status, sheets, read, snapshot | **background** | UI Automation reads; Excel may be minimized and is restored without activation | code |
| excel (native) | open sheet, select cell | **brief** | UI Automation SelectionItem on a tab or cell activates Excel for a few tens of milliseconds; the previous window is put back | measured |
| excel (web, edge plugin) | read, act | **background** | Chrome DevTools Protocol over loopback: no desktop focus or input is used | code |
| excel (web, edge plugin) | open | **brief** | brings the Excel tab to the front inside Edge | code |
| word (native) | status, read, snapshot | **background** | UI Automation TextPattern reads; Word may be minimized and is restored without activation | code |
| word (web, edge plugin) | read, act | **background** | Chrome DevTools Protocol over loopback: no desktop focus or input is used | code |
| word (web, edge plugin) | open | **brief** | brings the Word tab to the front inside Edge | code |
| storageexplorer | status, nodes, properties, blobs, select, open-container | **background** | UI Automation | code |
| storageexplorer | navigate, tree, filter, sort, break-lease | **background** | posted mouse clicks, characters and keys to the window | code |
| windowsapp | status, devices | **background** | UI Automation reads | code |
| windowsapp | open, connect | **brief** | UI Automation Invoke on buttons and menu items | code |
| edge | windows | **background** | enumerates top-level windows; never restores or activates | code |
| edge | status, tabs, dialog, downloads | **background** | UI Automation reads | code |
| edge | navigate, activate-tab, answer-dialog, keep-download | **brief** | UI Automation patterns and posted input to the Edge window; CyberArk page flow belongs to edgeai, while Keep remains the native fallback | code |
| remotedesktop | status, recent, open, connect | **background** | Win32 messages (CB_*, WM_SETTEXT, BM_CLICK); the window is restored without activation | code |
| act (any app, goui remote act) | invoke, select, toggle, expand, setvalue | **brief** | UI Automation patterns; Chromium apps may activate briefly | code |
| act (any app, goui remote act) | click, type, text, key without a modifier | **background** | posted to the app's web view (Chromium widget) when it has one: Teams, Slack, Storage Explorer and other Electron/WebView2 apps. The result reports mode=background | measured |
| act (any app, goui remote act) | click, type, text, key without a modifier, in an app with no web view | **foreground** | the window is brought to the front and real input is sent | code |
| act (any app, goui remote act) | key with a modifier (Ctrl+2, Alt+F4) | **foreground** | modifier state is read from the real keyboard, so it cannot be posted | code |
| act (any app, goui remote act) | any of the above with -foreground | **foreground** | forces the old behaviour: bring to front, real input | code |
| goui CLI / MCP (windows and controls) | click, type, key, scroll, settext | **background** | posted messages (WM_*) to the window or control; this is the default | code |
| goui CLI / MCP (windows and controls) | the same with --foreground / foreground=true, activate, pin | **foreground** | serialized foreground queue and real SendInput | code |
| edge plugin (edgeai through the helper) | tabs, text, query, snapshot, teams/slack/mail/powerbi reads, click, type, press, scroll, goto | **background** | Chrome DevTools Protocol over loopback: no desktop focus or input is used | code |
| edge plugin (edgeai through the helper) | select, open | **brief** | bring a tab to the front inside Edge, which may raise the Edge window | code |
| remote host (goui remote ...) | every command, -input foreground (GOUI_REMOTE_INPUT=foreground) | **foreground** | the host brings the Remote Desktop window forward and types with real keystrokes, so the keyboard must be unused while a command runs (typing stops if the billboard code turns red; Insert x5 stops it) | code |
| remote host (goui remote ...) | every command, -input background (the default) | **background** | key messages are posted to the session's input window with the focus technique while it stays behind, and the billboard is read with PrintWindow. In mstsc the session was in front in 0 of 238 samples over 26 s. A line waits while a modifier is held, or while the session is in front and the keyboard or mouse was used in the last 2 s | measured |
| remote host (goui remote ...) | every command, -input auto | **foreground** | background when the helper's idle code echoes a probe line and a technique delivers it; otherwise the connect brings the session forward and types the foreground way, before anything else is typed. Counted as foreground because it can be | code |
| remote host (goui remote ...) | keepalive (the hub's pings while goui is quiet) | **background** | always background input, whatever -input says; it types only while the billboard is seen focused, and waits while this PC is locked or while the session is in front and in use | code |
| remote host (goui remote ...) | paste | **foreground** | types the clipboard into the foreground remote session | code |

## How Teams search runs in the background

Teams only runs a search from real input, and a value set through UI Automation
fills the box but does not search. UI Automation calls (`SetFocus`, tab `Select`,
button `Invoke`) also make Teams take the foreground. So `search` and
`clear-search` use messages posted to Teams' web view instead:

1. A posted mouse click on the search box. Chromium takes the keyboard focus even
   though the window is inactive.
2. Goui waits until UI Automation reports that the search box holds the keyboard
   focus. If it does not, nothing is typed and the command fails (or, in `auto`
   mode, falls back to the foreground way). This check is what keeps the text and
   Enter from ever landing in a message box.
3. The query is posted as characters and Enter as a key; the results tab and the
   Clear query / Back buttons are posted clicks.

`-search-mode auto|background|foreground` on `goui teams search` and `clear-search`
(default `auto`). In `auto`, the foreground way is used only when the background
way fails; `background` never falls back; `foreground` uses real keystrokes.
The foreground way now also waits for the search box to hold the keyboard focus
after Ctrl+E before it types.

Teams directory operations have a separate safety control:

```text
-team-input-mode background  # default: never activate Teams; fail on a no-op
-team-input-mode auto        # try posted input, then allow foreground fallback
-team-input-mode foreground  # force real foreground clicks
```

`write-team` and `create-team` return a `needs_confirmation` preview until
`-confirm` is supplied. `create-team` requires `-first-channel` because the
Teams form does not enable creation until the initial channel is named.
`email-team` resolves the team address; `-confirm`
opens a draft in the configured mail client and never sends it automatically.
Remote Teams commands intentionally exclude writes and team creation.

## Background `act`

`goui remote act` (and the helper's `act` operation) posts `click`, `type`, `text`
and modifier-free `key` to the app's web view when it has one (Teams, Slack,
Storage Explorer and other Electron or WebView2 apps), so they run in the
background. The result carries `mode`. Apps without a web view, and keys with a
modifier, still use the foreground; `-foreground` forces that for any app.

## The remote host

`goui remote ...` runs on the local PC and types into the Remote Desktop window.
`-input` (or `GOUI_REMOTE_INPUT`) says how:

- `background`, the default: key messages are posted to the session while it
  stays behind your windows, and the billboard is read with PrintWindow. A line
  waits while a modifier key is held, or while the session is in front and in
  use. If the billboard loses focus inside the session, a line waits for it
  (up to 12 s) and then fails; it never brings the session forward.
- `foreground`: the window comes to the front and gets real keystrokes, so the
  keyboard must be unused while a command runs. It stops if the billboard code
  turns red; Insert x5 stops it at once. Set `GOUI_REMOTE_INPUT=foreground` to
  make it the default again.
- `auto`: background when the helper and the client support it (a probe line
  at connect), otherwise the foreground.

Queued MCP remote tools follow this: by default, and with
`GOUI_REMOTE_INPUT=background`, they run in the queue's background lane; with
`foreground` or `auto` in the foreground lane (see `goui_queue_submit`).
