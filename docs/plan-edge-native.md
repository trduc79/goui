# Plan: native Edge application control (not edgeai/CDP)

Status: milestones 1-4 are implemented in part (`internal/edge` client, `goui edge` CLI and `goui_edge_*`
MCP tools: windows, status, tabs, navigate, activate-tab, answer-dialog; the CLI also has `dialog`, in MCP the open
dialog is part of `goui_edge_status`). Not implemented: `Find`, `Click` and `TypeText`, the `method` field, the
probe and live auth-dialog tests, and the hybrid dispatcher (only the router `edge.Route` exists, unused). See
"Milestones" for the detail. Goal: control Microsoft Edge as a normal Windows application -
its browser chrome, popup windows, notification bubbles and native dialogs -
through Win32 window discovery, UI Automation and posted input, with the
foreground only as an explicit last resort.

Why: edgeai drives Edge over the Chrome DevTools Protocol, which only reaches
web content. It cannot click an undocked dialog, a network sign-in box, a
certificate interstitial's browser UI, a download bubble, an update window or an
extension prompt - and it never can, because those are browser/OS UI, not DOM.

## What already exists in this repo

| Piece | Where | Use here |
| --- | --- | --- |
| Edge window discovery | `internal/edge` (`Windows()`, `appwin.List`) | find every visible `Chrome_WidgetWin_1` window, ranked |
| Main-window matching/restore | `internal/appwin` | pick/restore a window without stealing focus |
| Raw UIA COM client | `internal/uia` | snapshot the Chromium accessibility tree, Invoke/Select/SetValue/Expand/ScrollIntoView/Text |
| Posted Win32 input | `w32.PostMouseClick`, `w32.PostText` (`WM_CHAR`), `w32.SendKeyBackground` | background clicks, typing, keys |
| Foreground queue | `internal/automation` `ForegroundQueue` | only when posted input cannot work |
| Job scheduler | `internal/jobs` | resource-aware parallel jobs (`window:<hwnd>` locks, foreground lane) |
| Interaction policy | `internal/appwin.Prefer` | UIA pattern -> posted input -> foreground |
| CDP path | edgeai plugin (`goui remote edge`) | keep for DOM work; native path covers the rest |

## Target matrix

| Surface | Examples | Reachable natively? |
| --- | --- | --- |
| Browser chrome | tab strip, omnibox, back/forward, menus, sidebar | yes, UIA of the frame window |
| Web content | page, links, forms | yes but worse than CDP: UIA text/document only |
| Chromium dialogs | HTTP auth ("Sign in"), JS alert/confirm/prompt, beforeunload, print preview, file picker (Chromium part) | yes, UIA elements or posted keys |
| Browser bubbles/popups | download bubble, permission prompts, profile menu, "restore pages", update nags | yes, usually web-content-like UIA inside the same or a child window |
| Edge notifications | toast windows, "Edge needs attention" | yes if `msedge.exe` windows; some are WinRT toasts owned by a different host |
| OS credential dialogs | Windows Security / CredentialUIBroker (passkey, password, PIN), UAC | **no**: these are separate secured processes; our UIA snapshot fails (`0x80040201` seen with the Windows App passkey dialog). Report the prompt and stop for the user. |
| Enterprise SSO web dialogs | sign-in pages, conditional access | web content: native UIA can read/click, CDP better |

Rule: never automate a security or credential prompt. Return it (title, class,
process, readable text when possible) and ask the user - same rule as the
Windows App and Remote Desktop adapters.

## Architecture

New client in `internal/edge` (same shape as `teams`/`storageexplorer`):

The sketch below is the plan; what exists is `New`, `Status`, `Tabs`, `ActivateTab(name, index)`, `Navigate`,
`Dialog` and `AnswerDialog(values, button)`. `Find`, `Click` and `TypeText` are not built.

```go
type Client struct { HWND uintptr; UIA *uia.Client }
func New(hwnd uintptr) (*Client, error)       // attaches to one Edge window
func (c *Client) Status() (Status, error)      // active tab, url text, dialog, title
func (c *Client) Tabs() ([]Tab, error)
func (c *Client) ActivateTab(nameOrIndex) (Status, error)
func (c *Client) Navigate(url string) (Status, error)      // omnibox + Enter
func (c *Client) Find(text string) ([]Element, error)       // in the page
func (c *Client) Click(name string, typ string) error       // UIA Invoke, else posted click
func (c *Client) TypeText(text string) error                // posted WM_CHAR into focus
func (c *Client) Dialog() (*Dialog, error)                  // classify an open modal
func (c *Client) AnswerDialog(fields map[string]string, button string) (Status, error)
```

- `Status` reports hwnd, title, active tab, page title/url (from omnibox value),
  and an open dialog if any.
- `Dialog` reports title, text, fields (name/label/type/value-redacted), buttons
  and whether it is a security prompt (`handled: false`).
- Every action re-snapshots and verifies the expected change before returning
  (bounded retry), like the other adapters.

### Finding the right window

`appwin.List(edgeMatch)` returns every Edge top-level window: the main frame,
Popped-out windows, PWA windows, popup/notification windows and undocked
DevTools (already excluded by `edge.Windows()`). For dialogs, prefer the window
by title/child content: a Chromium auth dialog is a `Chrome_WidgetWin_1` window
with an edit/button set, not the main frame. Selection strategy: explicit
`hwnd` from the caller > window whose UIA subtree contains the dialog -> main
frame.

### Interaction ladder (per `appwin.Prefer`)

