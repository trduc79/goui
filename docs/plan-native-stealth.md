# Plan: stealth control of native apps

Status: **audit, plus a first live check** (2026-12-23). Section 2 was written
by reading the code. Section 6.1 has the first measurements, which found three
bugs (B1-B3) that make "background" and "brief" commands keep the app in
front. **B1-B3 are fixed** (branch `fix-foreground-restore`, checked live
with `TestLiveForegroundGivenBack`, section 6.2). Section 9 has the Excel
measurements and the plan for writing cells, and section 10 the plan for
writing VBA. Section 7
is the proposed order of work, and section 8 lists the decisions the owner
needs to make.

Implementation status (checked against the code, 2026-12-23):

- **Built:** B1-B3 fix, `w32.GiveBackForeground` (used by `internal/teams`,
  `internal/slack`, `internal/excel`), the `TestLiveForegroundGivenBack` live
  test, the corrected `inputmode.Table` rows (`internal/inputmode/inputmode.go`),
  and the remote-host rows listing `-input foreground|background|auto` (so the
  first bullet of section 3 is done).
- **Not built (still a plan):** everything in sections 2.1-2.3, 6 (N4-N7), 9.2-9.4
  and 10. There is no COM code in goui (`internal/excel` is UI Automation only),
  no `goui excel write`, no `-revert`, no VBA access. The Excel commands that
  exist are `goui excel status|sheets|open|read|select|snapshot` and MCP
  `goui_excel_status`, `goui_excel_sheets`, `goui_excel_open`, `goui_excel_read`,
  `goui_excel_select`, `goui_excel_snapshot` (Word has `goui_word_status|read|snapshot`).
  **`goui_excel_write` (9.4) and `goui_excel_vba` (10.4) do not exist** and no
  other tool writes Excel cells; section 10 is blocked on the V0 decision.
  `excel open` and `select` are still UIA and stay "brief".

Goal: drive the native desktop apps goui supports (the `native` backend of
[plan-app-link.md](plan-app-link.md)) without bringing them to the front,
without moving the user's mouse or using their keyboard, and without changing
what the user sees. This is the same goal the
[stealth input plan](plan-stealth-input.md) reached for the Remote Desktop link,
now applied to the apps themselves.

A native app can run in one of two places, and each needs its own answer:

- **Local:** the app runs on the user's PC and goui drives it directly (CLI,
  MCP `goui_slack_*`, `goui_excel_*` and the other app tools).
- **Remote:** the app runs inside the RDP session and the helper drives it
  (`goui remote act | teams | snapshot | apps`). The host reaches the helper
  over the link, which has its own background mode.

"Stealth" here means the **local** foreground window never changes, no real
input is sent, and the app's view is put back afterwards. Inside a remote
session, a foreground action changes the *remote* desktop, not the local one.
Section 4 covers that case.

## 1. What the RDP stealth work proved (and what carries over)

From sections 2 and 11 of [plan-stealth-input.md](plan-stealth-input.md):

