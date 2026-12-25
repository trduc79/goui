# Plan: docking helper and a smaller billboard code

Status: draft, not implemented. Reviewed against the code once.

## Goals
1. The helper's billboard stays out of the way. It comes to the top only when
   the host wakes it with a key sequence, or when it has something to send back.
2. A much smaller billboard that the host still reads reliably.

## Today
- The billboard is a topmost 600x644 window holding a 480 px code (32x32
  modules, 12 px each, 4 quiet modules). A frame carries about 70 usable bytes.
- `keepBillboardFocusedIdle` takes the keyboard focus back every 5 s.
- The host types only while it sees the code black. This keeps keystrokes out
  of a lock screen or another window.

## Part 0: a link bug to fix first
`Link.Send` and `SendBatch` advance `sendSeq` only when the frame is
acknowledged (link.go). After a send that times out, the next, different
payload reuses the number:
- the receiver can drop it as a duplicate while the sender reports success;
- AES-GCM encrypts two different plaintexts under one nonce (secure.go).

This exists today, whatever we do about docking, and docking makes timeouts
more common. Fix: once a frame has been written, an abandoned send must be
completed before anything new, or the link fails. Writes must also honour the
caller's context. Test on the loopback transport.

## Part A: docking

### States
| State | On screen | Host may wake |
|---|---|---|
| shown | the billboard | - |
| leaving | the billboard, code red, focus still held (1.5 s) | - |
| docked, idle | tab | yes |
| docked, session | tab; a shell may be running and waiting for input | yes |
| docked, busy | tab; a task that drives windows is running | no |

`leaving` closes a gap: the host types a piece shortly after a black sighting,
so releasing focus on a bare timer could send that piece into the user's app.
Any typed character or click during `leaving` cancels docking.

### The tab
- A small topmost window that never activates, labelled "goui helper". Always
  visible: the host can check the helper is there before it types.
- A GVC code with `N=16`, 4 px modules, quiet 2 (80 px), resistance always
  `low` (12 payload bytes). The payload holds the state and the wake keys, so
  the two ends cannot disagree. A 54 px tab was not found on a dark background
  in a simulation.
- Placed in the work area, not on the taskbar.
- A click shows the billboard (for Stop, Restart, plugins).

### Wake
- A short sequence of F13-F24 keys registered with `RegisterHotKey` (the repo
  has `RunHotkey`). Windows then delivers only those keys, to the helper, and
  the focused app does not get them. No keyboard hook that sees every key.
- The host sends it through the same technique ladder, modifier gate and
  local-idle gate as other posted input, and only after seeing the tab. In
  foreground mode it clicks the tab.
- **Unproven:** posted F keys reaching the remote session, and a posted click
  (probe 7b was never run). Probe both before building on them.
- The sequence is not a secret. It only shows the billboard.

### Showing and hiding
- `Render` and `Show` stay separate: the idle code is redrawn after every
  session and must not pop the board up. Only session frames and a wake do.
- A wake takes focus at once. A result shows the board; focus follows the
  existing "VM idle for 5 s" rule.
- Focus goes back only if the billboard still has it, using
  `ActivateWithoutKeys`. Focus never changes while a window task runs.
- A half-typed line expires after 20 s so it cannot block docking for ever.
- The first frame after showing is held about 500 ms.

### Compatibility
- The helper docks only after a host has said in the handshake that it can wake
  it (`HelloAck.Nonce` is unused today). Otherwise an old hub could not reach a
  restarted helper, including to update it.
- If a docked helper has never been woken successfully in this run, it returns
  to shown and stays there.

### Keep-alive
Unchanged: the audited ping. It wakes the board briefly.

## Part B: a smaller code that reads reliably
`N` stays 32, so capacity and protocol do not change. The host takes the module
size from the picture, so a small board can be tried with today's build:
`goui helper serve -module 6 -quiet 2 -w 300 -h 220` (buttons will be cut off).

1. Harness first: scale 0.5 to 1.5, blur, noise, 4:2:0, dark and light
   desktop, window clutter. It gives the baseline.
2. Host reader fixes: `DecodeNear` pads by a quarter of the code, which takes
   in the button text once the quiet zone is small; drop non-square candidates
   before the 24-candidate cut; finer locate stride; try low, medium and high
   resistance. One candidate pass serves both the board and the tab.
3. Target 6 px modules and quiet 2 (216 px code). Keep resistance `low`:
   `medium` costs 16 of the 70 usable bytes.
4. Re-lay out the board: buttons and version text fit the width; the menu must
   not cover the code (at 260 px it would, and the host's focus click would
   land on a menu item); revisit `clickOffset`.
5. Further decoder work (soft erasures, combining captures) only if the harness
   shows a gap.

## Order of work
| PR | Content | Tests |
|---|---|---|
| 0 | Link fix | Loopback: time out after delivery, send another payload; no loss, no number reused |
| 1 | Probes: hotkey wake, posted click (7b); small board by flags | Live, session behind and in front. Gates PR 4 |
| 2 | Host reader | Harness table |
| 3 | Small board layout and defaults | Geometry unit tests; live on a scaled client |
| 4 | Docking while no session is open; `-dock` opt-in | State machine with a fake clock; a decoy window holding focus at dock time gets zero characters |
| 5 | Docking during long tasks | Loopback with a blank screen mid-task; `ps-stream` input while docked |
| 6 | Docs; `-dock` default | Old and new host and helper; update and rollback |

PR 2 reaches the host before any helper change. With PR 4 the board leaves
about 15 to 20 s after the last command; only PR 5 hides it during a long task.

## Decisions
| Question | Proposed |
|---|---|
| Visible tab or fully hidden | Visible. Hidden means typing blind and looks like covert tooling |
| `-dock` default | Opt-in until verified live |
| Keep-alive | Keep the audited ping |
| Tab corner | Bottom right (notifications can cover it; configurable) |
| Security review before rollout | Yes: a window that hides itself and wakes on a key can look like a backdoor to endpoint tools. Log every dock and wake |

## Probe results
Live checks of the two unproven points under "Wake". Each result is a small
number of samples.

| Session window | Probe | Technique | Result |
|---|---|---|---|
| behind the user's windows | wake F15,F16 | focus | reached `RegisterHotKey` |
| behind the user's windows | wake F15,F16 | attach | one partial run, then one delivered |
| behind the user's windows | wake F15,F16 | sendtimeout | nothing delivered |
| behind the user's windows | wake F15,F16 | post | nothing delivered |
| in front | wake F15,F16 | post | nothing delivered (one sample) |
| behind the user's windows | posted click on the code (probe 7b) | focus | works |

So the wake sequence and the click should be built on the focus technique.
Delivery with the session in front is not yet shown to work.
