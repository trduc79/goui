# Plan: stealth (background) control of a Remote Desktop session

Status: draft, revised. Nothing is built yet; the probe (section 5) comes
first. Goal: drive the remote session (keys, text and, if possible, clicks)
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
| Remote jobs run as `jobs.Foreground`: they run alone and drain the queue. | [jobs.go](../internal/jobs/jobs.go) | Background mode is also a throughput gain. Remote jobs could run in the background lane, holding only `window:<session>` exclusively. |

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
   timeout, it falls back to foreground for the whole connection. Later lines
   fall back one at a time when the code is red, and the link's
   retransmission and dedupe already absorb a line that arrives twice.
   Default: `foreground` until the owner approves (section 6).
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
- Which remote keyboard layouts must be supported on day one?
- Is it acceptable for the helper to take remote focus by itself when the
  remote user is idle (section 3.2 option 2)?
- Should `auto` ever become the default, and who signs it off?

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

### Remaining probe rows

| Row | Technique | Status | Reason |
| --- | --- | --- | --- |
| #2 | `WM_CHAR` per rune | **run, negative** (as expected) | `-technique char` while behind: no helper answer. Key messages stay the only text path. |
| #8 | posted wheel | not run | needs the WinForms scroll-readback harness from section 5.1 (the billboard cannot observe a wheel) |
| #10 | modifier bleed | not run | needs real Ctrl/Shift held down, which sends modifiers into whatever app is foreground; only safe with the user's go-ahead |
| #11 | user interleave | not run | needs the user typing in the session at the same time |

## 12. Implementation checklist

Legend: [x] merged and verified, [ ] still to do (bold = next), (!) needs the user.

Read side
- [x] R1 capture while the session is behind another window
- [x] R2 partly off-screen capture (window at left=-1507: the full 1936x1119 image was captured and the code decoded)
- [x] R3 minimized is unusable: the capture is a 160x28 placeholder with no code; ConnectHost refuses in background mode (restore without activating first)
- [ ] R4 other virtual desktop
- [x] R5 locked workstation: the capture comes back blank (no code decodable), so background mode must pause rather than fail

Write side (probe rows)
- [x] #1/#3/#7 combined: posted keys + posted click, works in front, fails behind with plain post
- [x] #2 WM_CHAR negative
- [x] #4 WM_SETFOCUS, #5 AttachThreadInput+SetFocus, #6 SendMessageTimeout: all work behind
- [ ] #8 wheel (needs the WinForms scroll harness)
- [ ] #9 clipboard paste (low priority)
- (!) #10 modifier bleed (needs approval to press real modifiers)
- (!) #11 user interleave (needs the user typing in the session)
- [x] #3a uppercase/shift not needed (case-insensitive helper)

Techniques and typer
- [x] InputTechnique post/focus/attach/sendtimeout, focus the background default
- [ ] **auto ladder**: on connect try focus, then attach, then sendtimeout, and remember what worked
- [ ] **shared codeWatcher**: move look/SetCode/SetTint/codeVisible/clearSince/waitFocused out of ForegroundTyper
- [ ] remove the dead KeyTyper / NewWindowsHostTransport
- [x] target validation (session root, IHWindowClass, mstsc/msrdc) and click bounds
- [x] helper HelloCapLowerLines check and minimized-session refusal

Mode selection and hub
- [x] -input foreground|background|auto (GOUI_REMOTE_INPUT), hub carries posted/strict/technique
- [x] auto falls back only for pre-delivery errors, background attempt capped
- [ ] hub propagation test (posted/technique/strict through the JSON request)

Queue
- (!) move remote jobs from the foreground lane to the background lane with exclusive window:<session>/session:<sid> locks (needs a decision on remote parallelism)

Metrics and docs
- [x] type.lines.foreground/background, type.mode.fallback
- [ ] dashboard rows for the input-mode counters
- [x] plan probe results and .env.example
- [ ] input-modes.md measured rows for the remote host

Tests
- [x] strictEnterAction(For), postedFirstPieceGate, retryWaitsForFocus, inputModeName, key encoding, target validation
- [ ] watcher tests after the extraction
- [ ] auto fallback policy (canFallBackToForeground)