| Finding | Carries over to native apps? |
| --- | --- |
| Plain `PostMessage` key messages to a window that is **behind** are dropped by mstsc. `WM_SETFOCUS` before and `WM_KILLFOCUS` after (`focus`) makes them work, as do `attach` (`AttachThreadInput` + `SetFocus`) and `sendtimeout` | **Likely, for Win32 apps** (Excel, Word, OneNote): many controls ignore keys when they believe they lack focus. Chromium web views (Teams, Slack, Storage Explorer, Edge) already accept posted input with no focus trick (Teams search is measured) |
| `WM_CHAR` per rune fails on mstsc (row #2) | **No**: Chromium and standard edit controls accept `WM_CHAR`. `w32.PostText` relies on that and works for Teams |
| Modifier state is read from the real keyboard, so a posted Ctrl/Alt/Shift is not seen | **Yes**: the same limit is why `act key` with a modifier goes foreground today |
| Check the target handle before every posted batch (`validInputTarget`) | **Yes**: handles are recycled. The native adapters do not re-check before posting |
| Refuse while the user holds a modifier (`ErrModifierHeld`) | **Yes**: a posted key can combine with a real held Ctrl. The native adapters do not check this |
| Pick the technique with a probe and remember it per client version (the ladder, 13.5) | **Yes, as a per-app table**: the right technique depends on the app's UI framework, not on each call |

The building blocks already exist in `internal/w32`: `PostMouseClick`,
`PostText`, `SendKeyBackground`, `SendChordBackground` and `FocusWindow` (the
`attach` technique). The `focus` technique lives only in `rdpbridge.postKeys`
([posted_windows.go](../internal/rdpbridge/posted_windows.go)) and is
written for the RDP input window.

## 2. Audit: local native apps

"Today" repeats [input-modes.md](input-modes.md). "What takes focus" comes from
reading the code. **Verdict** says whether the command is stealth already.

| App | Commands | Today | What takes focus | Verdict | Path to stealth |
| --- | --- | --- | --- | --- | --- |
| teams | status, chats, read, scroll, snapshot, windows | background (measured) | nothing | **stealth** | - |
| teams | open | background (code) | UIA `Select` on a chat row **activates Teams**. `RestoreView` then waits for idle before giving the foreground back (B1) | was **not stealth**: Teams in front for about 11 s of 13 s, twice. **B1 fixed**: now brief, about 0.4 s | replace `Select` with a posted click on the row, verified through UIA |
| teams | search, clear-search | background (measured) | posted click, then UIA focus check, then posted chars and Enter ([search_input.go](../internal/teams/search_input.go)) | **stealth** in `auto` and `background`; `foreground` mode takes focus by design | - |
| slack | status, threads, clear-search, windows | background (measured) | nothing | **stealth** | - |
| slack | channels | brief (measured) | UIA `Expand` on collapsed sections activates Slack. With Slack not minimized, **nothing gives the foreground back** (B2) | was **not stealth**: Slack in front from +0.3 s and still in front afterwards. **B2 fixed**: now brief, about 0.1 s | skip `Expand` when no section is collapsed |
| slack | open, read, open-thread, read-thread, scroll-thread, search, open-result | brief | UIA `Expand`/`Invoke`/`Select`/`SetValue` on the Electron window activates it. goui then puts the old window back ([slack/client.go:150-159](../internal/slack/client.go#L150-L159)) | **not stealth**: the flash is visible and can take keystrokes the user types during it | Teams pattern: a posted click on the `Chrome_RenderWidgetHostHWND`, check focus/selection through UIA (read-only), then posted chars and Enter. Keep `Expand` only when the section is collapsed |
| slack | open-*-window | background | opens a permalink in the default browser | the **browser** may come to the front | leave as is, or document it |
| onenote | status, read | background (measured) | nothing | **stealth** | - |
| onenote | open, write | background (code) | UIA selection and `SetValue`. The code restores the foreground if OneNote took it ([onenote/client.go:241-270](../internal/onenote/client.go#L241-L270)), which suggests it sometimes does | unknown | measure (N2). If it flashes, try `ScrollIntoView` + `SelectionItem` on the tree item only |
| excel | status, sheets, read, snapshot | background (code) | a minimized window is shown with `SW_SHOWNOACTIVATE` and minimized again | **stealth** (the window does appear on screen while minimized-and-restored) | measure (N3) |
| excel | open sheet, select cell | brief (code) | UIA `SelectionItem.Select` / `Invoke` ([excel/client.go:231-412](../internal/excel/client.go#L231-L412)) **activates Excel, and nothing gives the foreground back** (B3) | was **not stealth**: Excel in front from +1.4 s and still in front afterwards. **B3 fixed**: now brief, a few tens of milliseconds | use COM instead (section 9.3) |
| excel | write a cell, a range or a formula | not offered | - | - | COM, measured fully background (section 9) |
| excel | write VBA | not offered | - | - | COM `VBProject`, blocked on this PC by a security setting (section 10) |
| word | status, read, snapshot | background (code) | nothing (same restore as Excel) | **stealth** | measure (N3) |
| storageexplorer | all | background | UIA, plus posted click/chars/keys to the top-level window ([storageexplorer/client.go:312-520](../internal/storageexplorer/client.go#L312-L520)) | **stealth** | add the handle and modifier gates (2.1) |
| windowsapp | status, devices | background | nothing | **stealth** | - |
| windowsapp | open, connect | brief | UIA `Invoke` on buttons and menu items | not stealth | low priority: connecting is a deliberate, visible act, and the session window comes up anyway |
| edge (native) | windows, status, tabs, dialog | background | nothing | **stealth** | - |
| edge (native) | navigate, activate-tab, answer-dialog | brief | `focusElement` tries UIA `SetFocus` **first**, then a posted click ([edge/client.go:116-140](../internal/edge/client.go#L116-L140)). `SetFocus` on Chromium activates the window | not stealth | swap the order: posted click first, UIA `SetFocus` only as a fallback. Tabs: a posted click on the tab strip instead of `SelectionItem` |
| remotedesktop (mstsc dialog) | all | background | `CB_*`, `WM_SETTEXT`, `BM_CLICK` | **stealth** | - |
| act (any app) | invoke, select, toggle, expand, setvalue | brief | UIA patterns | not stealth on Chromium apps | for click-like patterns, use a posted click at the element's centre when the app has a web view |
| act (any app) | click, type, text, key (no modifier), app **with** web view | background (measured) | posted to `Chrome_RenderWidgetHostHWND` ([appsnap/act.go](../internal/appsnap/act.go)) | **stealth** | add the gates (2.1) |
| act (any app) | click, type, text, key, app **without** web view | **foreground** | `EnsureForeground` + `SendInput` / real mouse | not stealth: **the biggest gap** | 2.2 |
| act (any app) | key with a modifier | **foreground** | real keyboard | not stealth | 2.3 |
| goui click/type/key/scroll/settext (MCP and CLI) | default | background | posted `WM_*` to the given window or control, with no focus trick | stealth, but may be **silently ignored** by controls that check focus | offer the `focus` technique (2.2) |

### 2.1 Gates the native posted paths are missing

The RDP path refuses to post in some cases. The native paths post without
checking. Before any of the changes below, give the native posted helpers the
same gates:

- **Stale handle:** re-check class and process of the target right before
  each posted batch, as `validInputTarget` does.
- **Held modifier:** `w32.AnyModifierHeld()` before every posted key. Refuse
  and retry, as `ErrModifierHeld` does. Otherwise a user holding Ctrl while
  goui posts `a` gives the app Ctrl+A.
- **Focus verified before typing:** Teams search already checks this through
  UIA (`HasKeyboardFocus`) and never types into an unverified control. Make it
  the rule for every posted text.

### 2.2 Apps without a web view: reuse the `focus` technique

`act` falls back to the foreground for Excel, Word, OneNote and other Win32 or
WPF apps. The RDP result suggests a background path:

1. Find the control that would receive keys: the element's own HWND from UIA
   (`NativeWindowHandle`), or the window that `GetGUIThreadInfo` reports as
   focused in the app's GUI thread.
2. Post `WM_SETFOCUS`, the key or character messages, then `WM_KILLFOCUS`, as
   `rdpbridge.postKeys` does. Lift that code into `internal/w32` with the
   technique as a parameter, so that the link and the apps share one
   implementation.
3. Verify the effect through UIA (value changed, selection moved). If nothing
   changed, report `mode=background, verified=false`. Never fall back to the
   foreground silently: `-foreground` stays the explicit opt-in.
4. If `focus` fails for an app, try `attach`, then stop. Record the technique
   that worked per app (exe and version), like the ladder's memory.

WPF and UWP/WinUI apps have one HWND for the whole window and ignore posted
input for their inner controls. For those, UIA patterns are the only
background path. Expect `act` there to stay "UIA or foreground".

### 2.3 Modifier chords

Ctrl+S, Alt+F4 and Ctrl+2 cannot be posted reliably, because the app reads the
modifier state from the real keyboard. The options, from safest to riskiest:

1. **Avoid the chord:** use the UIA equivalent (menu item `Invoke`, a button)
   or a `WM_COMMAND` with the menu id for classic Win32 menus. This is preferred.
2. `WM_SYSKEYDOWN` for Alt chords, which some Win32 apps accept when posted.
3. AutoIt's way: `AttachThreadInput`, then `SetKeyboardState` with the modifier
   down, then post the key, then restore the keyboard state. This changes a
   per-thread keyboard state that the user's own typing shares while attached.
   **Do not build it without a decision from the owner** (section 8).

## 3. Stale statements to fix

- [input-modes.md](input-modes.md) and `inputmode.Table` say that **remote
  host: every command** is foreground. Since #88-#93 the link can run with
  `-input background` (or `auto`), and the shell commands take `-input`. The
  default is now background (`GOUI_REMOTE_INPUT` empty, decision 1 in section
  8). The rows should list
  both modes, and the background one should be marked measured
  (plan-stealth-input section 11).
- `act` rows: once 2.2 lands, "app with no web view" becomes background with
  verification.

## 4. Native apps inside the RDP session

With the link in background mode, a remote command does not touch the local
foreground (measured: 0 of 238 samples, plan-stealth-input section 11).
Whatever the helper then does to an app happens on the **remote** desktop.
"Brief" and even "foreground" there are invisible locally while the session
window stays behind. So for the remote case, most native commands are
**already stealth from the user's point of view**, with these caveats:

| # | Caveat | Why it matters | Proposal |
| --- | --- | --- | --- |
| R-a | A remote foreground action (`act` without a web view, a modifier key, Teams `-search-mode foreground`) takes the **remote** focus away from the helper's billboard | the next line from the host sees a red code. In background mode it waits up to 12 s for the helper to take focus back (`-focus-idle` 5 s, `-focus-interval` 5 s), and fails with `ErrBillboardNotFocused` if the code stays red. Unmeasured: whether the app can also cover the billboard while the reply is read | measure (probe N5). Have the helper take focus back right after its own foreground action, instead of waiting for the idle timer |
| R-b | A **minimized** session window | remote rendering stops and UIA/`SendInput` inside the session can fail. Step 8 (#94) restores a minimized session behind the user's windows; it still needs a run by hand | count this as a precondition of remote app commands; report it clearly when it is not met |
| R-c | A **locked** local workstation | the link pauses (#94) | none; document it |
| R-d | MCP has **no tool** for `remote act`, `remote teams`, `remote snapshot` or `remote apps` | native apps in the session are reachable only from the CLI | add MCP tools for them, once R-a is measured |
| R-e | MCP remote tools take **no input mode per call**; they inherit `GOUI_REMOTE_INPUT` from the MCP server process ([remote_shell.go](../internal/mcp/remote_shell.go), [remote_edge.go](../internal/mcp/remote_edge.go)) | stealth for an agent depends on how the MCP server was started | add an `input` parameter (`foreground`, `background`, `auto`) or document the env var in the MCP setup |
| R-f | The helper inside the session runs the same adapters as a local goui | the local fixes in section 2 help the remote side too, by keeping the remote billboard focused | - |

## 5. Safety rules (unchanged, restated for this work)

- Never answer credential, passkey, UAC or certificate prompts (Windows App,
  Remote Desktop and Edge already return them unanswered).
- Never type into a control whose focus was not verified.
- Sending messages (Teams/Slack), writing OneNote pages, breaking leases and
  any other change still need the caller's confirmation. Stealth changes *how*
  input is delivered, not *whether* a write is allowed.
- `-foreground` / `foreground=true` stays the only way to get real input, and
  it is never a silent fallback for a write.

## 6. Probes to run

Use the existing survey (`TestLiveForegroundSurveyApps`,
`GOUI_LIVE_FOREGROUND=1`): another window in front, the foreground sampled
every 10 ms while the command runs. Every probe is read-only or reversible,
on a disposable target (a test workbook, a scratch OneNote page, a test
channel).

| Probe | Command(s) | Pass |
| --- | --- | --- |
| N1 | teams open | 0 samples with Teams in front |
| N2 | onenote open, write (scratch page) | 0 samples with OneNote in front |
| N3 | excel status/read/open/select, word read, all with the app behind and also minimized | 0 samples; the window state is put back |
| N4 | `act type` with the `focus` technique into Notepad, then a Win32 edit in Excel's Name Box | text arrives; 0 samples; held-Shift gate refuses |
| N5 | `goui remote act` that goes foreground inside the session, followed by `goui remote ping`, link in background mode | ping succeeds. Record the red-code wait |
| N6 | slack open via posted click (once built) | 0 samples; channel opened; view restored |
| N7 | edge navigate with the posted click first (once built) | 0 samples; the omnibox received the URL |

### 6.1 Results, 2026-12-23 (current branch, built locally)

Method: a PowerShell sampler read the foreground root window every ~15-20 ms
while the CLI command ran, with VS Code in front. "In front" is the number of
samples with the app's own window in front. Excel was not open and Word had no
document, so N3 is only partly run. The OneNote write and N4-N7 were not run.

| Command | Run time | Samples | App in front | Foreground put back | Verdict |
| --- | --- | --- | --- | --- | --- |
| teams status / chats / read | 1.6-1.8 s | 78-88 | 0 | yes | **background**, confirmed |
| slack status / threads | 0.7-1.7 s | 25-87 | 0 | yes | **background**, confirmed |
| onenote status / read | 1.0 s | 42-43 | 0 | yes | **background**, confirmed |
| word status | 1.0 s | 43 | 0 | yes | **background** (`read` failed: no document open) |
| teams open (another chat), run 1 | 13.9 s | 866 | **699**, from +2.2 s | yes, at the end | **not background** (B1) |
| teams open (another chat), run 2 | 13.1 s | 817 | **699**, from +1.4 s | yes, at the end | same, reproduced |
| teams open (the chat already open) | 2.7 s | 156 | 0 | yes | no `Select` happens, so this says nothing about the open path |
| slack channels | 0.8 s | 30 | **10**, from +0.3 s | **no**: Slack stayed in front | **not brief** (B2) |

`teams open` leaves the previous chat open afterwards (`RestoreView`). The
Teams view was the same before and after the checks.

**B1. The restore waits on the activation goui caused itself.** `teams
OpenChat` calls UIA `Select`, which activates Teams. The deferred
`RestoreView` ([teams/client.go:133-139](../internal/teams/client.go#L133-L139))
first calls `w32.WaitForAppIdle(c.HWND, 10s)`. That wait was meant for "the
user is working in Teams". It returns early only when Teams is *not* in front,
so after goui's own activation it runs the full 10 s, and only then puts the
foreground back. Slack's `RestoreView`
([slack/client.go:150-159](../internal/slack/client.go#L150-L159)) has the same
order. Fix: when the foreground recorded at `PrepareInteraction` was another
app, put it back right after the UIA call. Wait for idle only when the user was
already in the app.

**B2. Slack `Channels` never puts the foreground back unless Slack was
minimized.** The only restore in `Channels`
([slack/client.go:240-253](../internal/slack/client.go#L240-L253)) is inside
`keepMinimizedForAutomation`, which does nothing for a window that is not
minimized. `Expand` activates Slack, and Slack stays in front. Fix: capture the
foreground before `expandSidebarSections` and restore it afterwards, as
`appwin.RestoreIfHidden` does. The "measured" row in input-modes.md (about a
third of a second, previous window restored) was probably taken with Slack
minimized.

### 6.2 After the fix (2026-12-23)

`TestLiveForegroundGivenBack` (`cmd/goui`, opt-in with `GOUI_LIVE_FOREGROUND=1`
and the variables in its comment) puts VS Code in front, runs each command,
and fails when the app is still in front afterwards or was in front for more
than 4 s. The same desktop, the same apps, the test workbook of 9.1:

| Command | Before (main) | After the fix |
| --- | --- | --- |
| teams open (another chat) | 10.93 s in front, **fail** | 0.39 s, pass |
| slack channels | 0.45 s, **left in front** | 0.09 s, pass |
| excel open (another sheet) | 1.82 s, **left in front** | 0.03 s, pass |
| excel select (a cell) | 1.73 s, **left in front** | 0.02 s, pass |

The fix: `w32.GiveBackForeground(app, original)` puts the user's window back
when the app took the foreground from it, and does nothing when the user was
in the app or has moved on. Teams and Slack call it right after the UI
Automation call and at the end of `RestoreView`, and wait for idle only when
the user was in the app. Slack `Channels` and Excel `open`/`select` call it
right after `Expand`/`Select`. The commands are still **brief**, not
background: getting rid of the activation itself is the posted-click work of
sections 2 and 9.3.

## 7. Proposed order of work

1. **Done (6.2):** fix B1, B2 and B3, add a live test that fails when the
   foreground is not put back, and correct the `teams open`, `slack channels`
   and `excel open/select` rows in `inputmode.Table`.
2. Fix the stale rows (section 3). This is documentation only.
3. Run the rest of N2/N3 (with a workbook and a document open) and N5, then
   mark the rows as measured.
4. Add the gates of 2.1 to the native posted helpers.
5. Lift the `focus` technique into `internal/w32` and use it in `act` for apps
   without a web view (2.2), with UIA verification. Run N4.
6. Edge: posted click before `SetFocus` (N7). Slack: the Teams pattern (N6).
7. MCP: an `input` parameter on remote tools (R-e) and remote app tools (R-d).
8. Modifier chords (2.3), only after a decision.

## 8. Decisions needed from the owner

1. Should remote app commands default to background input when the helper
   supports it, or stay opt-in through `GOUI_REMOTE_INPUT`? **Decided
   2026-12-24: background is the default for every remote command;
   `GOUI_REMOTE_INPUT=foreground` (or `-input foreground`) opts back in.**
2. Is the AutoIt `SetKeyboardState` approach for modifier chords acceptable,
   or must chords always use UIA, `WM_COMMAND` or the foreground?
3. When a background attempt cannot be verified, should a read-only command
   fall back to "brief" automatically? A write never does.
4. Is "brief" (a flash of a few hundred milliseconds, put back) acceptable for
   Slack and Edge until N6/N7 land, or should those commands refuse in a
   strict-stealth mode?

## 9. Excel: measurements and the plan for writing

### 9.1 Excel measurements (2026-12-23)

Setup: a disposable test workbook (`.xlsm`, sheets `Data` and `Second`) was
made by an invisible Excel instance and opened through COM in the user's
running Excel, next to their own workbook, which was not touched. VS Code was
in front for every row. The same sampler as in 6.1 counted samples with *any*
Excel window in front. The test workbook was closed without saving afterwards.

| Command | Samples | Excel in front | Foreground put back | Verdict |
| --- | --- | --- | --- | --- |
| COM `Workbooks.Open` (test workbook) | 35 | 0 | yes | **background** |
| goui excel status / sheets / read / snapshot | 90-94 | 0 | yes | **background**, confirmed |
| goui excel open (another sheet), 2 runs | 185-188 | **96**, from +1.4 s | **no** | **not stealth** (B3) |
| goui excel select (a cell) | 179 | **88**, from +1.4 s | **no** | **not stealth** (B3) |
| UIA `ValuePattern.SetValue` on cell C3 | 64 | **34**, from +0.5 s | **no** | writes the cell (`IsReadOnly=false`), but **not stealth** |
| COM `Range.Value2` and `Range.Formula` on the active sheet | 25 | 0 | yes | **background**; goui's UIA read saw the new values |
| COM write to a cell of an **inactive** sheet | 24 | 0 | yes | **background**; no sheet switch needed |
| COM read of a range | 23 | 0 | yes | **background** |
| COM `Workbook.VBProject` | 17 | 0 | yes | **blocked**: Excel returns no project (see 10.1) |

**B3. Excel `open` and `select` never put the foreground back.** UIA
`SelectionItem.Select` on a sheet tab or a cell activates Excel. The Excel
client restores the foreground only inside `keepMinimizedForAutomation`, which
does nothing unless the window was minimized, the same gap as B2.

Conclusion: **COM is the only measured write path that leaves the foreground
alone.** It is also exact (addresses, not screen positions), needs no visible
grid, and reaches sheets that are not active. UIA writes and posted keys into
`EXCEL7` are worse on every count.

### 9.2 How goui reaches Excel over COM without new dependencies

goui has no dependencies (`go.mod` lists none) and no `IDispatch` code yet. The
UIA client in `internal/uia` already calls COM through raw vtables, so the
same style works:

1. From the Excel window goui already resolves (`XLMAIN`), find its `EXCEL7`
   grid child and call `AccessibleObjectFromWindow(hwnd, OBJID_NATIVEOM,
   IID_IDispatch)`. This returns Excel's `Window` object for **that** window,
   and through it `.Application`, `.ActiveWorkbook` and `.ActiveSheet`. It
   is better than `GetActiveObject("Excel.Application")`, which returns only
   the first Excel instance from the Running Object Table.
2. A small `IDispatch` layer (`GetIDsOfNames` + `Invoke`, and `VARIANT`
   handling for strings, numbers, booleans, dispatch pointers and 2-D
   `SAFEARRAY`s for `Range.Value2`) in a new package, say `internal/comdisp`.
   It runs on a locked OS thread with `CoInitializeEx` (STA), like `uia`.
3. Busy Excel: while the user is editing a cell or a dialog is open, Excel
   rejects calls with `RPC_E_CALL_REJECTED` (0x80010001) or
   `VBA_E_IGNORE` (0x800AC472). Retry with back-off for up to a few seconds,
   then fail with "Excel is busy (cell edit or dialog)". **Never send Esc** or
   any key to get Excel out of edit mode.

### 9.3 Fix B3 with COM

Move `open` to `Worksheet.Activate` and `select` to `Range.Select` over COM.
Probe it first (probe X1): a COM `Activate` is expected to leave the
foreground alone, like the writes, but this has not been measured. Keep the
UIA path only as a fallback when COM is not available (for example, Excel
running elevated while goui is not), and give that fallback the restore that
B3 lacks.

### 9.4 New commands

Planned, none built: the commands and tool below do not exist in the code yet.

| Command | Does | Mode (expected) |
| --- | --- | --- |
| `goui excel write -sheet S -cell B2 -value V` | one value | background (COM) |
| `goui excel write -sheet S -range A1:C3 -values <json 2-D array>` | a block of values in one `Value2` call | background (COM) |
| `goui excel write ... -formula "=SUM(B2:B6)"` | a formula | background (COM) |
| `goui excel write ... -dry-run` | shows old and new values, writes nothing | background (COM read) |
| MCP `goui_excel_write` (planned, not built) | the same, with `dry_run` defaulting to **true** | background |

Rules for writing:

- **Confirmation:** a write changes the user's data, so the caller confirms
  each one, like `onenote write`. The MCP tool returns the dry-run preview
  first.
- **Text that looks like a formula:** a value starting with `=`, `+`, `-` or
  `@` is written as text (with a leading apostrophe) unless `-formula` is
  given. This stops a value from silently becoming a formula, and stops
  formula injection.
- **No undo:** COM writes clear Excel's undo history, so Ctrl+Z cannot take
  them back. Every write returns the old values of the cells it changed, and
  `-revert <file>` puts them back.
- **No save:** goui never saves the workbook. Saving stays with the user, or
  becomes an explicit `-save` later if the owner wants it (section 8).
- **Refuse when:** the sheet is protected, the workbook is read-only, the
  target is outside the used range by more than a set limit, or the block is
  more than a set number of cells (start with 10,000).
- **Events:** a write fires the workbook's own `Worksheet_Change` macros.
  goui does not turn `Application.EnableEvents` off, because that is a global
  setting the user would not expect to change. The result says when the
  workbook has event code, once VBA read access exists (section 10).
- **Audit:** record workbook name, sheet, address, cell count and a hash of the
  new values in the audit log, not the values themselves (they may be
  confidential).
- **Remote:** the helper runs the same code inside the RDP session. Add an
  `excel` operation to the helper with the same confirmation rule. It is
  stealth on the local side whatever the helper does (section 4).

Probes for this work, on a disposable workbook only:

| Probe | Pass |
| --- | --- |
| X1 | COM `Worksheet.Activate` and `Range.Select`: 0 samples with Excel in front |
| X2 | write while the user is editing a cell of the same workbook: refused as busy, the user's edit is untouched |
| X3 | write with Excel minimized and with Excel behind: 0 samples, the window state is unchanged |
| X4 | `-revert` restores the old values exactly, including formulas and empty cells |
| X5 | Excel running elevated, goui not: a clear error, no fallback to the foreground |

## 10. Excel VBA: the plan for writing macros

### 10.1 What blocks it today

Writing VBA goes through `Workbook.VBProject`, which Excel hands out only when
**"Trust access to the VBA project object model"** is on (File > Options >
Trust Center > Macro Settings; registry value `AccessVBOM` under
`HKCU\Software\Microsoft\Office\16.0\Excel\Security`). On this PC it is not set
(so it is off), and no policy key sets it either way. The probe confirmed it:
Excel returned no project object.

> **⚠️ Compliance flag:** this setting is a security control. Macro malware
> uses programmatic access to the VBA project to plant or change code, which is
> why it is off by default and why many regulated organizations enforce it off
> by policy. **goui must never turn it on by itself.** Turning it on, even on
> one PC or for a test, needs sign-off from security/compliance first
> (section 10.5). There is no safe way around it: SendKeys into the VBA editor
> needs the foreground and gets around the control, and editing
> `vbaProject.bin` inside the file by hand is fragile and gets around it too.
> Both are out of scope.

### 10.2 What it would look like once allowed

All through COM, so it is expected to stay in the background (probe V1; the
VBA editor window should not open when code is changed through
`VBComponents`, but this is not measured).

| Command | Does |
| --- | --- |
| `goui excel vba list` | modules, classes, forms and sheet modules, with line counts and procedure names |
| `goui excel vba read -module M` | a module's code |
| `goui excel vba write -module M -file code.bas [-dry-run]` | adds the module, or replaces its code |
| `goui excel vba write -module M -proc P -file p.bas` | replaces one procedure only |
| `goui excel vba run -macro M.P` | **not planned** without a separate decision (10.5) |

### 10.3 Rules

- **Only macro-enabled workbooks** (`.xlsm`, `.xlsb`, `.xlam`). Refuse
  `.xlsx`, where the code would be lost on save.
- **Refuse a locked project** (`VBProject.Protection` is locked). Never try to
  unlock it.
- **Preview and confirm:** the dry-run shows a diff of the module. The user
  confirms each write.
- **Backup first:** export the current code of the module to
  `%LOCALAPPDATA%\goui\vba-backup\<workbook>\<module>-<time>.bas` before
  changing it, and print the path.
- **Check the code before writing:** flag `Declare`, `Shell`,
  `CreateObject("WScript.Shell")`, `URLDownloadToFile`, `Kill`, network and
  file-system calls, and `Auto_Open` / `Workbook_Open`. The write then needs a
  second, explicit acknowledgement that names what was found.
- **No save, no run:** as for cell writes, goui does not save. It does not run
  macros either (10.5).
- **Audit:** workbook, module, line count and code hash (not the code).
- **Remote:** inside the RDP session the same rules apply. The trust setting
  belongs to the remote machine's own Office and needs its own sign-off.

### 10.4 Order of work

V0 is a decision, not code. Nothing below starts until it is made.

1. **V0** – security/compliance decide whether `AccessVBOM` may be turned on,
   where (a test VM only, named PCs, or not at all), and by whom.
2. **V1** – on an approved test machine: probe `vba list`/`read` and a module
   write on a disposable workbook, sampling the foreground.
3. **V2** – `vba list` and `vba read`: read-only, and they also feed the
   events note in 9.4.
4. **V3** – `vba write` with dry-run, backup, checks and confirmation.
5. **V4** – an MCP tool `goui_excel_vba` (planned, not built), with the same rules.

### 10.5 Decisions needed (in addition to section 8)

1. May `AccessVBOM` be turned on at all, and where? (security/compliance)
2. Should goui ever run a macro (`Application.Run`)? Running code is a larger
   risk than writing it, and could run code the user has not read.
3. Cell writes: is "never save" right, or should an explicit `-save` exist?
4. Cell writes: is a cap of 10,000 cells per call right?
