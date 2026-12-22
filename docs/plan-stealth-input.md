# Plan: stealth (background) control of a Remote Desktop session

Status: draft. Goal: drive the remote session - keys, text and clicks -
without bringing the Remote Desktop window to the foreground, without moving
the user's mouse, and without disturbing whatever the user is doing.

Today `rdpbridge.ConnectHost` deliberately brings the session forward and
types with `SendInput` (`ForegroundTyper`), because the RDP client only
forwards keystrokes it receives as real input. This plan finds out which
background injection paths actually work and builds on the ones that do.

## How AutoIt does background input (what we can borrow)

AutoIt's `ControlSend` / `ControlClick` are the classic "background" tools.
They work on *controls* (child windows), not on whole apps:

| AutoIt call | What it really does | API |
| --- | --- | --- |
| `ControlSend($h, $text)` | posts key messages to one control | `PostMessage(WM_KEYDOWN)`, `WM_CHAR`, `WM_KEYUP`; `WM_SETFOCUS`/`WM_KILLFOCUS` around them; `AttachThreadInput` + `SetFocus` for controls that check focus |
| `ControlSend($h, "{CTRL}a")` | posts the chord's VK codes | `WM_KEYDOWN(VK_CONTROL)`, `WM_KEYDOWN('A')`, ...; modifier state is *not* updated, so it fakes `WM_SYSKEYDOWN` or uses `SetKeyboardState` |
| `ControlClick($h)` | posts a mouse click | `PostMessage(WM_MOUSEMOVE)`, `WM_LBUTTONDOWN`, `WM_LBUTTONUP` with client coords in lParam; `BM_CLICK` for buttons |
| `ControlGetText` | reads a control | `WM_GETTEXT`/UIA |
| `_SendMessage` | anything | arbitrary `SendMessage/PostMessage` |

The essence: **post the same window messages the OS would deliver**, to the
window that processes them, with correct lParam (VK, scan code, repeat,
extended flags) and coordinates. It fails when the target uses Raw Input,
DirectInput or checks real keyboard state.

## Where this maps onto the RDP client

The RDP client (`msrdc.exe` / `mstsc.exe`) has several windows:

| Window | Class | Role |
| --- | --- | --- |
| session top-level | `TscShellContainerClass` | owns the connection |
| input capture | `IHWindowClass` | receives keyboard/mouse, forwards them |
| output painter | `OPContainerClass` / `OPWindowClass` | draws the remote screen |
| UI main | `UIMainClass` | client UI |

Evidence already collected in this repo: posting an Enter key to
`IHWindowClass` with `goui key --hwnd <session> --control <IHWindowClass>`
reached the remote session (the remote warning dialog was dismissed, verified
by a 94% pixel diff). That is exactly AutoIt's `ControlSend` path, and it is
the first thing to formalize and extend.

## What to test (probe matrix)

A `goui remote probe-input` command (temporary/dev tool, or a test) that tries
each technique and reports which one produced a remote effect. Each cell is
(technique x target window x input kind):

Targets: `IHWindowClass`, `TscShellContainerClass`, `OPWindowClass`,
`UIMainClass`.

| # | Technique | Input | Messages |
| --- | --- | --- | --- |
| 1 | PostMessage | Enter | `WM_KEYDOWN(VK_RETURN, lParam=1\|scan<<16)`, `WM_KEYUP` |
| 2 | PostMessage | text | `WM_CHAR('h')` per rune |
| 3 | PostMessage | text (keys) | `WM_KEYDOWN/UP` per VK |
| 4 | PostMessage + focus | Enter/text | `WM_SETFOCUS` before, `WM_KILLFOCUS` after |
| 5 | AttachThreadInput + SetFocus + Post | Enter/text | `AttachThreadInput(self, target), SetFocus(input)` then #1/#2, detach |
| 6 | SendMessage (blocking) | Enter | same as #1 with `SendMessageTimeout` |
| 7 | PostMessage | mouse move+click | `WM_MOUSEMOVE`, `WM_LBUTTONDOWN`, `WM_LBUTTONUP` (client coords) |
| 8 | PostMessage | wheel | `WM_MOUSEWHEEL` |
| 9 | Clipboard + posted paste | text | set clipboard, `WM_KEYDOWN Ctrl+V` posted, restore clipboard |
| 10 | Raw Input check | any | does `IHWindowClass` register raw input (`GetRegisteredRawInputDevices`)? If yes, only real input works for that device |

Extended lParam fields to test once a path works: scan code
(`MapVirtualKey`), extended flag for special keys, repeat count, `WM_SYSKEY*`
for Alt combinations.

## How to verify remotely (without doing harm)

The helper runs inside the session, so it can both set up and read back:

1. **Text path (keys/text):** helper starts Notepad (`ExecAppAct` on a
   Notepad window, or `Start-Process notepad`), focuses it, host posts
   `"hello stealth"` (no Enter), helper snaps Notepad and reads the text back
   through UIA. Expected: the posted text appears. Nothing executes because
   no Enter is sent.
2. **Enter path (link level):** use the helper billboard itself: post the
   knock line instead of typing it. If the helper answers, the posted input
   reached it - a clean, side-effect-free success signal.
3. **Mouse path:** helper starts a tiny PowerShell WinForms window with a
   button that appends `clicked: x,y` to a temp file; host posts a click at
   the button's remote coordinates (helper reports its rect through UIA);
   helper reads the file. Expected: the click coordinates match and the file
   says so.
4. **Safety:** all remote targets are disposable test windows started by the
   helper; no Enter is ever posted into a shell/prompt, and strict mode
   reverts anything typed into the wrong window.

## Expected outcome and decision points

- Keyboard/text (#1-#6) is likely to work: the IHWindowClass translates
  posted messages into the RDP input channel.
- Mouse (#7-#8) is uncertain: RDP clients may use Raw Input for the pointer.
  Test #10 tells us early.
- Chords with real modifiers may fail because the client reads
  `GetKeyState`: try `WM_SYSKEYDOWN` and `SetKeyboardState` under
  `AttachThreadInput` before giving up.

## Implementation stages (only after the probe answers)

1. `internal/rdpbridge`: a `BackgroundTyper` (same interface as
   `ForegroundTyper`: `TypeLine`, `waitCode`, ...) that posts messages to the
   input window. `ConnectHost` gains a mode: foreground (today) or background
   when the probe supports it. `-input background|auto|foreground` flag and
   `GOUI_INPUT_MODE` (.env), default `auto` = try background, fall back to
   foreground only when the probe shows it is needed.
2. Strict mode stays: background typing still checks the billboard code was
   seen before Enter; the wrong-window revert becomes Ctrl+Z posted to the
   session or the local app as appropriate.
3. Mouse clicks: only if #7/#10 succeeds; otherwise document that clicks
   need the foreground.
4. Queue resources unchanged (`window:<hwnd>`, `session:<sid>`).
5. Docs: `docs/input-modes.md` gains the real measured mode per command.

## Non-goals

- Bypassing the RDP client's security prompts.
- Raw Input / virtual-channel emulation (if the probe says Raw Input, we stop
  at "keys work, mouse does not").
- Any input into a remote lock screen or credential prompt.