1. UIA patterns: Invoke on buttons/menu items, SelectionItem on tabs, Value on
   text fields, ExpandCollapse on menus.
2. Posted input: `PostMouseClick` at an element's rect center (UIA rects are
   screen coordinates -> `ScreenToClient`), `PostText` for characters,
   `SendKeyBackground` for Enter/Tab/Escape.
3. Foreground `SendInput` through the queue only when 1-2 fail and the caller
   opted in. Password fields are the likely case: Chromium may not expose a
   settable Value for them, and posted `WM_CHAR` often works - verify before
   ever falling back.

Every step reports which method was used (`method: "uia" | "posted" |
"foreground"`), per the repo-wide policy.

### Dialog handling flow

1. Snapshot after navigation/action; classify a dialog: a top-level window (or
   an in-tree group with a dialog role) whose subtree has dialog-ish text plus
   buttons, or the Chromium auth dialog shape.
2. Read its text and fields; never read or log password values (UIA exposes
   them masked; do not type secrets unless the user supplied them explicitly).
3. If it asks for credentials/certificate trust: return
   `{state: "needs_user", prompt: {...}}` and stop.
4. Otherwise fill fields (posted characters, one field at a time with Tab or a
   click), click the button, re-snapshot and confirm it closed.

### Hybrid with edgeai

One dispatcher per Edge window:
- DOM-level work (read page, evaluate JS, complex web app actions) goes to
  edgeai when the plugin is configured.
- Chrome UI and dialogs always go native.
- Both paths take the same `window:<hwnd>` / `tab:<n>` resource lock, so they
  never run against the same window at once (edgeai and UIA both depend on the
  page state).

## Queue resources

| Operation | Resource | Access |
| --- | --- | --- |
| read status/tabs/dialog text | `window:<hwnd>` | Shared |
| navigate, click, type, answer dialog | `window:<hwnd>` | Exclusive |
| anything needing real foreground input | foreground lane | Exclusive |

Native dialogs are app-modal: one job per Edge window. Two jobs may drive two
Edge windows in parallel (that is what `goui edge windows` is for).

## Edge-specific risks

- Chromium accessibility is lazy: the UIA tree appears once a UIA client asks
  (our `FindAllBuildCache` does), but some subtrees (omnibox suggestions,
  menus) only render while open. Probe before assuming IDs.
- Class names and automation ids of Edge chrome change between versions: match
  by control type, Name and stable-ish AutomationID substrings; keep a probe
  for each new Edge build.
- One logical window can have several HWNDs (frame vs renderer vs popups); lock
  by root hwnd.
- Notification toasts may be owned by a different process (`explorer` or the
  WinRT host): if the process is not `msedge.exe`, report it and stop.
- Password and credential fields: never log values, never store them, and type
  only what the user gave in this call.
- Foreground fallback can steal focus from the user; it goes through the queue
  and restores the previous foreground window.
- Edge updates can change the DOM-less UI; the parser must fail soft (return
  what it found, never crash).

## Testing

- Fixture tests for the parsers (tabs, omnibox, dialog classification) with
  recorded element slices - no live browser needed.
- `probe_test.go` (guarded `GOUIEDGE_PROBE=1`): dump the UIA tree of every Edge
  window to a file for parser development, like teams/storageexplorer.
- `live_test.go` (guarded `GOUIEDGE_LIVE=1`): status, tabs, navigate to
  `about:blank`, then open a local test page. A local HTTP server that demands
  Basic auth (started by the test on 127.0.0.1) produces a real network sign-in
  dialog: assert it is detected, its fields read, and that it is never
  answered automatically. This is a live test with visible windows, so it stays
  opt-in.
- Queue integration tests with the fake window like the other adapters.

## Milestones

0. Probe: with Edge open, dump trees for the main frame, a tab, a download
   bubble and the HTTP-auth dialog; record classes/ids in this file. *Not done:
   there is no `probe_test.go`, and no classes/ids are recorded here.*
1. Client skeleton: `New`, `Status`, `Tabs`, `ActivateTab`, `Navigate`; fixture
   tests. *Done.*
2. Dialog detection and read-only reporting (never answer); live auth-dialog
   test. *Dialog detection is done (credential and certificate prompts are
   flagged `security` and refused); the live auth-dialog test is not.
   `edge_test.go` only has a `GOUIEDGE_LIVE=1` test that lists the Edge windows.*
3. Actions: click/type/answer non-security dialogs with verification; posted
   first, foreground opt-in. *`AnswerDialog` and the tab/omnibox actions are
   done. Downloads can be enumerated and a warning-blocked item can be kept by
   explicit confirmation and an exact/allowlisted selector; no generic click or
   type.*
4. CLI (`goui edge windows|status|tabs|navigate|activate-tab|dialog|answer-dialog|downloads|keep-download`)
   and MCP tools (`goui_edge_windows|status|tabs|navigate|activate_tab|answer_dialog|downloads|keep_download`),
   with queue resources (`window:<hwnd>`; the navigate, activate-tab and answer-dialog
   tools run in the foreground lane). *Done, without `click` and `type`.*
5. Hybrid dispatcher with edgeai and docs. *The router `edge.Route(action,
   edgeaiAvailable)` exists with tests (page DOM work to edgeai when it is
   available, browser UI and dialogs native) but nothing calls it yet.*

## Non-goals

- Bypassing or answering credential, certificate, passkey or UAC prompts.
  Download warning approval is limited to one explicitly confirmed file
  matching the caller's exact/allowlisted selector.
- Replacing edgeai for DOM automation.
- Reading user secrets from fields or logs.
