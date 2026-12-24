# Plan: stealth (background) control of a Remote Desktop session

Status: probe done for mstsc (section 11). Background typing works with
`-direct -technique focus` while the session is behind another window, and
through the hub too (and so every MCP remote tool): the hub carries the
technique since #79, checked live on 2026-12-22. Steps 1 to 5 of the order
of work are done (step 3 in #88, with the goodbye fix in #87; step 4, the
mode decided at connect, in #90; step 5, the helper's echo, in #91). Step 6,
the technique ladder, is built (#92) and ran live in mstsc on 2026-12-23 (the
Windows App is still to run). The shell commands take `-input` since
#93. The helper is now redeployed from the host with `goui remote update`
(MCP `goui_remote_update`, #96; operations.md), no longer by hand. Step 7,
the decoy probes, is built for rows #10, #11 and #12 (`goui remote
probe-input`, #97) and ran in mstsc on 2026-12-23: #10 and #11 positive (their
gates are in place), #12 clean, and `attach` brings the session to the front
(section 11; decision 6). Step 8, the read side, is built (#94): a locked workstation pauses, and
a minimized session is restored behind the user's windows; the lock and R4
still need a run by hand. Section 12 lists what blocked the work,
sections 13-15 are the design, the order of work and the owner's decisions,
and section 16 is the checklist. Sections 1-10 are the original plan, kept
for the reasoning, with corrections marked.

Implementation status, summary (code checked 2026-12-23): steps 1 to 9 of
section 14 are built and merged, including the ladder guard (#100), the queue
lanes (#101, `internal/mcp/lanes.go`: `goui_queue_submit` tool, background
limit 2) and probe 7b (#102, op `ExecProbeFocus` 0x2F, `cmd/goui/remote_probefocus.go`).
Step 10 is half built: the helper side (`Executor.SetMaxParallel`,
`rdpbridge.DrivesWindows`, #103) is in `cmd/goui/remote.go`; the hub side (a
worker per lane, exclusive per remote target) is not built. Step 11 was
decided by the owner on 2026-12-24 in favour of `background`, not `auto`, as
the default: an empty `-input`/`GOUI_REMOTE_INPUT` never brings the session
forward, and `foreground` or `auto` are opt-in. Open by hand: R4,
the lock run, holding Shift, the Windows App ladder run, 7b's live run, and
decisions 3 to 6 of section 15.

Goal: drive the remote session (keys, text and, if possible, clicks)
without bringing the Remote Desktop window to the foreground, without moving
the user's mouse, and without disturbing whatever the user is doing.

Today `rdpbridge.ConnectHost` deliberately brings the session forward and
types with `SendInput` (`ForegroundTyper`). The RDP client only forwards
keystrokes it receives as real input, and the host clicks the billboard code
with the real mouse before every line. This plan finds out which background
injection paths actually work and builds on the ones that do.

Background mode has two halves, and both must work:

- **Write:** the host's lines reach the helper's billboard without real input.
- **Read:** the host can still see the billboard while the session window is
  not in front. The earlier draft did not cover this half.

## 1. What we already know

| Fact | Source | Consequence |
| --- | --- | --- |
| A posted Enter (`WM_KEYDOWN`/`WM_KEYUP` with a scan code in lParam, `w32.SendKeyBackground`) to `IHWindowClass` reached the remote: the remote warning dialog was dismissed (94% pixel diff). | earlier manual test with `goui key --hwnd <session> --control <IHWindowClass>` | Posted key messages can work. **Not recorded:** whether the session was in front at the time. Re-run it with the session behind another window before relying on it. |
| Posted `WM_CHAR` never reached the remote. | comment in `typeChunks`, [foreground_windows.go](../internal/rdpbridge/foreground_windows.go); the old `KeyTyper` in [optical_windows.go](../internal/rdpbridge/optical_windows.go) is that path | The client builds RDP input from `WM_KEYDOWN` scan codes, not from `WM_CHAR`. Text must go as key messages. `KeyTyper` and `NewWindowsHostTransport` are not used by `ConnectHost`. Delete them or turn them into the new typer. |
| Foreground typing uses `KEYEVENTF_UNICODE` (`w32.SendTextDelay`). | [input.go](../internal/w32/input.go) | Today's lines reach the remote as Unicode events, so they do not depend on the keyboard layout. **Posted scan codes do depend on the layout:** the remote layout decides what a scan code means. |
| Typed lines are uppercase Base32 (`A-Z`, `2-7`), and the knock is `"K " + base32`. The helper now decodes both case-insensitively (PR #65). | [optical.go](../internal/rdpbridge/optical.go) `decodeB32`, [knock.go](../internal/rdpbridge/knock.go) `parseKnock` | A posted letter key without Shift arrives as lowercase and is still decoded. See section 3.1. |
| Capture is `PrintWindow(PW_RENDERFULLCONTENT)`. | `w32.CaptureWindow`, [screenshot.go](../internal/w32/screenshot.go) | Untested while the session is covered, minimized or on another virtual desktop. |
| `Hello` has a `Caps` bitfield. | [codec.go](../internal/rdpbridge/codec.go) | A new helper can advertise background-friendly decoding without a protocol break. |
| Remote jobs run as `jobs.Foreground`: they run alone and drain the queue. **Correction:** nothing sets this. The lane is the caller's `mode` in `goui_queue_submit`, and the default is background for every tool (`submitArgs`, [queue.go](../internal/mcp/queue.go)). | [jobs.go](../internal/jobs/jobs.go) | Background mode is also a throughput gain. Remote jobs could run in the background lane, holding only `window:<session>` exclusively. See 13.9 for the lane rule. |

## 2. How AutoIt does background input (what we can borrow)

AutoIt's `ControlSend` and `ControlClick` are the classic "background" tools.
They work on *controls* (child windows), not on whole apps:

| AutoIt call | What it really does | API |
| --- | --- | --- |
| `ControlSend($h, $text)` | posts key messages to one control | `PostMessage(WM_KEYDOWN)`, `WM_CHAR`, `WM_KEYUP`; `WM_SETFOCUS`/`WM_KILLFOCUS` around them; `AttachThreadInput` + `SetFocus` for controls that check focus |
| `ControlSend($h, "{CTRL}a")` | posts the chord's VK codes | `WM_KEYDOWN(VK_CONTROL)`, `WM_KEYDOWN('A')`, ...; modifier state is *not* updated, so it fakes `WM_SYSKEYDOWN` or uses `SetKeyboardState` |
| `ControlClick($h)` | posts a mouse click | `PostMessage(WM_MOUSEMOVE)`, `WM_LBUTTONDOWN`, `WM_LBUTTONUP` with client coords in lParam; `BM_CLICK` for buttons |
| `ControlGetText` | reads a control | `WM_GETTEXT`/UIA |
| `_SendMessage` | anything | arbitrary `SendMessage/PostMessage` |

The essence: **post the same window messages the OS would deliver**, to the
window that processes them, with the correct lParam (VK, scan code, repeat,
extended flags) and coordinates. This fails when the target uses Raw Input or
DirectInput, or checks the real keyboard state. For the RDP client the scan
code in lParam is the payload, not an optional extra (see section 1).

## 3. Where this maps onto the RDP client

| Window | Class | Role |
| --- | --- | --- |
| session top-level | `TscShellContainerClass` | owns the connection; captured for the uplink |
| input capture | `IHWindowClass` | receives keyboard/mouse, forwards them |
| output painter | `OPContainerClass` / `OPWindowClass` | draws the remote screen |
| UI main | `UIMainClass` | client UI |

Probe both clients, classic `mstsc.exe` and the Windows App (`msrdc.exe`).
Their class names and their behaviour when unfocused may differ.

### 3.1 Case and layout (decide before the probe)

A posted `VK_A` with no Shift arrives as `a`. There are two ways to get the
right text:

- **(Recommended) Case-insensitive helper.** The helper upper-cases each line
  before Base32 decoding, and accepts a lowercase `k` in the knock prefix. The host then
  posts only unshifted letters, digits, space and Enter, so it needs no
  modifier at all. This is a small helper change, but it must ship to the
  remote **before** background mode can knock. The new helper sets a `Caps` bit
  (for example `CapLowerLines`) so the host knows the rest of the session can
  be posted.
- **Post Shift around each letter.** This depends on the client reading posted
  modifier messages rather than `GetKeyState`, which is the riskiest part of
  the probe.

Layout: the scan codes for `A-Z` and `2-7` assume a US-compatible remote
layout. On AZERTY, `A`/`Q` and `Z`/`W` are swapped and the digits need Shift.
The first version supports only a remote layout that the probe verified. A
knock that gets no hello falls back to foreground typing (section 7, `auto`),
so a wrong layout costs time but sends nothing harmful.

### 3.2 Focus inside the remote

Today the host's real click on the code does two things. It gives the
billboard keyboard focus inside the remote, and it gives `IHWindowClass`
local keyboard focus, which `SendInput` needs. Background mode still needs the
first. Options, in order:

1. A posted click on `IHWindowClass` (probe #7), at the code's position mapped
   from session-capture coordinates to `IHWindowClass` client coordinates
   (`MapWindowPoints`; account for smart sizing and DPI scaling).
2. The helper refocuses its own billboard when it goes red, **only** while the
   remote user is idle (`GetLastInputInfo` on the remote). The remote
   foreground lock may refuse this; probe it.
3. Neither works: background mode works only while the billboard keeps focus.
   A red code means `auto` falls back to foreground for that line and
   `background` refuses.

> **Correction.** Option 2 already exists. The helper takes focus back by
> itself (`-keep-focus`, on by default) once the remote has had no input for
> `-focus-idle` (5 s), checking every `-focus-interval` (5 s):
> `keepBillboardFocusedIdle` in [remote.go](../cmd/goui/remote.go). Background
> mode relies on it today. The posted click (option 1) has not been shown to do
> anything while the session is behind. The per-line fallback in option 3 is
> withdrawn. See 13.3.

## 4. Read side: seeing the billboard in the background

| # | Condition | What to check |
| --- | --- | --- |
| R1 | session behind another window | does `PrintWindow(PW_RENDERFULLCONTENT)` return live remote pixels, not black or stale ones? |
| R2 | session partly off-screen | is the off-screen part captured? |
| R3 | session minimized | RDP clients send a Suppress Output PDU when minimized, so the remote stops sending updates and frames freeze. Expected: not usable. The host restores the window without activating it (`SW_SHOWNOACTIVATE`, as `remotedesktop` already does) and puts it at the bottom of the z-order, or refuses. |
| R4 | session on another virtual desktop | live pixels or frozen? |
| R5 | local workstation locked | expected: no capture. Background mode pauses. |

If R1 fails, background mode is not possible at all, whatever the write side
does. Run R1 first.

## 5. What to test (probe matrix)

A `goui remote probe-input` dev command. It reports, for each cell, whether
the input had a remote effect. Axes: technique x target window x input kind x
**session state** (in front / behind another window / restored no-activate)
x **client** (mstsc / Windows App).

Targets: `IHWindowClass`, `TscShellContainerClass`, `OPWindowClass`,
`UIMainClass`.

| # | Technique | Input | Messages |
| --- | --- | --- | --- |
| 1 | PostMessage | Enter | `WM_KEYDOWN(VK_RETURN, lParam=1\|scan<<16)`, `WM_KEYUP` (repeat the known positive with the session behind) |
| 2 | PostMessage | text | `WM_CHAR('h')` per rune. **Known negative**; kept only as a regression row |
| 3 | PostMessage | text (keys) | `WM_KEYDOWN/UP` per VK with the `MapVirtualKey` scan code: lowercase letters, `2-7`, space |
| 3a | PostMessage | uppercase | #3 with posted `VK_SHIFT` down/up around each letter (only needed if 3.1 picks Shift) |
| 4 | PostMessage + focus | Enter/text | `WM_SETFOCUS` before, `WM_KILLFOCUS` after |
| 5 | AttachThreadInput + SetFocus + Post | Enter/text | `AttachThreadInput(self, target)`, `SetFocus(input)`, then #1/#3, detach. Check that this does not activate the window or change the user's focus |
| 6 | SendMessageTimeout | Enter | as #1, synchronous, with a short timeout (never plain `SendMessage`: a hung client would block the host) |
| 7 | PostMessage | mouse move+click | `WM_MOUSEMOVE`, `WM_LBUTTONDOWN`, `WM_LBUTTONUP` in `IHWindowClass` client coords |
| 8 | PostMessage | wheel | `WM_MOUSEWHEEL` (screen coords in lParam) |
| 9 | Clipboard + posted paste | text | set the clipboard, post Ctrl+V, restore the clipboard. Low priority: it overwrites the user's clipboard on both ends and needs a modifier |
| 10 | Modifier bleed | text | hold Ctrl (or Shift) for real in another local app while posting #3. Does the remote see Ctrl+letter? If yes, the host must wait until `GetAsyncKeyState` shows no modifiers before each chunk |
| 11 | User interleave | text | type for real into the session while posting #3: are the two streams mixed character by character? |

Dropped from the earlier draft: "check Raw Input with
`GetRegisteredRawInputDevices`". That call returns only the **calling**
process's registrations, so goui cannot use it to inspect the RDP client.
Raw Input shows up empirically: #7 has no effect while #3 works.

### 5.1 How to verify without doing harm

The probe must not use the link's own typing to read results while the
session is in the background, because that typing brings the session forward.
Use signals that come back over the screen alone:

1. **Knock as the end-to-end test (keyboard rows).** The host posts a knock in
   the background and watches the capture. A hello from the helper proves
   that letters, digits, space, Enter, case and layout all arrived intact. No
   remote app is involved and nothing can execute. This is the main keyboard
   signal.
2. **Notepad readback (diagnosis only, when the knock fails).** Connect in the
   foreground. The helper opens Notepad. The host sends the session to the back
   and posts `"hello stealth 234567"` (no Enter). Then it brings the session
   forward and asks the helper to read Notepad's text through UIA. The
   difference shows case, layout or dropped keys.
3. **Mouse.** As in the earlier draft: the helper starts a disposable WinForms
   window whose button appends `clicked: x,y` to a temp file and reports the
   button's rect. The host posts the click with the session in the
   background, and the helper reads the file afterwards.
4. **Safety.** All remote targets are disposable windows that the helper
   started. No Enter is ever posted unless the billboard code was just seen
   black (section 6).

## 6. Safety model in background mode

Posted messages go to one window handle, so **they cannot land in a local
app**. The local risk that strict mode guards against today (keystrokes going
to Word or Excel, then Ctrl+Z) disappears. The remaining risks are remote:

- **Wrong remote window.** The billboard lost focus inside the remote. The
  existing gates still apply unchanged: a fresh black code before every chunk,
  and a code seen after the last character before Enter (`clearSince`,
  `codeVisible`). These checks are about remote focus and do not depend on how
  the keys were sent.
- **Strict mode** changes meaning. "Session owns the foreground" becomes
  "session not minimized and a capture taken after the last character shows
  the code black". The automatic revert does **not** carry over. A posted
  Ctrl+Z would go to an unknown remote window. On a mid-line red code the host
  stops, logs the fact, and leaves the line unended. The earlier draft said
  "Ctrl+Z posted to the session or the local app"; that is withdrawn.
- **User in the session.** If the session is in front and there was real
  input in the last few seconds (`GetLastInputInfo`), the host waits, as if
  paused (#11).
- **Modifier bleed.** No chunk is posted while a real modifier is held (#10).
- **Lock screen and credential prompts.** Unchanged: no input unless the code
  is visible. The pause hotkey (Scroll Lock, `emergencyStop` in
  [remote.go](../cmd/goui/remote.go)) still stops everything.
- **Audit.** Background mode removes the property that "the user sees it
  happen". Record the input mode of every typed line in the audit log
  (`internal/audit`), and get the owner's approval before `auto` becomes the
  default, as was done for disktalk (plan-powershell-helper.md section 13).

## 7. Expected outcome and decision points

- **R1 decides everything.** If a covered session cannot be captured, the plan
  stops at "background is impossible; minimise disruption in foreground mode
  instead".
- Keyboard: #1 is likely; #3 is likely if #1 works with the session behind.
  #2 is known to fail.
- Mouse (#7-#8) is uncertain. If it fails, section 3.2 option 2 or 3 applies.
- Chords with real modifiers may fail because the client reads `GetKeyState`.
  Section 3.1 avoids needing them for the link. Remote app chords
  (`goui remote act` key with a modifier) run on the helper's side anyway.

## 8. Implementation stages (only after the probe answers)

0. **Helper first:** case-insensitive line and knock decoding, plus the
   `Caps` bit. Ship it to the remote, then wait until the deployed helper
   reports it. This is useful even if nothing else lands.
1. **Factor out the watcher.** Code sighting (`look`, `SetCode`, `SetTint`,
   `codeVisible`, `clearSince`, `waitFocused`) does not depend on the input
   method. Move it out of `ForegroundTyper` into a shared type, and keep only
   `Bring`, `clickCode` and `SendInput` in the foreground typer.
2. **`BackgroundTyper`** in `internal/rdpbridge`: the same `LineWriter` plus
   hook surface (`TypeLine`, `SetCode`, `SetTint`, `Restore`, `waitCode`).
   `ConnectHost` takes an interface instead of constructing `ForegroundTyper`
   itself, and skips `Bring` in background mode. Remove the dead `KeyTyper` /
   `NewWindowsHostTransport`.
3. **Mode selection:** `-input background|auto|foreground` and a scoped env
   var, `GOUI_REMOTE_INPUT` rather than `GOUI_INPUT_MODE`, because
   `internal/inputmode` covers every app, not only the remote host.
   `auto` knocks in the background. If no hello arrives within a short
   timeout, it falls back to foreground for the whole connection.
   **Withdrawn:** "later lines fall back one at a time when the code is red".
   A fallback in the middle of a command brings the session forward while a
   local foreground job may be running, which breaks the lane rule (13.9).
   The mode is decided once, at connect (13.2).
   Default: `background` since 2026-12-24 (owner decision; it was
   `foreground` until then).
4. **Queue:** in background mode remote jobs leave `jobs.Foreground` and run
   in the background lane with `window:<session>` and `session:<sid>`
   exclusive.
5. **Mouse clicks:** only if #7 succeeds. Otherwise document that clicks need
   the foreground.
6. **Metrics and docs:** `Stats` counters for lines per mode and fallbacks,
   shown on the dashboard. [input-modes.md](input-modes.md) "remote host" rows
   get the measured mode per command.
7. **Tests:** pure policy tests for the background strict decision (like
   `strictEnterAction`). A live test that posts to a local `Billboard` (the
   existing live tests pass `bb.HWND()` as session and input). This proves the
   typer, not the RDP client, so the probe's real-session result stays the
   acceptance test.

## 9. Non-goals

- Bypassing the RDP client's security prompts.
- Raw Input or virtual-channel emulation. If the probe says Raw Input, we stop
  at "keys work, mouse does not".
- Any input into a remote lock screen or credential prompt.
- Using the redirected drive ([plan-disktalk.md](plan-disktalk.md)) as the
  host-to-helper control channel. It is fully background, but its latency of
  seconds to minutes per operation makes it unfit for the knock and acks.
  Revisit it only if the keyboard probe fails completely.

## 10. Open questions

- Was the session in front during the original Enter test? (Re-run #1.)
  **Answered** (section 11): plain posts work only in front.
- Which remote keyboard layouts must be supported on day one?
  **Now measurable** on every connect with the key echo (13.4). The decision
  left is in section 15.
- Is it acceptable for the helper to take remote focus by itself when the
  remote user is idle (section 3.2 option 2)?
  **Already the default** (`-keep-focus`, `-focus-idle 5s`).
- Should `auto` ever become the default, and who signs it off? Still open
  (section 15).

## 11. Probe results (live, mstsc session)

Recorded on 2026-12-22 against the mstsc session to 192.168.245.129 with the
helper running inside, using `goui remote ping -input background` (the posted
typer) and the hub log.

| Row | Condition | Result | Evidence |
| --- | --- | --- | --- |
| R1 | session behind another window | **works**: the billboard code was captured and decoded while the session was not foreground | hub log: code box (1360,499)-(1744,883), focus checks passed |
| #1/#3/#7 | posted click + posted keys (scan codes), session **behind** | **fails**: the knock was posted (28 chars) but no hello arrived | `connect to helper: context deadline exceeded` |
| #1/#3/#7 | same, session **in front** (activated first) | **works**: the helper answered | `{"reply":"pong","session":1842648}`, connect 3.4 s |

What this means:

- The read half works in background mode (R1), as hoped.
- Posted key messages and the posted click are accepted and forwarded by the
  client when the session is the foreground window, so the mechanism is sound
  and the helper's lower-case decoding works end to end.
- The remaining problem is focus/routing while the session is behind. Next
  rows: #4 (WM_SETFOCUS), #5 (AttachThreadInput + SetFocus), #6
  (SendMessageTimeout), and checking whether IHWindowClass gets keyboard focus
  while the session is inactive.

### Follow-up probe: focus techniques while the session is behind

Same mstsc session, session behind the terminal/VS Code (the foreground window
was verified to stay on another app afterwards - none of these techniques
stole it). Command: `goui remote ping -direct -hwnd <session> -input
background -technique <t> -timeout 45s`.

| Technique | Delivery | Result |
| --- | --- | --- |
| `post` | plain `PostMessage` | **fails** (no helper answer) |
| `focus` | `WM_SETFOCUS` before / `WM_KILLFOCUS` after the posted keys | **works** (`pong`) |
| `attach` | `AttachThreadInput` + `SetFocus`, then posted keys | **works** (`pong`) |
| `sendtimeout` | synchronous `SendMessageTimeout` (1 s, abort if hung) | **works** (`pong`) |

Conclusion: background delivery while the session is behind is possible. The
default for background mode is `focus` (least invasive: no thread attach, no
synchronous send that could hang). `attach` is kept as a fallback technique;
`sendtimeout` is the last resort.

Revised 2026-12-23: in the decoy probes (below), `attach` brought the session
to the front, and `sendtimeout` did not deliver a probe line.

### Remaining probe rows

| Row | Technique | Status | Reason |
| --- | --- | --- | --- |
| #2 | `WM_CHAR` per rune | **run, negative** (as expected) | `-technique char` while behind: no helper answer. Key messages stay the only text path. |
| #8 | posted wheel | not run, **not needed** | the link only types. Revisit only if a background `remote act` scroll is wanted |
| #9 | clipboard paste | **dropped** | overwrites the user's clipboard on both ends; key messages work |
| #10 | modifier bleed | **run 2026-12-23, positive** | with a decoy window and Shift only (13.7); decoy probes, below |
| #11 | user interleave | **run 2026-12-23, positive** | same decoy approach (13.7); decoy probes, below |
| #12 | local capture (new) | **run 2026-12-23, clean** | the client does not take the user's local keys (13.7); decoy probes, below |
| 7b | posted click while red (new) | not run | decides whether background mode ever clicks (13.3) |

### Live check through the hub (2026-12-22, after #84 and #85)

Same mstsc session (window 1842648), with a hub started from a build of
`main` that includes #85, and `goui remote ping` without `-direct`.

| Check | Result | Evidence |
| --- | --- | --- |
| foreground | **works**: `pong`, connect 3.2 s | hub log: `click code` before every line |
| background, session behind (VS Code in front, checked right before) | **works**: `pong`, connect 2.8 s | the foreground window sampled every 100 ms for 26 s, through the ping and the hub's goodbye: the session was in front in 0 of 237 samples. Hub log: only `posted click`, no real click and no bring |
| live tests (`GOUI_OPTICAL_LIVE=1`) on #85 | **pass**: loopback, billboard buttons, hub | the foreground delivery through the new `lineTyper` |

A first background attempt was not counted. The session had come forward
5 s before it, so it ran with the session in front. The hub log showed why,
and it is a finding of its own:

- **The foreground goodbye takes the foreground later.** When the hub's reuse
  window (`-reuse`, 15 s) runs out after a foreground command, the hub closes
  the session and types the goodbye the foreground way: it brings the session
  forward and clicks with the real mouse, 15 s after the user got their
  window back. If the window the user had is gone by then, focus is not
  given back and the session stays in front. Proposed fix: type the goodbye
  with posted input whenever the helper decodes lower-case lines
  (`HelloCapLowerLines`, every helper since #65). It is the one line the hub
  types while no command runs, so nothing is lost by not taking the
  foreground for it. **Fixed** in #87.

### Live check after #87 and #88 (2026-12-22)

Same session and procedure, with a build of both PRs together, before they
were merged.

| Check | Result | Evidence |
| --- | --- | --- |
| background, session behind, no posted click (#88) | **works**: `pong`, connect 2.9 s | session in front in 0 of 238 samples over 26 s, through the goodbye. Hub log: no `posted click` line any more; the focus checks passed on the helper's own focus |
| foreground ping, then the goodbye (#87) | **works**: `pong`, connect 3.0 s | session in front only while the ping ran; after it returned, in 0 of 236 samples over 26 s, through the goodbye. Hub log: `the session is behind; typing the goodbye with posted input, so it stays there`, then `goodbye sent` (acknowledged) |

Not run live: holding Shift during a background ping (it needs a person on
the keyboard; goui does not press real modifiers), and a yellow code during
a background line (the hub runs one command at a time, so a second command
cannot meet a busy helper). Unit tests cover both gates.

### Live check of #90 (2026-12-22)

Same session and procedure, with a build of #90.

| Check | Result | Evidence |
| --- | --- | --- |
| `auto -technique post`, session behind (a forced background failure) | **falls back**: `pong` in 15.7 s, connect 12.1 s | hub log: `background input failed at the hello step (... no hello within 8s ...); connecting in the foreground`. The session came forward at +8.9 s, for the foreground connect. Status line: `new session (foreground input: background failed at the hello step)`. After the ping, the session was in front in 0 of 222 samples, through the goodbye |
| background ping, session behind | **works**: `pong`, connect 2.7 s | `(background input)`; session in front in 0 of 238 samples over 26 s |
| foreground ping | **works**: `pong`, connect 3.2 s | `(foreground input)` |
| live tests (`GOUI_OPTICAL_LIVE=1`): billboard buttons, optical loopback, hub, busy light | **pass** | through the new `ConnectHost` options |

The first run of the forced failure found a gap in #87: the fallback session
kept the requested technique, `post`, so its posted goodbye went out as
plain posts behind the session and was never acknowledged (the helper
ends such a session by its own timeout). Fixed in #90: a foreground session
posts its goodbye with `focus`, and the re-run showed `goodbye sent`.

Not run live: auto against a locked remote (the code is not seen, so auto
fails without taking the window). `connectStepAction` covers it.

### Decoy probes (2026-12-23, step 7)

Same mstsc session (mstsc.exe 10.0.26100.10248), helper build 7c255690,
Caps Lock off, the session behind VS Code. Command: `goui remote
probe-input -hwnd <session> -json`, from a build of #97. The run took 12 s,
and the user's window was in front again afterwards. `TestLiveDecoyRows` on
goui's own windows gave the same three verdicts.

| Row | Technique | Result | Evidence |
| --- | --- | --- | --- |
| baseline | `focus` | **delivers** | the probe line came back whole |
| baseline | `sendtimeout` | **not delivered** | no echo within 1.5 s, though it answered a ping on 2026-12-22 (above). Not yet explained |
| baseline | `attach` | **brings the session to the front** | its `SetFocus` activates the session's top-level window. The first run stopped there, and the session stayed in front for about 15 s, until `goui activate` gave the user's window back. Fixed in #97: such a technique is reported (`takes_foreground`) and left out, and the user's window is given back at once |
| #10 modifier bleed | `focus` | **positive**: every posted key was shifted | `xjlili abcdefghijklmnopqrstuvwxyz234567` came back as `XJLILI ABCDEFGHIJKLMNOPQRSTUVWXYZ@#$%^&` |
| #12 local capture | `focus` | **clean** | the decoy got all of `abc123`; the echo was exactly the probe line |
| #11 remote interleave | plain post (session in front) | **positive**: the streams mix | `decoy` typed from 80 ms into the line: `xjlgfx abdcdefgehijklcmnopqorstuvywxyz234567` |

What this means:

- **#10:** mstsc combines the real Shift with posted keys; Ctrl, Alt and Win
  are presumed to do the same. The per-key modifier check (13.8,
  `ErrModifierHeld`) is therefore required. It is in place since #88.
- **#11:** real keys typed into the session while a line is posted land
  inside the line. The in-front gate (no posting while the session is in
  front and the keyboard or mouse was used in the last 2 s, 13.8) is
  therefore required. It is in place since #88.
- **#12:** clean. `focus` does not take the user's local keys while it tells
  the client it has focus, so it stays the first rung, with no extra idle
  wait.
- **`attach`** is not a background technique in mstsc. The ladder (13.5)
  still tries it after `focus`: if `focus` ever failed, a connect would bring
  the session forward and leave it there. Decision 6 in section 15.
- **`sendtimeout`** did not deliver, so `focus` is the only technique seen
  working behind the session in this run.

## 12. Why we are stuck

The probe proved the mechanism. What was built around it works only under the
probe's conditions: `-direct`, an idle helper, a black code. In order of
impact:

**B1. The technique never reaches the hub.** `hubRequest`
([hub.go](../cmd/goui/hub.go)) carries `Posted` and `Strict`, not the
technique. The hub is its own process (`startHub` runs `goui remote hub`), and
only the CLI process calls `SetInputTechnique` (`-technique` in
[remote.go](../cmd/goui/remote.go)). The hub keeps the zero value,
`InputPost`: the one technique that fails behind the session. So every command
through the hub, and every MCP remote tool, posts plain messages and gets no
answer while the session is behind. The old checklist item "hub carries
posted/strict/technique" was wrong about the technique. Fix: 13.1.
**Fixed** in #79.

**B2. `auto` cannot fall back quickly or reliably.**

- It has no hello timeout of its own. A knock that goes nowhere waits for the
  whole command timeout (60 s in `auto`), and only then does the CLI run the
  command again in the foreground: about two minutes in the worst case.
- With `-direct` it never falls back. `Link.Receive` returns `ctx.Err()`,
  `ConnectHost` wraps it (`connect to helper: %w`), and
  `canFallBackToForeground` rejects `context.DeadlineExceeded` before
  anything else.
- Through the hub the error arrives as a plain string, so substring rules
  decide. `"billboard"` also matches `ErrBillboardNotVisible` (remote locked
  or signed out), where the foreground cannot help and only takes the user's
  window.

Fix: decide the mode inside `ConnectHost`, before any command exists (13.2).
**Fixed** in #90.

**B3. Background focus handling is the foreground one with the click
swapped.**

- `typeLine` posts a click on every line. `postClick` posts plain messages,
  without the technique's `WM_SETFOCUS`, so behind the session it is most
  likely dropped like a plain-posted key.
- Nothing waits for black after that click. The first-piece gate
  (`postedFirstPieceGate`) refuses the line on any red or yellow sighting
  after the line starts. A yellow code (helper busy) is refused at once,
  where the foreground waits up to `busyWait` (150 s). The link then retries
  every 300 ms (`retryBackoff`) until the send deadline: 8 s on a reused hub
  session (`SendTimeout`), after which the hub counts the command as not
  delivered and reconnects, typing a new knock at a helper that is still
  busy. A long helper task can fail a background command that the foreground
  would have waited out.
- It works today because the helper takes focus back by itself (3.2
  correction), not because of the click.

Fix: 13.3. **Fixed** in #88.

**B4. The hub reuses a session across input modes.** The reuse key in
`ensure` is window, module, quiet zone, resistance and key generation. A
session opened in the foreground and reused for a background job skips the
`HelperSupportsLowerLines` check, which runs only at connect. The typer reads
the global `PostedInput()` per line, so one session changes mode between jobs
without anything deciding it. Fix: 13.1 and 13.6. The reuse key is
**fixed** in #84; the mode fixed in the typer comes with 13.6.

**B5. No signal tells the failures apart.** The knock is the only test.
"Keys not delivered", "wrong layout" and "helper busy with another session"
all look the same: no hello. Rows #10 and #11 were parked because they seemed
to need the user's hands. Fix: 13.4 and 13.7.

**B6. The `attach` technique is fragile.** `w32.FocusWindow` attaches the
calling OS thread without `runtime.LockOSThread`, so the goroutine can move to
another thread while attached. Its `SetFocus` is a synchronous cross-thread
call that blocks if the client hangs: the risk `sendtimeout` exists to avoid.
Fix it before it joins the ladder (13.5). **Fixed** in #81.

**B7. Watcher and typer are one struct.** Sighting, focus waiting and line
pacing all live in `ForegroundTyper`, with seven `PostedInput()` branches in
`TypeLine`, `typeLine` and `typeChunks`. Each fix above would add more. Fix:
13.6, first, because the others land on it. **Fixed** in #85.

## 13. Design for the remaining work

### 13.1 Input settings travel with each request

- `hubRequest` gets `Input` (`foreground`, `background`, `auto`) and
  `Technique` (empty for the ladder, or `post`, `focus`, `attach`,
  `sendtimeout`). The hub keeps reading `Posted` for one release, so an older
  CLI still works with a newer hub.
- The hub hands both to `ConnectHost` as options (13.2), not through package
  globals. `SetPostedInput` and `SetInputTechnique` go away. `SetStrict` can
  stay: the hub runs one job at a time.
- The session reuse key adds the requested input mode and technique.
  Changing mode costs one reconnect (about 3 s), which is rare.
- The package default technique becomes `focus`, so a process that forgets to
  set it gets the measured-good path, not the failing one.
- A small pure function, `hostOptionsFromRequest(req)`, with a JSON
  round-trip test: the "hub propagation test" of the old checklist.

### 13.2 Decide the mode once, at connect

```go
type InputMode int // InputForeground, InputBackground, InputAuto

type HostOptions struct {
    Input     InputMode
    Technique InputTechnique // TechniqueAuto: run the ladder (13.5)
    HelloWait time.Duration  // background knock: how long to wait for the hello
}

func ConnectHost(ctx context.Context, session, input uintptr, key []byte,
    p visualcode.Params, o HostOptions) (*HostSession, error)
```

For `background` and `auto`, `ConnectHost` runs these steps before the knock
is typed. Each step passes or decides the outcome:

| Step | Check | `background` if it fails | `auto` if it fails |
| --- | --- | --- | --- |
| 1 | Preflight: session not minimized (R3), local workstation not locked (R5), `validInputTarget` | error | foreground |
| 2 | Code seen within 8 s (`waitCode`, read only) | `ErrBillboardNotVisible` | `ErrBillboardNotVisible`. No fallback: the foreground cannot fix a locked or signed-out remote |
| 3 | Code black within 12 s (13.3); yellow waits up to `busyWait` | `ErrBillboardNotFocused` or `ErrBillboardBusy` | foreground |
| 4 | Echo check, when the idle code offers it (13.4): the layout matches and a technique delivers (13.5) | error naming the layout, or "no technique delivered" | foreground |
| 5 | Knock with the chosen technique; hello within `HelloWait` | `connect to helper: no hello (background)` | foreground: new connection ID, new knock |
| 6 | Hello has `HelloCapLowerLines` (reachable only when Caps Lock made the knock upper case) | error: deploy the helper | foreground |

- `HelloWait` defaults to 8 s when step 2 saw the idle code (connect measured
  3.4 s), and to 15 s when the helper was showing another session's frames:
  it holds a knock until that session has been quiet for `knockIdleAfter`
  (10 s).
- Falling back at step 5 is safe because no command exists yet. If the
  background knock did arrive late, the foreground knock replaces it (the
  helper takes the latest knock). The cost is time, never a second execution.
- The session records the outcome, `sess.InputMode()` and `sess.Technique()`,
  for the hub key, the dashboard and the audit log.
- The table is a pure function, `connectStepAction(mode, step, ok)`, tested
  like `strictEnterAction`.
- Delete the CLI's re-run (`mode == "auto"` in `remote.go`) and
  `canFallBackToForeground`. Count fallbacks in `ConnectHost` per step
  (`type.mode.fallback.hello`, `.focus`, ...).

**As built (#90), with 13.1.**

- `HostOptions` has `Input`, `Technique` and `HelloWait`; the zero value is
  foreground with `focus`. `InputTechnique` moved to an untagged file, with
  `focus` as its zero value (since #92 the zero value is `auto`, 13.5). The
  process globals for the mode and the technique are gone; `SetStrict`
  stays.
- `ConnectHost` runs one attempt per mode (`connectOnce`), each with a new
  connection ID. Steps 1, 2, 3, 5 and 6 are as in the table. Step 4 (echo)
  came with step 6 of the order of work, the ladder (#92; 13.5, as built).
  The local lock check came with step 8 (#94): `connectOnce` waits while
  the workstation is locked before step 1, and step 1 restores a minimized
  session behind the user's windows instead of refusing it.
- Departure: a busy (yellow) helper at step 3 does not make auto fall back.
  The foreground would only take the user's window to wait on the same
  task.
- The hello wait is 8 s when the watcher's last sighting was the helper's
  idle code (`helperIdle`), else 15 s.
- The session reports `InputMode()` (what it settled on) and `Fallback()`
  (the step, if auto fell back), and since #92 `Technique()`. The hub reply
  carries them, and the status line
  prints them: `new session (foreground input: background failed at the
  hello step)`.
- `hubRequest` has `Input`. The hub reads `Posted` only when `Input` is
  missing (an older CLI), and the CLI still sets `Posted` for an older hub,
  where auto then runs as background without the fallback. The reuse key
  uses the requested mode, so an auto session that fell back is reused as
  it is.
- A foreground session posts its goodbye with `focus`, whatever technique
  was requested (`sessionTechnique`): the live check found the fallback
  session's goodbye going out as plain posts.
- Not covered in #90: the shell commands (`sql`, `ps`, `az`, `adf`, `job`,
  ...) had no `-input` and ignored `GOUI_REMOTE_INPUT`, so they, and the MCP
  tools on them, always ran in the foreground. Fixed in #93: `addInputFlags`
  registers `-input` and `-technique` for every remote command, and an
  unknown value, from the flag or the environment, is refused before
  anything connects. They had no `-strict` or `-code-resistance` either, so
  `GOUI_STRICT` and `GOUI_CODE_RESISTANCE` did not reach them (not part of
  this plan). Fixed separately: `addLinkFlags` registers both for every
  remote command, and an unknown resistance is refused before anything
  connects.

### 13.3 Focus in background mode: wait, do not click

- No click on every line. In the foreground the click also gives the input
  window local keyboard focus for `SendInput`. Posted keys go straight to the
  window and do not need it.
- Before a line: black, type. Red: wait up to 12 s for black. The helper
  takes focus back once the remote has been idle for `-focus-idle` (5 s),
  checking every `-focus-interval` (5 s), so 12 s covers one cycle plus a
  capture. Posted keys count as remote input and restart that idle clock: one
  more reason never to type into a red code. Yellow: wait up to `busyWait`,
  as the foreground does.
- Still red after 12 s: someone is using the remote. The line is refused
  (retryable). If it stays red, the command fails with
  `ErrBillboardNotFocused`. There is no fallback in the middle of a command.
- `postedFirstPieceGate` stays: no blind leading Enter. It no longer runs
  right after a click, so a red sighting there means focus really moved.
- The posted click survives only if probe 7b passes. In 7b, a probe-only
  helper op suspends the helper's focus retake for 15 s and focuses a
  disposable window (red code). The host posts the click wrapped in the
  technique (`WM_SETFOCUS` ... `WM_KILLFOCUS`). Pass: the code turns black
  within 2 s, and the wait above then clicks once after 1.5 s of red. Fail:
  delete `postClickCode`.

**As built (#88), with 13.8 items 1-3.**

- `postedDelivery.focus` is `waitBlack` with no `onRed` hook: 12 s for red,
  `busyWait` for yellow. Typing no longer calls `postClickCode`; it stays
  until 7b decides.
- This relies on the helper's own focus retake. A helper started with
  `-keep-focus=false` never turns black again in background mode once it
  loses focus; the line is refused and the command fails.
- `beforePiece` is the new hook on `lineDelivery`, run before the focus
  checks of every piece (the foreground's does nothing). The background one
  waits up to 2 s for released modifiers (`ErrModifierHeld`) and, with the
  session in front, up to 10 s for 2 s without local input
  (`ErrLocalInputActive`). Both are retryable, like the billboard refusals
  (`refusedForNow` in `gates.go`).
- `postTextKeys` checks `w32.AnyModifierHeld` before every key, and posts
  plain messages while the session is in front (`postedTechniqueFor`).
- After a gate that waited, a piece needs a code sighting taken since.
- The goodbye of a foreground session is posted while the session is behind
  (#87, `postLine` and `HostSession.OnBeforeBye`).

**As built (7b, 2026-12-23; not yet run).**

- Helper: the op `probe-focus` (`ExecProbeFocus`, 0x2F; argument: whole
  seconds, at most 15). It holds `keepBillboardFocusedIdle`'s retake back
  (`focusHoldUntil`) and gives focus to a small goui window in the middle of
  the remote screen, away from the billboard's corner. The window closes
  itself when the hold ends, and the billboard takes focus back as usual. It
  touches no other window. An older helper refuses the op, and the row is
  skipped with "update it with goui remote update".
- Host: `goui remote probe-input -rows 7b` (only by name; `all` stays 10, 11,
  12, which need no link key). It connects in the background with the first
  `-techniques` entry (default `focus`), calls `probe-focus 15`, waits until
  the code has been red for 1.5 s, and posts one click on it
  (`postClickCode`, now wrapped in `WM_SETFOCUS` ... `WM_KILLFOCUS` for
  `focus`, as keys are). **works**: black within 2 s with the session still
  behind. **fails**: still red, or the session came to the front (the user's
  window is given back). Then it waits up to 30 s for the code to be black
  again, and the session's goodbye is typed.
- To run, after a helper update (`goui remote update`), with no one using
  the remote for about 30 s: `goui remote probe-input -rows 7b -json`.
  Nothing comes to the front locally. Then: works, keep `postClickCode` and
  decide whether `waitBlack` may click once after 1.5 s of red (13.3);
  fails, delete `postClickCode`.
- **An unplanned contact with the session (2026-12-23, 02:20, local test
  run).** `TestProbeInputRefusesBadOptionsFirst` used `-rows 7b` as its
  example of a wrong row. Once 7b was valid, `go test ./...` ran
  `probe-input -rows 7b` for real against the open session. What reached it:
  one direct connection with background input (knock and hello typed into the
  helper's billboard), one `probe-focus` call, which the installed helper does
  not know, so the row ended "skipped" before any click, and the goodbye. The
  user's window stayed in front. The hub had stopped at 01:24, so no hub
  session was cut. No key reached any other window. Fixed on this branch: the
  test now uses `7c`. Also `cmd/goui/nolive_test.go` swaps `findSession` (the
  one way every command reaches a session) for a refusal in every test unless
  `GOUI_OPTICAL_LIVE=1`, the switch all live tests already need.
  `TestNoTestReachesASession` checks this. The full suite now prints no
  `host:` line.

### 13.4 Key echo on the helper's idle code

The host needs a signal faster and more specific than "hello or no hello".
The helper can give one without a protocol change:

- While it waits for a knock, an old helper shows the idle code with payload
  `idle`. A new helper shows `idle\x01<echo>`. `<echo>` is the partial line
  typed so far, but **only** when it starts with the probe prefix `xj` (any
  case), and at most 48 bytes; otherwise it is empty. `idle\x01` alone tells
  the host "this helper echoes" before anything is typed.
- `x` and `j` sit on the same keys in the US, UK, AZERTY, QWERTZ and Nordic
  layouts. The prefix arrives intact even on a layout we do not support, so
  the host can tell "wrong layout" from "nothing arrived".
- Only probe lines are echoed. Anything else typed into the billboard (a
  password typed into the wrong window, say) never appears in the code.
- The idle code is redrawn at most every 50 ms, and only while idle. During a
  session the billboard shows link frames, as today.
- Billboard: `Partial()` (a copy under the lock: `linebuf` is UI-thread only
  today) and a change notification. `ServeHelper` starts the echo before
  `waitKnock` and stops it when the knock arrives.
- Host: `look()` already decodes the payload (`DecodeNear` returns it). The
  watcher records `idle`, `echoes` and `echo` when the header is `Seq 0,
  Total 1` and the payload starts with `idle`.
- The host sends a probe line with `postTextKeys` directly, after a fresh
  black sighting and with the gates of 13.8, and never with a trailing
  Enter. The knock's leading Enter ends it, and the helper skips it as a garbled line
  (`helperOptical.ReadFrame`).

The probe line is `xj`, a 4-letter nonce from layout-invariant letters, a
space, and `abcdefghijklmnopqrstuvwxyz234567`: every symbol the link types.

| Echo within 1.5 s | Meaning |
| --- | --- |
| equal, ignoring case | delivered; the layout covers every Base32 symbol, `k` and space |
| prefix and nonce right, alphabet differs | delivered; layout not supported. Log the keys that differ |
| equal, all upper case | Caps Lock is on. Fine: the helper decodes either case |
| prefix and nonce right, then cut short | incomplete: keys were lost after the start (added when built) |
| nothing | not delivered with this technique |

As built (#91):

- Helper: `echoIdle` in `remote_windows.go` replaces `showIdle`. It draws
  `idle\x01<echo>` before `waitKnock`, redraws 50 ms after a change and only
  when the shown echo changed, and its `stop` returns only once nothing more
  will be drawn, so the session's first frame is never overwritten. The
  billboard publishes its partial line (`Partial`, `PartialChanged`) from
  the UI thread.
- `echo.go` (untagged): `idleEcho` shows only lines that start with `xj` in
  any case, cut to 48 bytes without splitting a character (`cutBytes`);
  `parseIdlePayload`; `newProbeLine`; `classifyEcho`, which returns
  `delivered`, `caps lock`, `layout` (with the keys that differ, as
  `want>got`), `incomplete` or `none`.
- Host: the watcher records `idle`, `echoes` and `echo` from a `Seq 0,
  Total 1` code. `helperEchoes()` says the helper offers the echo;
  `waitEcho(ctx, probe, timeout)` polls every 20 ms until the echo is
  complete or the time is up.
- Not sent at connect in #91. Step 6 (#92) sends it from `connectOnce`
  (step 4 of the connect table), because the ladder is the first thing that
  acts on the result.
- A probe needs an Enter before it, to end whatever an earlier attempt left
  in the billboard's line, and none after it. Step 6 sends `"\n" + probe`;
  the knock's own leading Enter then ends the probe, and the helper skips
  that line as garbled.
- `postKeys` is `postTextKeys` without the session-target check, for the
  live test, which posts into a goui-owned `Billboard` window.
- Tests: payload round trip and capacity, probe alphabet, classification
  (including an AZERTY row that must report `2>é`), the watcher reading the
  echo, `waitEcho`. `TestLiveIdleEcho` (`GOUI_OPTICAL_LIVE=1`) opens a local
  billboard, posts a probe with `post` and reads the whole echo in 380-410 ms
  (five runs), then posts `hunter2` and sees the echo stay empty.
- An old helper shows plain `idle`: `helperEchoes()` is false and the host
  goes on as before. The helper in the RDP session has to be redeployed to
  echo.

### 13.5 Technique ladder

- Order: the technique remembered for this client, then `focus`, `attach`,
  `sendtimeout`. `post` and `char` are never tried: `post` fails behind, and
  `char` never reaches RDP.
- Each rung is one probe line and up to 1.5 s for the echo. Worst case 4.5 s,
  once per client; usually under 1 s.
- Remember the first rung that echoes, keyed by client executable and file
  version (for example `mstsc.exe 10.0.26100.1`), in the hub's memory. Add a
  file cache (`%LOCALAPPDATA%\goui\remote-input.json`) only if the stats show
  the ladder costs real time.
- An explicit `-technique` skips the ladder but still sends one probe line,
  for the layout check.
- A helper without echo: no ladder. Use the remembered technique or `focus`,
  and let the knock (step 5) decide.
- While the session is the foreground window, the technique is bypassed.
  Plain posts work in front (section 11), and a posted `WM_KILLFOCUS` would
  take focus from under a user typing into the session.
- `attach` fixes (B6), before it joins the ladder: `runtime.LockOSThread` for
  the attached span, and first a `SendMessageTimeout(WM_NULL)` ping with 1 s.
  A client that does not answer is not attached to.

As built (#92):

- `InputTechniqueAuto` (`auto`) is the zero value of `InputTechnique` and
  the default of `-technique`. It is a request only: `postedTechniqueFor`
  and `postKeys` treat it as `focus` if it ever reaches them. An empty
  technique in a hub request (a CLI from before #79) means `auto`; a CLI
  from #79 to #91 always sent one, `focus` unless told otherwise, so it keeps
  its explicit `focus` and gets one probe for the layout.
- `ladder.go` (untagged, pure): `ladderRungs`, `startTechnique` (no probe:
  the one asked for, else the remembered one, else `focus`), the process's
  `techniqueMemory`, `runLadder` with a `probeAttempt`, `LayoutError`
  (`errors.Is` `ErrKeyboardLayout`, with the keys that differ and a guess:
  AZERTY or QWERTZ) and `ErrNoTechnique`, which lists each rung tried and
  what its probe showed.
- In `connectOnce`, step 4 runs after the black code (step 3) when the
  watcher's last sighting was an echoing idle code. A failure there is
  `stepEcho`: background fails; auto connects in the foreground, which types
  characters with `SendInput` and so does not care about the layout.
- `lineTyper.probe` sets the rung's technique, posts `"\n" + probe` with
  `typeProbe` (`typeChunks` without the Enter piece: same gates, fresh black
  sightings, leading Enter) and waits `probeEchoWait`, 1.5 s, for the echo.
  Each rung gets a new probe line, so a late echo of an earlier one is never
  taken for the current one.
- Stops early: a layout error (the layout does not change with the
  technique); a refusal or a lost code (the attempt's own error, at
  `stepEcho`, like the knock's at `stepHello`); and a probe sent with the
  session in front, where every technique posts plainly. A probe delivered
  in front is used but not remembered (`Measured` false).
- Memory: `remoteClient(input)` is the client's executable and file version
  (`w32.ProcessPath`, `w32.FileVersion`), `mstsc.exe 10.0.26100.1` say. Only
  an `auto` ladder remembers, only a measured rung, and only in this process:
  the hub's, or one `-direct` command's. No file cache (as planned).
- The session reports `Technique()`; the hub reply carries it for background
  sessions, and the status line prints `(background input, attach)`. The
  hub's reuse key uses the requested technique, so `bg-auto`.
- Counters: `connect.echo` (time), `type.probes`.
- Tests: rung order with and without memory, start technique, memory per
  client version, layout guess and error, the ladder against fake probes
  (first and later rungs, lost keys, Caps Lock, layout, nothing, refusal,
  session in front, a late echo of an earlier probe, a cancelled context).
  `TestLiveLadder` (`GOUI_OPTICAL_LIVE=1`) runs the ladder against a local
  billboard whose first rung drops all keys after the first 10: it waits the
  full 1.5 s, says "keys lost", and the next rung's whole echo is read 52 ms
  after it was posted; 2.0 s in all.
- Not yet run against a session: the helper in it must be redeployed first.
  With an old helper the connect is as before: no probe, `focus` or the
  remembered technique, and the knock decides.

**Guard (2026-12-23).** A rung
whose probe line brings the session to the front by itself (it was behind
before the line, in front after) is not a background technique:
`lineTyper.probe` gives the user's window back at once (`giveForegroundBack`,
`ActivateWithoutKeys`) and answers `errTookFront`; `runLadder` logs it, counts
`type.probe.tookfront`, names it in the failure ("attach: brought the session
to the front") and goes on to the next rung. It is never remembered. This
protects every rung (a remembered or asked-for technique too), whatever
decision 6 says about `attach`'s place in the order; the order is unchanged.
`goui remote probe-input` uses the same answer for its `takes_foreground`
list. Not covered: a helper without echo gets no probe, so a requested
`-technique attach` there still types its knock with it.

### 13.6 Code watcher and line delivery (lands first)

Split `ForegroundTyper` along the line section 8.1 already drew. The watcher
makes no Win32 calls, so it moves to a file without a build tag, and its tests
run anywhere:

```go
// watcher.go: pure Go over ScreenReader and visualcode
type codeWatcher struct {
    capture ScreenReader
    params  visualcode.Params

    mu    sync.Mutex
    code  image.Rectangle
    seen  time.Time
    tint  visualcode.Tint
    badAt time.Time
    idle  idleCode // idle?, echoes?, echo text (13.4)
}

func (w *codeWatcher) SetCode(box image.Rectangle)
func (w *codeWatcher) SetTint(t visualcode.Tint)
func (w *codeWatcher) look()
func (w *codeWatcher) watch(ctx context.Context) (stop func()) // the 10 ms loop now inside typeChunks
func (w *codeWatcher) waitCode(ctx context.Context, timeout time.Duration) bool
func (w *codeWatcher) codeVisible(ctx context.Context, timeout time.Duration) error
func (w *codeWatcher) clearSince(ctx context.Context, since, lineStart time.Time, timeout time.Duration) (bool, error)
func (w *codeWatcher) waitBlack(ctx context.Context, after time.Time, timeout time.Duration, onRed func() error) error // was waitFocused; the click is onRed
func (w *codeWatcher) waitEcho(ctx context.Context, want string, timeout time.Duration) (got string, ok bool)
```

```go
// delivery_windows.go
type lineDelivery interface {
    mode() InputMode
    prelude(ctx context.Context, w *codeWatcher) error  // fg: Bring, click, waitBlack(click on red); bg: waitBlack(nil), 13.3
    beforePiece(ctx context.Context) error              // bg: the gates of 13.8
    send(piece string) error                            // fg: SendTextDelay; bg: postTextKeys with the technique
    enterGate(strict, visible bool) (send, revert bool) // strictEnterActionFor
    retypeOnFocusLoss() bool                            // retryWaitsForFocus
    restore()                                           // fg: give the user's window back; bg: nothing
}

type foregroundDelivery struct{ /* session, input, timeout, prev, lastClick */ }
type postedDelivery struct{ /* session, input, technique */ }

// typer_windows.go: typeLine and typeChunks, logic unchanged
type lineTyper struct {
    w *codeWatcher
    d lineDelivery
}
```

Rules:

- The first PR is a pure move: no behaviour change, `go test ./...` green,
  the live tests pass, and a foreground `goui remote ping` still connects.
- Every `PostedInput()` in the typer becomes a call on `d`. `ConnectHost`
  chooses the delivery, and it is fixed for the session (B4).
- `clickCode`, `checkClickTarget`, `Bring` and `Restore` move to
  `foregroundDelivery`; `postClickCode` moves to `postedDelivery` (and goes
  if 7b fails).
- Delete `KeyTyper` and `NewWindowsHostTransport`
  ([optical_windows.go](../internal/rdpbridge/optical_windows.go)), and fix
  the billboard comment that still names `KeyTyper`.
- Watcher tests use a fake `ScreenReader` that returns codes made with
  `p.Encode`, with dark modules painted black, red or yellow, or a blank
  image. Cases: `waitBlack` returns on black, waits through yellow, calls
  `onRed` at most every 1.5 s, and fails with the right error for red, yellow
  and unseen; `clearSince` catches a red sighting after `lineStart`;
  `codeVisible` with stale and fresh sightings; idle payloads with and
  without echo.

**As built (#85).** Two differences from the sketch above:

- The interface follows what the typer does today: `posted`, `bring`,
  `focus`, `refocus`, `send` and `sessionForeground`. The hooks for steps 3
  and 4 (`beforePiece`, the background wait for black) are added there.
- The delivery is still picked once per line from the input mode. Since #84
  a hub session is reused only with the same input settings, so in practice
  a session keeps its mode. Fixing it at connect comes with step 4
  (`HostOptions`). Done in #90: the typer's own `posted` flag, set at
  connect.

The watcher file has no build tag and makes no Win32 calls, but the package
still builds only on Windows, because the untagged `record.go` calls the
Windows-only `Logf`. So "tests that run anywhere" holds for the watcher
code, not yet for the package.

### 13.7 Probes #10, #11, #12 without the user's hands

With the echo, these become a step of `goui remote probe-input` that uses a
**decoy**: a small local window that goui creates and owns (a local
`Billboard`, as the live tests use). The decoy takes the local foreground for
about 5 s, and every real key goes into goui's own windows. The user only
keeps their hands off the keyboard for those seconds and gets their window
back afterwards.

| Row | How | Positive means | Then |
| --- | --- | --- | --- |
| #10 modifier bleed | decoy in front; `SendInput` Shift down; post a probe line; Shift up | echo upper case while Caps Lock is off | the client mixes in the real modifier state. Check modifiers per key, not per piece (13.8). Ctrl, Alt and Win are presumed to behave the same; Shift is the one tested because the worst a Shift bleed can do is change case |
| #11 remote interleave | session in front; `SendInput` `decoy` into the session while posting a probe line | the echo mixes the two streams | never post while the session is in front and there was local input in the last 2 s (13.8) |
| #12 local capture (new) | decoy in front; `SendInput` `abc123` into the decoy while posting a probe line | the decoy misses keys, or the echo contains them | the client takes local keys while it believes it has focus. Do not use `focus` while the user types: wait for 500 ms of keyboard idle per piece, or move `sendtimeout` up the ladder |

Row #12 is new. The `focus` technique tells the client it has focus while
another app really has it. A client that reads or hooks the keyboard while it
believes it is focused could take the user's keys for the length of a piece
(24 keys, about 200 ms). It is the one way background mode could misroute the
user's own keystrokes, so it must be measured before `auto` is a default.

A bleed into the billboard cannot run anything: lines are sealed frames
(AES-GCM) or a knock, and a damaged line is skipped. A bleed matters only if
keys reach another remote window between the last black sighting and the
key, or (#12) if the user's own keys go astray.

**As built (step 7).** `goui remote probe-input [-rows 10,11,12]
[-techniques focus,attach,sendtimeout]` (`internal/rdpbridge/probeinput*.go`):

- It needs an idle helper that echoes; no link key and no session. It waits
  up to 20 s for a hub's session to end, and refuses a helper that does not
  echo (update it with `goui remote update`).
- Baseline first: one probe line per technique, with every gate on and the
  session behind. Only the techniques that deliver are measured.
- The decoy is a small local `Billboard`. It and the session are brought
  forward with `w32.ActivateWithoutKeys`, which is `Activate` without its Alt
  tap and title-bar click, so no key reaches the user's app. A row is skipped
  if Windows refuses, if the keyboard or mouse was used in the last second, or
  if the helper's code is not black. The user's window is noted first and
  given back after #11 and on every way out, errors included.
- A technique whose baseline brings the session to the front by itself is
  not a background technique: it is reported (`takes_foreground`), the
  user's window is given back at once, and it is not measured.
- #10 presses real Shift (the decoy in front), posts the probe line with the
  modifier check off (`postKeysChecked`), and releases Shift whatever happens.
  The stop key (Insert x5) and Ctrl+C release it too (`ReleaseProbeKeys`).
  Case is read against Caps Lock's state.
- #12 types `abc123` with real key presses into the decoy while the probe line
  is posted, then compares what the decoy got and what the echo holds beyond
  the probe line.
- #11 brings the session forward and types `decoy` with real key presses,
  80 ms after the probe line starts, so the line still starts with the probe
  and is echoed. Keys after the whole line count as "extended, not mixed";
  keys inside it as mixed.
- Each row reports clean, positive, inconclusive (the probe line itself did not
  come back whole) or skipped, with the probe, the echo and the keys sent.
- `TestLiveDecoyRows` (`GOUI_PROBE_LIVE=1`) runs the three rows against goui's
  own windows: it checks the mechanics, not a client's habits.
- Row 7b needs a probe-only helper op and comes separately.

### 13.8 Gates on every posted piece

In `postedDelivery.beforePiece` and inside `postTextKeys`:

1. `validInputTarget` (exists).
2. `w32.WaitModifiersReleased(ctx, 2*time.Second)` before the piece (exists,
   [hotkey.go](../internal/w32/hotkey.go)). Then `w32.KeyHeld` on Shift,
   Ctrl, Alt and both Win keys before every key. If one goes down mid-piece,
   stop and refuse the line (retryable); the next line's leading Enter
   discards the partial one. Cost: five `GetAsyncKeyState` calls per key.
3. Session in front: post plain (no fake focus), and wait until local input
   has been idle for 2 s (`w32.IdleTime`), up to 10 s, then refuse
   (retryable).
4. Local workstation locked (R5): pause as for Scroll Lock, do not fail.
   R5 measured a blank capture while locked, so without a lock check a lock
   looks like `ErrBillboardNotVisible`. There is no lock check in w32 yet. Add
   one: `OpenInputDesktop` with `DESKTOP_SWITCHDESKTOP`, then `SwitchDesktop`,
   fails while locked.
5. If #12 is positive: wait for 500 ms of keyboard idle before every piece.

As built (#94), items 4 and R3:

- `w32.WorkstationLocked` is the check above; it also reads true while a
  UAC prompt has the secure desktop, which holds input just as well.
- `waitWhilePaused` holds while goui is paused or the workstation is locked
  (`workstationLocked`, set to the w32 check on Windows), and logs the lock
  and how long it lasted (`pause.locked`). It already ran before every typed
  line, between pieces and before every call; `connectOnce` now runs it
  first too, so a connect waits instead of failing at the code step. The
  command's timeout still ends the wait.
- Found on the way: a pause between two pieces did not count as a gate
  wait, so a sighting from before it let the next piece go out at once. With
  a lock, the capture is blank throughout: the piece went out 1 ms after the
  unlock, before the code had been seen again (the test reproduces it). The
  pause now counts, so only a sighting taken after it does. This holds for
  the Scroll Lock pause too.
- R3, decided 2026-12-22: restore, behind, and leave it restored.
  `w32.RestoreBehind` shows the window with `SW_SHOWNOACTIVATE`, puts it at
  `HWND_BOTTOM`, and gives the foreground back if the client takes it within
  300 ms. Step 1 restores a minimized session instead of refusing it
  (`ErrSessionMinimized` remains for a window that stays minimized), after
  the handle check, so a stale handle is never restored. A background or
  auto session's `WindowCapturer` has `RestoreMinimized`: a session
  minimized while it runs is restored at the next capture. Only an mstsc or
  msrdc window is ever restored. Counter: `session.restored`.
- Tests: `waitWhilePaused` with a lock, a pause and a deadline; the piece
  after a lock waits for the code to be seen again; `TestLiveRestoreBehind`
  minimizes a local billboard (no code readable), restores it in 305 ms
  without moving the foreground, and reads the code again.
- Not run: a real lock (it needs the user's password to unlock) and R4
  (another virtual desktop; goui cannot move another process's window
  there). Both are on the checklist as by-hand checks.

### 13.9 Queue lanes and parallelism

Decided on 2026-12-22 (section 15, decision 2). There are two lanes:

- **Foreground lane:** every action that needs the foreground (real input,
  activation, or a remote command that may bring the session forward) runs
  alone, one at a time. `jobs.Foreground` already behaves this way.
- **Background lane:** up to **2** actions at once by default, and never two
  on the same app or tab. A job locks its app or tab (`app:<name>`,
  `tab:<profile>/<tab>`, `window:<hwnd>`), not the catch-all `app:goui`.

Local queue ([queue.go](../internal/mcp/queue.go)):

- The background limit drops from 4 (hard-coded in
  [server.go](../internal/mcp/server.go)) to 2.
- Today `submitArgs` puts every tool in the background lane when the caller
  gives no mode, and locks `app:goui` unless an `hwnd` is given. A remote
  command submitted without a mode therefore already runs in the background
  lane while foreground input takes the window: a bug today, independent of
  this plan. When the caller gives none, the lane and the resources come from
  the tool.

Remote commands:

- `-input background` uses the background lane. `foreground` and `auto`
  (which can still bring the session forward at connect, 13.2) use the
  foreground lane.
- Every remote command holds `session:<session hwnd>` shared, so a
  `remotedesktop` tool (exclusive on it) cannot move or close the window
  mid-command, and holds its remote target exclusively: `remote:<shell>`
  (`ps`, `cmd`, `az`, `sql`, ...), `remote:edge/<tab>`, `remote:act/<app>`.
- The hub and the helper follow the same two lanes: a remote command that
  drives remote windows with real input (`act` click/type/key, the UI parts of
  Teams/Slack) runs alone; up to 2 others (shells, Edge over CDP, disk) may
  run at once on one session when their targets differ. Step 10.
- **Prerequisite, found while recording this decision:** the helper turns its
  code yellow while *any* command runs (`exec.SetWorkHook(bb.SetBusy)` in
  [remote.go](../cmd/goui/remote.go)), and the host never types into a yellow
  code. So today a second remote command cannot even be delivered while the
  first runs, whatever the hub does. Yellow must come to mean "a command is
  driving remote windows", set by those commands only. Shell and CDP commands
  leave the code black, and the billboard keeps focus while they run.
- `goui_input_modes` ([inputmode.go](../internal/inputmode/inputmode.go)) and
  [input-modes.md](input-modes.md) get a "remote host,
  `GOUI_REMOTE_INPUT=background`" row: background, measured.

**As built (step 9, branch `queue-lanes`).** Built and tested on 2026-12-23
while the owner was away, and merged with the owner's OK (Company policy: a
push or PR needs it).

- [lanes.go](../internal/mcp/lanes.go): `placeTool` gives every queued tool a
  lane and locks when the caller names neither. `TestEveryToolIsPlaced`
  fails when a new tool has no rule. The background limit is 2
  (`backgroundLimit`).
- The scheduler has per-resource sharing: `jobs.Spec.Shared` are locks held
  shared whatever `Access` says. A remote tool holds `remote:<target>`
  (exclusive) and `session:remote` (shared); `goui_remotedesktop_open` and
  `_connect`, and `goui_remote_update` (it restarts the helper), hold
  `session:remote` alone. The portal lists shared locks as "(shared)".
- One session name, `session:remote`: the MCP tools do not pick a session
  (the hub does), so there is nothing finer to lock.
- A remote tool's lane is read from `GOUI_REMOTE_INPUT` of the MCP server
  when the job is submitted: the tools pass no `-input`, so the `goui
  remote` child inherits it.
- Input-modes rows for the remote host: foreground (code), background
  (measured: 0 of 238 samples), auto (counted as foreground, since it can
  fall back). input-modes.md and the README queue section say the same.
- Dashboard: lines typed with foreground and background input, fallbacks,
  probe lines and sessions restored behind, each shown when not zero.
- Audit: one entry per remote command, written by the process that typed it
  (the hub, or the CLI with `-direct`): `remote <op>`, the session, the input
  mode and technique, and the lines typed each way, the connect's included
  (`rdpbridge.TypedLines`, which a new connection does not reset). Never the
  command's argument (SQL, scripts): the helper's `-shell-audit` keeps those.
  The tests write to a temporary audit file (`TestMain`).

Interpretations to confirm, each easy to change:

- **Brief tools in the foreground lane.** 13.9 puts "activation" there, and
  two brief tools at once would race to put "the previous window" back. If
  that drains the background lane too often (every Slack read is brief), the
  alternative is the background lane plus one exclusive lock that all brief
  tools share (`desktop:focus`).
- **Audit per command, not per line.** Section 6 says "every typed line". The
  lines are the link's frames (a command types several), so one entry per
  command with the count of lines in each mode records the same thing without
  flooding the portal's audit view. Say if you want an entry per line.
- **Read-only tools stay exclusive by default** (`access` is still the
  caller's, default exclusive); they mostly lock different things, so they
  still overlap.

**As built (step 10, helper side; 2026-12-23; not yet run).**

- `rdpbridge.DrivesWindows(op)` lists the ops that leave windows alone:
  ping, app list, ps, ps-stream, cmd, az, ctx, recipe, sql, job, disk, and
  the file ops. Every other op counts as driving windows: act, snapshot,
  Teams, the plugin op (Edge included, because it is not yet known whether
  every edgeai command stays off the window), restart, the old
  click/type/key, and any op added later until someone lists it.
  `TestDrivesWindows` fixes the list.
- `Executor.SetWindowOps`: only ops that drive windows turn the work hook
  on, which makes the code yellow. They turn it on as soon as they are in
  hand, before waiting. Such an op runs alone: it waits for the running
  commands and takes every slot. Slots are taken through a gate, so a
  command that arrives after it waits behind it. Windowless ops leave the
  code black and overlap up to `MaxParallel`. Without `SetWindowOps`, the
  executor behaves as before (every op yellow, none alone); the existing
  executor tests pass unchanged.
- Helper: `exec.SetWindowOps(rdpbridge.DrivesWindows)` and a new flag
  `-max-parallel` (default 2, as decided). With the hub still sending one
  command at a time, what changes after a helper update:
  1. During a shell command the code stays black, and the billboard takes
     focus back as usual (`-focus-interval`, `-focus-idle`).
  2. stdin lines for a running ps-stream should no longer wait for yellow to
     clear (before, up to `busyWait`, 150 s). To confirm live.
  3. A request from the disk queue that drives no window may now run
     beside a screen shell command. Before, the single slot kept them apart.
  4. An act still waits for whatever runs.
- Tests: `TestWindowlessOpsOverlapAndStayBlack`, `TestWindowOpRunsAlone` and
  `TestWindowOpWaitCancelled` pass five runs in a row. The race detector
  needs cgo, which this machine lacks, so it was not run.
- Live check, after a helper update: run `goui remote ps "Start-Sleep 20"`
  and see the code stay black in a capture; then `goui remote act` still
  turns it yellow.

**Still to build (step 10, hub side).** The hub runs one job at a time, and
these must change before two jobs can share a session:

1. stdin routing assumes one running call (`inCh`, `call`). It needs a map
   by call token.
2. `rdpbridge.SetStrict` and `SetTypeDelay` are process globals, set by each
   request. Two jobs may overlap only when they agree on both, or these
   become per-session settings.
3. `ensure` reconnects when a job's session key differs (window, code
   geometry, key generation, input options). A job with another key waits
   until the running jobs end. `Stats.Reset` on a new connection moves with
   it.
4. `sess.Release()` (the user's window comes back) runs only when no job is
   left running. The same goes for `lastDone` and the reuse timer.
5. `scriptsSent` must be safe for two jobs at once.
6. Lanes: a job whose op `DrivesWindows` waits for the others and holds the
   session alone. Any other job holds its remote target exclusively (13.9)
   and runs beside at most one other.
7. An old helper still turns yellow for a shell, so a second command would
   wait up to `busyWait` and fail. The hub must know the helper overlaps: a
   new hello capability bit, set by helpers built with `SetWindowOps`.

## 14. Order of work

Each step is one PR that leaves `main` working. `foreground` stays the
default throughout.

| # | PR | Contents | Done when |
| --- | --- | --- | --- |
| 1 | Technique through the hub | 13.1 without the refactor: `Technique` in `hubRequest`, package default `focus`, mode and technique in the reuse key. `Input` moves to step 4, where the hub first needs it | **Merged** (#79, #80, #84). Seen live on 2026-12-22: `goui remote ping -input background` without `-direct`, session behind another window, answers `pong` (section 11, live check through the hub) |
| 2 | Watcher and delivery | 13.6, a pure move. `KeyTyper` already deleted (#82, #83) | **Merged** (#85): watcher tests pass; live tests pass; foreground ping connects (section 11, live check) |
| 3 | Background focus and gates | 13.3 (no click per line, wait for black, yellow waits) and 13.8 items 1-3 | **Merged** (#88; goodbye fix #87). A background ping answers without the posted click (section 11). Yellow waits and the modifier gate are unit-tested; holding Shift by hand is still to try |
| 4 | Mode at connect | 13.2; `Input` in `hubRequest` so the hub runs `auto` itself; delete the CLI re-run and `canFallBackToForeground` | **Merged** (#90). Pure table test passes; `auto -technique post` fell back at the hello step after 8 s and answered `pong` (section 11). The locked remote is covered by the table test, not run live |
| 5 | Helper echo | 13.4: helper side first, then the host's parsing; deploy the helper | **Done** (#91). Payload tests pass; `TestLiveIdleEcho` posts a probe line to a local `Billboard` and reads the whole echo in 380-410 ms. Not yet sent at connect (step 6). The helper in the RDP session still has to be redeployed |
| 6 | Ladder and layout | 13.5. The `attach` fixes are merged (#81) | **Built** (#92). Pure tests of rung order, memory and the ladder pass; `TestLiveLadder` passes on a local billboard. **Ran live in mstsc** on 2026-12-23, on helpers updated with `goui remote update` (#96): "probe line with focus: delivered", "mstsc.exe 10.0.26100.10248 posts with focus", background input on every connect, 0 samples with the session in front. Waiting: the Windows App (msrdc) |
| 7 | Decoy probes | 13.7 and 7b, as `goui remote probe-input` steps, after step 5 (decision 1 in section 15) | **Built** (#97) for #10, #11, #12 (13.7, "As built"); pure tests and `TestLiveDecoyRows` pass. **Ran in mstsc** on 2026-12-23 (section 11): #10 and #11 positive, their gates already in place (13.8); #12 clean; `attach` brings the session to the front (decision 6). 7b: built (13.3, "As built (7b)"); needs the helper update and one run |
| 8 | Read side | R5 lock check and pause; R3 restore without activation (optional); measure R4 (R2, R3 and R5 are measured, section 16) | **Built** (#94): the lock pause and the restore behind are unit- and live-tested locally. By hand: lock the workstation during a background command, and R4 |
| 9 | Lanes, docs, audit | 13.9 for the local queue: background limit 2, lane and resources from the tool when the caller gives none; dashboard rows; input-modes rows; input mode of every typed line in `internal/audit` | **Built** (13.9, "As built"). `TestPlaceTool`, `TestEveryToolIsPlaced`, `TestSubmitTakesThePlacement` and `TestSharedListWithExclusiveTarget` cover both "done when" items: a remote tool lands in the lane of `GOUI_REMOTE_INPUT`, and two jobs on one app share a lock, so they never overlap |
| 10 | Remote parallelism | 13.9 for the hub and helper: yellow only for commands that drive remote windows; a helper flag for `SetMaxParallel` (default 2); a hub worker per lane, exclusive per remote target | two remote shells on different targets overlap on one session; a remote `act` still runs alone; nothing is typed into a yellow code. Helper side built (13.9, "As built (step 10, helper side)"), not run yet; hub side to build (13.9, "Still to build") |
| 11 | Default | `auto` as the default | only after step 7 is clean and decision 4 in section 15 is made |

## 15. Decisions needed from the owner

1. **Decoy probes (13.7, 7b).** **Decided 2026-12-22:** run #10 only in the
   decoy form (Shift only, keys into a goui-owned window, read from the echo),
   after the echo exists (step 5). Real Ctrl is never pressed, and no key goes
   to whatever app the user has in front. The same applies to #11 and #12.
2. **Lanes and parallelism (13.9).** **Decided 2026-12-22:** two lanes. Actions
   that need the foreground run one at a time. Background actions run up to 2
   at once by default, and never two on the same app or tab. This holds for
   the local queue and for remote commands on one session.
3. **Echo scope (13.4).** Echo only `xj` probe lines (recommended), or any
   partial line while idle (simpler, but stray typing becomes visible in the
   code). Step 5 (#91) built the recommended option, the more private one;
   it is not yet confirmed by the owner. Changing it means changing one
   function, `idleEcho`.
4. **Default mode.** `auto` needs #10 and #12 clean, the audit field, and a
   named sign-off (section 6). Who signs off? Measured in mstsc on
   2026-12-23: #12 clean; #10 positive, with the per-key modifier check
   (13.8) as its mitigation. Whether that counts as clean is the owner's call.
5. **Layouts.** US-compatible only for the first version (the echo refuses
   the rest by measurement), or AZERTY and QWERTZ too (a scan-code table per
   layout, checked by the same echo)? #92 refuses the rest, with an error
   that names the keys and guesses the layout, and auto falls back to the
   foreground, which is not affected. Adding layouts stays open.
6. **`attach` in the ladder (13.5).** In mstsc, `attach` brings the session
   to the front (section 11, decoy probes). Options: A, drop it from the
   automatic ladder (`focus`, then `sendtimeout`) and keep it for an explicit
   `-technique attach` (recommended); B, keep it, and when a rung brings the
   session forward, give the user's window back and count the rung as
   failed. Open. B's guard is built for every rung (13.5, "Guard"), so the
   session is no longer left in front either way; what remains is A, whether
   `attach` stays in the automatic order. With the guard, keeping it costs
   one brief flash of the session and up to 1.5 s, only when `focus` fails.

## 16. Implementation checklist

Legend: [x] merged and verified, [ ] to do, (!) needs a decision in section
15. "Step" refers to section 14.

Read side

- [x] R1 capture while the session is behind another window
- [x] R2 partly off-screen capture (window at left=-1507: the full 1936x1119 image was captured and the code decoded)
- [x] R3 minimized is unusable: the capture is a 160x28 placeholder with no code; ConnectHost refused it in background mode until #94, which restores it behind instead
- [x] R3 follow-up: restore with `SW_SHOWNOACTIVATE` at the bottom of the z-order instead of refusing (step 8). Decided: restore behind and leave it restored. Done in #94
- [ ] R4 other virtual desktop, by hand: move the session to another virtual desktop, run `goui remote ping -input background`, record whether it answers (step 8)
- [x] R5 locked workstation: the capture comes back blank (no code decodable), so background mode must pause rather than fail
- [x] R5 follow-up: a w32 lock check, so a locked workstation pauses instead of failing as `ErrBillboardNotVisible` (13.8 item 4; step 8). Done in #94
- [ ] by hand: start a background command that runs about 30 s, lock the workstation (Win+L) for a minute, unlock; it should finish, and the hub log should show the lock and its length (step 8)

Probe rows

- [x] #1/#3/#7 combined: posted keys and click work in front, fail behind with plain post
- [x] #2 `WM_CHAR` negative
- [x] #4 `WM_SETFOCUS`, #5 `AttachThreadInput` + `SetFocus`, #6 `SendMessageTimeout`: all work behind, measured with `-direct`
- [x] #3a upper case not needed (case-insensitive helper)
- [x] #10, #11, #12 with the decoy (step 7; decided: never real Ctrl, never into the user's app). `goui remote probe-input` (#97), run in mstsc on 2026-12-23: #10 and #11 positive (gates in place), #12 clean (section 11)
- [ ] 7b with the decoy, after its helper op (step 7). Built (13.3, "As built (7b)"); needs the helper update and one run
- won't do: #8 wheel (the link does not need it), #9 clipboard

Hub and mode

- [x] `-input foreground|background|auto` (`GOUI_REMOTE_INPUT`); the hub carries posted and strict
- [x] the hub carries the technique; package default `focus` (B1; #79)
- [x] hub propagation test (#80)
- [x] mode and technique in the hub's reuse key; an unknown or missing technique no longer keeps the previous request's (B4; #84)
- [x] live check through the hub: `goui remote ping -input background` with the session behind (step 1). `pong` in 2.8 s, the session never in front (2026-12-22, section 11)
- [x] mode decided in `ConnectHost`; delete the CLI re-run and `canFallBackToForeground` (B2; step 4). Supersedes "auto falls back only for pre-delivery errors". Merged in #90
- [x] shell commands (`sql`, `ps`, `az`, `adf`, `job`, ...): `-input` and `-technique`, `GOUI_REMOTE_INPUT` as the default, so the MCP tools on them can run in the background (13.2 as built). Done in #93

Typer

- [x] `InputTechnique` post, focus, attach, sendtimeout, char
- [x] target validation (session root, `IHWindowClass`, mstsc/msrdc) and click bounds
- [x] helper `HelloCapLowerLines` check and minimized-session refusal
- [x] delete `KeyTyper` and `NewWindowsHostTransport` (#82, #83)
- [x] **`codeWatcher` and `lineDelivery` split** (B7; step 2). Merged in #85
- [x] background: no click per line, wait for black, yellow waits (B3; step 3). Merged in #88
- [x] the hub types the idle goodbye with posted input when the helper has `HelloCapLowerLines`, so a foreground session does not come forward 15 s after its command (section 11, live check; with step 3). Merged in #87, checked live
- [x] gates: modifiers per key, session in front (13.8; step 3). Merged in #88
- [ ] by hand: hold Shift during a background ping; it pauses and goes on after release (step 3)
- [x] `attach`: `LockOSThread` and the hung-client ping (B6; #81)
- [x] technique ladder with memory (step 6). Built in #92; the local live test passes
- [ ] first run of the ladder against a redeployed helper: mstsc (done 2026-12-23), then the Windows App (step 6)
- [x] a ladder rung that brings the session to the front gives the user's window back and is skipped (13.5, "Guard")
- [ ] (!) whether `attach` stays in the automatic ladder order (decision 6)
- [ ] find out why `sendtimeout` did not deliver a probe line in mstsc on 2026-12-23, though it answered a ping on 2026-12-22. Hypothesis from the code (not yet run): `sendtimeout` sends the keys with no focus messages around them (`postKeysChecked` wraps only `focus` and `attach`), so it works only while the client believes it has focus. On 2026-12-22 it ran right after `attach`, whose real `SetFocus` leaves the input window focused in mstsc's thread; on 2026-12-23 it ran right after `focus`, which posts `WM_KILLFOCUS` when it ends. To check, hands off, about 20 s: `goui remote probe-input -rows 12 -techniques sendtimeout` alone, then `-techniques attach,sendtimeout` (the guard gives the window back after `attach`). Not delivered, then delivered, confirms it; `sendtimeout` would then need the `WM_SETFOCUS` ... `WM_KILLFOCUS` wrap of `focus` to be a rung of its own

Helper

- [x] case-insensitive lines and knock, `HelloCapLowerLines`
- [x] idle-code echo of `xj` probe lines (step 5). Done in #91; the local live test passes
- [x] redeploy the helper in the RDP session so it echoes (`goui remote update`, MCP `goui_remote_update`; done 2026-12-23, build 7c255690)
- [x] send the probe at connect and act on the result (step 4 of the connect table; step 6). Built in #92
- [x] probe-only op for 7b: suspend focus retake, focus a disposable window (step 7). `probe-focus`

Queue, metrics and docs

- [x] local queue: background limit 2, never two jobs on one app or tab; lane and resources from the tool when the caller gives none (13.9; step 9)
- [ ] remote: yellow only while driving remote windows; helper parallel limit 2; hub lanes per remote target (13.9; step 10). Helper side built (not run yet); hub side to build
- [x] `type.lines.foreground`/`background`, `type.mode.fallback`
- [x] dashboard rows for the input-mode counters (step 9; branch `queue-lanes`)
- [x] input-modes.md measured rows for the remote host (step 9; branch `queue-lanes`)
- [x] input mode of every typed line in the audit log (step 9; branch `queue-lanes`): one entry per command with the lines typed each way, an interpretation to confirm (13.9)
- [x] plan probe results and .env.example

Tests

- [x] `strictEnterAction(For)`, `postedFirstPieceGate`, `retryWaitsForFocus`, `inputModeName`, key encoding, target validation
- [x] watcher tests (step 2). Merged in #85
- [x] connect step table (step 4). Merged in #90
- [x] echo payload, classification and `waitEcho` (step 5). Done in #91
- [x] ladder order, memory and outcomes (step 6). Built in #92
