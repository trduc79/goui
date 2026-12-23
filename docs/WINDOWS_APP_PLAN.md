# Windows App RDP Bridge Plan

Status: the plan's core is implemented, with different names and without
the fast carriers or `RemoteEngine`. Current state (checked against the code):

- **Built:** the carrier-agnostic link (`internal/rdpbridge`: `Transport`,
  loopback with fault injection, framing, ack/retransmit, GBP codec, optional
  AES-GCM `secure.go`), GVC-1 (`internal/visualcode`), the optical + typed-console
  carrier (`optical.go`, `optical_windows.go`), the in-session helper (`goui
  helper serve`, with an allowlisted `Executor` in `session.go`), the host side
  (`goui remote ...`, `goui remote hub`) and the Windows App / Remote Desktop
  front ends (`internal/windowsapp`, `internal/remotedesktop`).
- **Differs:** there is no `cmd/goui-helper` binary (the helper is
  `goui helper serve`), no `goui windowsapp bridge ...` CLI and no
  `goui_windowsapp_bridge_*` MCP tools. The Windows App tools that exist are
  `goui_windowsapp_status`, `goui_windowsapp_devices`, `goui_windowsapp_open`
  and `goui_windowsapp_connect` (plus `goui_remotedesktop_*` for mstsc). Remote
  work goes through `goui remote <sub>` and the MCP tools `goui_remote_ps`,
  `goui_remote_sql`, `goui_remote_az`, `goui_remote_adf`, `goui_remote_cmd`,
  `goui_remote_edge`, `goui_remote_disk`, `goui_remote_update` and others. The
  `RemoteEngine` proxy of `automation.Engine` is not built: the helper exposes
  a fixed set of ops instead (`internal/rdpbridge/ops.go`).
- **Not built:** `ClipboardTransport`, `TeamsTransport` and `TunnelTransport`
  (only loopback and optical exist), carrier negotiation, and the consent UI.
  The bulk "drive transfers" fast path exists as the disk path
  ([docs/disk.md](docs/disk.md), `internal/disktalk`).

Original status: draft (rev 2). Goal: let goui drive a remote desktop session hosted by
the Windows App when the remote content is only pixels, using a pair of helpers
(one on the host, one inside the remote session) that talk through channels the
RDP client already provides.

Design stance: the session boundary is a **two-clock datalink**, not a network.
The screen is a lossy, poll-sampled uplink; posted keys/clicks are the downlink.
Everything above the raw bytes (framing, acks, retransmit, crypto, RPC) is
carrier-independent, so the optical/HID path, a clipboard fast path, a Teams
relay and a reverse tunnel are all **pluggable transports** behind one
interface. The optical/HID path is the always-works worst case; richer carriers
are used when a probe proves they exist.

## Contents

- [Problem](#problem)
- [What each side can do](#what-each-side-can-do)
- [Channel options](#channel-options)
- [Transport abstraction and fallback channels](#transport-abstraction-and-fallback-channels)
- [Design: two cooperating helpers](#design-two-cooperating-helpers)
- [Visual downlink codec: GVC-1](#visual-downlink-codec-gvc-1)
- [Uplink protocols](#uplink-protocols)
- [Primitive mapping (host side)](#primitive-mapping-host-side-as-implemented-today)
- [Encoding stress test](#encoding-stress-test-ocr-vs-qr-vs-raw-blocks-vs-color-grids)
- [Framing and ACK over a lossy screen channel](#framing-and-ack-over-a-lossy-screen-channel)
- [Message protocol: GBP](#message-protocol-gbp)
- [Confidentiality: optional AEAD](#confidentiality-optional-aead)
- [Bootstrap: getting the helper onto the remote](#bootstrap-getting-the-helper-onto-the-remote)
- [Security model](#security-model)
- [Integration in goui](#integration-in-goui)
- [Test strategy](#test-strategy)
- [Milestones](#milestones)
- [Risks and open questions](#risks-and-open-questions)

## Problem

`internal/windowsapp` can find the Windows App window, list device cards, start
a connection and surface verification prompts. After the session opens, the
remote screen is rendered by `msrdc.exe` into `TscShellContainerClass`:

- The remote UI is **not** in the local UIA tree. The session window exposes
  only panes (`TscShellAxHostClass`, `IHWindowClass`, `OPContainerClass`, ...).
- The host can still **capture the session pixels** (`PrintWindow` works; we
  verified by diffing before/after screenshots) and **post input** into
  `IHWindowClass` (we verified a posted Enter dismissed a remote warning).
- The host cannot read remote text, enumerate remote controls, or know what a
  click will hit.

So we need a deliberate, structured channel: a helper inside the remote session
that renders machine-readable information on screen and accepts typed/clicked
commands, plus a host-side helper in goui that captures, decodes and sends.

## What each side can do

| Capability | Host (goui) | Remote helper |
| --- | --- | --- |
| Read own UI tree | yes (UIA) | yes (local Win32/UIA) |
| Read the other side's UI | no (only pixels) | no (only pixels) |
| Send keystrokes | yes (posted to `IHWindowClass`) | n/a |
| Send mouse clicks | yes (posted to `IHWindowClass`) | n/a |
| Capture screen | yes (session window) | n/a |
| Clipboard | yes (RDP redirects it by default) | yes |
| Redirected drives | only when RDP settings enable it | same |
| Run code | on host | in remote session |

## Channel options

### Downlink (remote -> host)

The screen is the only carrier that is always available. Ranked:

1. **Visual data code (primary).** The remote helper draws a high-contrast
   module grid; the host screenshots and decodes it with pure Go image
   processing. Works with zero RDP configuration, survives any session.
2. **Clipboard (fast path).** The remote helper writes text to the clipboard;
   the host reads it. RDP clipboard redirection is on by default but can be
   disabled and is shared with the user.
3. **Redirected drive file (bulk path).** Only when drive redirection is
   enabled; good for logs and file transfer, not interactive control.

### Uplink (host -> remote)

1. **Typed text console (primary).** The remote helper has a focused edit box;
   the host posts `WM_CHAR`/`WM_KEYDOWN` into `IHWindowClass`. Low bandwidth
   (tens of characters per second) but always available and already proven to
   deliver keys.
2. **Clipboard (fast path).** The host sets the clipboard with a magic prefix
   (`goui:`) and the remote helper polls it. High bandwidth, but interferes
   with the user's clipboard unless saved/restored.
3. **Click channel.** The remote helper draws large labelled buttons; the host
   clicks them by coordinate. Useful for ACK/NAK/consent when typing is
   unreliable.

Rejected alternatives: RDP dynamic virtual channels (requires protocol work in
both `mstscax` and the server), direct sockets (the session host usually cannot
reach the client), audio/COM redirection (complex, fragile).

## Transport abstraction and fallback channels

The optical/HID channel is the floor, not the ceiling. Everything above the raw
byte pipe (framing, ack/retransmit, crypto, GBP messages) is carrier-agnostic,
so carriers plug in behind one interface:

```go
// internal/rdpbridge/transport
type Transport interface {
    Name() string
    // Probe reports whether this carrier is usable right now, cheaply and
    // without side effects the user would notice.
    Probe(ctx context.Context) (ok bool, rtt time.Duration, err error)
    WriteFrame(ctx context.Context, b []byte) error
    ReadFrame(ctx context.Context) ([]byte, error) // blocks until a frame or ctx done
}
```

Implementations, fastest first: `TunnelTransport`, `TeamsTransport`,
`ClipboardTransport`, `OpticalHIDTransport`. The link layer runs identically on
any of them; only `OpticalHIDTransport` carries the GVC codec and typed console.

**Carrier negotiation.** At startup the host probes carriers in cost order and
the helper advertises what it can reach in its `hello` capabilities. Both sides
pick the fastest carrier they share, and fall back automatically if a carrier
degrades (e.g. the user disables clipboard redirection mid-session). The optical
path is always in the set, so negotiation can never leave zero carriers.

Probe order and meaning:

1. **Reverse tunnel / rendezvous (best, if any egress exists).** If the remote
   session has *any* outbound reachability to a host both sides can meet at
   (even plain outbound HTTPS to an internal rendezvous), the helper dials out
   and the host connects to the rendezvous; from there it is an ordinary
   encrypted socket, orders of magnitude faster than the screen. This is worth
   probing first precisely because it makes the rest of this document moot when
   it succeeds. It fails closed in a truly isolated session, which is the case
   the optical path exists for.
2. **Teams relay (sometimes).** When both the host user and the remote session
   are signed into Teams and can reach a shared chat, GBP frames ride as chat
   messages: the host posts via Graph (or the existing Teams UIA adapter) and
   the helper reads via its own Teams client, and vice versa. Caveats: not
   always available (the current environment does not support it), higher and
   jittery latency, message-size caps and throttling, and every frame is an
   auditable Teams message. Best role: a **bootstrap carrier** to hand the
   helper a one-time session key and AEAD secret out of band, even when it is
   too flaky for steady-state control. Treat it as `TeamsTransport` behind the
   same interface; do not special-case it above the link layer.
3. **Clipboard fast path (default-on but fragile).** Covered below; negotiated
   in `hello`, saves/restores the user's clipboard, disabled by some policies.
4. **Optical GVC + typed console (always).** The subject of the rest of this
   document.

Because carriers are symmetric at the interface, the test harness can swap in an
in-memory `LoopbackTransport` (a pair of channels with injectable loss,
reordering and corruption) and exercise the entire link + GBP stack with no
screen, no RDP and no Teams. See [Test strategy](#test-strategy).

## Design: two cooperating helpers

```text
Host                                             Remote session
+---------------------------+                    +---------------------------+
| goui (internal/rdpbridge) |    screen  -->     | goui-helper               |
|  capture -> visualcode    |                    |  renders GVC frames       |
|  decode -> protocol       |                    |  parses console/clipboard |
|  protocol -> send keys    |  <--  input        |  executes allowed actions |
|  clipboard fast path      |    clipboard <->   |  clipboard fast path      |
+---------------------------+                    +---------------------------+
        |                                                  |
   Windows App window (msrdc.exe)                 remote Windows session
```

- **Remote helper** (`cmd/goui-helper`, Go, windows/amd64): small window with a
  status line, a GVC canvas, a console edit box, a big Pause button and a
  consent banner. It owns the downlink encoder and the uplink parsers, and
  executes an allowlisted set of actions (read file, write file, run a command
  only after consent).
- **Host helper** (`internal/rdpbridge` inside goui): finds the session input
  window, captures the session image, locates and decodes GVC frames, runs the
  protocol, sends uplink messages, and exposes it as CLI/MCP tools.

## Visual downlink codec: GVC-1

We control both ends, so a purpose-built code beats QR: no camera, no
perspective, known palette, integer scaling. It is essentially a screen-based
framed transport with error detection.

| Field | Size | Notes |
| --- | --- | --- |
| Quiet zone | 4 modules | white margin |
| Border ring | 1 module | black, for bounding-box detection |
| Finder marks | 3 corners | solid square + white gap, like QR, for orientation |
| Header | 64 bits | magic `GVC1`, version, frame seq, total frames, chunk index, payload length |
| Payload | up to 96 bytes | protocol message chunk |
| CRC32 | 32 bits | over header+payload |

- Default grid 32x32 modules (header + 96 payload bytes), module size 12 px,
  so about 400x400 px on the remote screen. Larger grids (48x48, ~1.5 KB per
  frame) are a config knob.
- Rendering: black on white, no transparency, no animation.
- Decoding: screenshot -> grayscale -> threshold -> find border/finder marks ->
  estimate module pitch and origin from the finder squares -> sample each
  module center with a small neighborhood vote -> verify CRC.
- The finder geometry also **calibrates the coordinate mapping**: measured
  module pitch / nominal pitch gives the RDP scale factor, and the finder
  origin gives the offset between remote screen coordinates and the captured
  bitmap. That lets the host click any remote coordinate accurately, even when
  DPI scaling or window borders differ.
- Reliability: one frame is displayed until the host acknowledges it. Missing
  or corrupt frames are re-requested (NAK carries the last good seq). RDP's
  lossy codecs can blur module edges, so the vote window, 12 px modules and
  CRC + retransmit handle it; bigger modules if a session downscales.

Throughput estimate: capture ~100-300 ms + decode a few ms per frame, so
roughly 2-5 frames/s ~ 200-500 B/s with 32x32, ~1-2 KB/s with 48x48. Enough for
JSON control messages; bulk data goes over clipboard/drive.

## Uplink protocols

### Typed console (always available)

The helper shows `goui-helper> ` in a focused edit box. The host posts text:

```text
goui-helper> ACK 42
goui-helper> NAK 17
goui-helper> CMD {"id":"c1","op":"read_file","path":"C:\\logs\\a.txt"}
```

- Host input helper: `PostChars(hwnd, text)` posts `WM_CHAR` for each rune and
  `WM_KEYDOWN/UP VK_RETURN`; the existing `goui key` path proves keys arrive.
  Posting `WM_CHAR` carries the character code directly, so unlike `SendInput`
  scancodes it is **not** reinterpreted by the remote keyboard layout - a real
  reason to prefer posted `WM_CHAR` over foreground `SendInput` here.
- Wire framing on the typed line: one newline-terminated frame, printable ASCII
  only, `TYPE sid seq b64url(payload) crc8`. The payload is Base64url so a frame
  can carry binary GBP/AEAD bytes while staying in characters that survive key
  posting and any stray layout quirk; `crc8` lets the helper reject a frame that
  lost or gained a character, and a leading sentinel (`~`) lets it resync after
  garbage. For the rare carrier where even Base64 is risky (e.g. a Teams relay
  that mangles symbols), the same framer can be told to emit Base32 (A-Z,2-7,
  uppercase, no shift/dead-key/case hazards) at a bandwidth cost.
- Line length limits and escaping are defined by the protocol; the helper
  echoes the parsed line in its status area so the host can verify by decoding
  the next frame.

### Clipboard fast path

- Host writes `goui:1:<json>` to the clipboard (saving and restoring the
  user's previous clipboard content), helper polls every 200 ms, dedupes by
  sequence number, and replies by writing `goui:r:<json>` which the host polls.
- Used when both sides negotiate `clipboard` capability in HELLO; otherwise the
  typed console is used.

### Click channel

The helper paints N large buttons (ACK, NAK, Pause, and numbered consent
buttons). Because GVC calibration gives exact coordinates, the host can click
them reliably. Good for consent decisions where typing a command would be
awkward.

## Primitive mapping (host side, as implemented today)

Direction naming: in this document **downlink = remote -> host** and
**uplink = host -> remote**, from the helper's point of view. Some external
notes use the host's point of view and call host -> remote "downlink"; both
describe the same channels.

| Need | Existing primitive | Gap |
| --- | --- | --- |
| Capture the remote screen | `w32.CaptureWindow(hwnd)` (`PrintWindow` + BitBlt fallback) | none |
| Send keys | `w32.SendKeyBackground` / `SendChordBackground` (posted `WM_KEYDOWN/UP`) | none |
| Send text | `w32.SendText` exists but is **foreground `SendInput`** - unsuitable for an RDP background channel | add `PostChars` (`WM_CHAR` per rune) |
| Click remote UI | `automation.Click` with a control selector + screen x/y (posted mouse messages) | coordinate mapping from GVC calibration |
| Clipboard | - | add clipboard get/set/restore to `internal/w32` |
| Read the remote UI tree | not possible: the session exposes only panes | GVC visual channel |

## Encoding stress test: OCR vs QR vs raw blocks vs color grids

| Option | Bandwidth | Robustness over RDP | Cost to build | Verdict |
| --- | --- | --- | --- | --- |
| OCR of helper text | low | poor: font rendering, antialiasing, scaling; no OCR in the Go stdlib | WinRT interop or a large engine | only as a best-effort reader for *foreign* dialogs (e.g. the warning dialog), never for the data channel |
| QR codes | ~1-3 KB per frame | medium: small modules smear under H.264; needs a QR decoder | high (decoder from scratch, no third-party deps) | no: no benefit over our own grid |
| Monochrome module grid (GVC-1) | ~100 B per frame at 32x32 | good: large modules, majority vote, CRC, retransmit | low (encoder + threshold sampler) | **primary** |
| Color / gray-level grid | 2-3x per module | poor: RDP H.264 typically uses 4:2:0 chroma subsampling, so color bleeds across modules | medium | gray levels only after a calibration frame proves low error; never color for the control channel |

Why monochrome wins: the capture path is a lossy video codec, not a camera.
Chroma is subsampled and hue shifts at module edges, while luma edges survive.
Error correction and retransmit (below) buy more than extra bits per module.

## Framing and ACK over a lossy screen channel

- Every frame carries `(magic, seq, total, chunk, len, crc32, heartbeat)`.
  One frame is displayed until acknowledged; the helper re-displays it every
  2 s if no ACK arrives.
- Host loop: capture -> locate/decode -> CRC ok: send `ACK <seq>` and expect
  `seq+1`; CRC bad: send `NAK <lastGood>`. Duplicate or stale seqs are ignored,
  so retransmits are idempotent.
- Messages are chunked by message id; the helper keeps the last N frames for
  retransmit.
- Stop-and-wait costs one round trip per frame but keeps both sides in
  lockstep. A sliding window of K frames is a later optimization, only if
  measurements show decode is much faster than the RDP refresh.
- Staleness: the heartbeat field advances even when the payload repeats, so
  the host distinguishes "same frame" from "helper frozen" (locked session,
  helper paused).
- Tear / repaint safety: the host polls captures faster than the helper changes
  frames (say 10-30 Hz vs 2-5 frames/s) and must never decode a half-painted
  frame. Two cheap guards, in order: (1) a 1-module **vsync cell** in a fixed
  corner that the helper toggles only after the whole frame is drawn, so the
  host can detect "a new frame exists" by sampling one pixel-block before
  attempting a full decode; (2) **two-capture stability** - require two
  consecutive captures to be byte-identical in the GVC bounding box before
  decoding, which rejects frames caught mid-RDP-repaint. CRC is the final
  backstop; vsync + stability keep CRC failures rare instead of routine.
- The helper echoes the last parsed uplink line in its status area, so the
  next decoded frame confirms that a typed ACK or command actually arrived.
- The click channel (helper-painted ACK/NAK/consent buttons) is the fallback
  when posted keys do not reach the console.

## Message protocol: GBP

JSON messages carried in GVC chunks (or clipboard), with a tiny envelope:

```json
{"v":1,"sid":"<8 hex>","seq":12,"ack":11,"type":"hello","body":{...}}
```

| Type | Direction | Body |
| --- | --- | --- |
| `hello` | helper -> host | hostname, user, helper version, capabilities (console/clipboard/drive), window rect, session token |
| `hello_ack` | host -> helper | host version, chosen uplink, nonce |
| `exec` | host -> helper | id, op, args |
| `result` | helper -> host | id, ok, stdout/error (truncated to chunking) |
| `file_read` / `file_write` | both | path, offset, data |
| `consent` | helper -> host | id, prompt text, buttons |
| `consent_reply` | host -> helper | id, choice (typed token or clicked button) |
| `ping` / `pong` | both | heartbeat and clock |
| `bye` | both | end session |

Reliability: stop-and-wait at the frame level (ack in the uplink), message
reassembly by `seq`, idempotent `exec` by id.

Handshake:

1. Helper shows its frame with `hello` (including a random 6-digit session
   token).
2. Host decodes it, types `HELLO <token> <host-nonce>` into the console.
3. Helper verifies the token, shows `hello_ack`, and from then on accepts only
   commands carrying the same `sid`.

## Confidentiality: optional AEAD

The session token proves *who* may drive the helper, but it does not hide *what*
is said: a GVC frame is readable by anyone watching the remote screen or a
screen recording, and typed/clipboard frames are visible to a keylogger or
clipboard history. For a regulated environment this matters, so GBP bodies can
be wrapped in an authenticated-encryption layer, negotiated in `hello`:

- **Cipher:** ChaCha20-Poly1305 (or XChaCha20-Poly1305 for larger nonces),
  pure-Go via `golang.org/x/crypto`. AEAD gives confidentiality *and* integrity,
  so it also hardens the link against injected frames - a shoulder-surfer who
  retypes a captured frame fails the tag check.
- **Nonce = frame seq** (never reused within a session), so no nonce needs to be
  carried; the 12-byte counter is derived from `sid || seq`.
- **Key bootstrap (the hard part):** the key must reach both sides over a
  channel the screen-watcher does not see. Options, best first: (1) a shared
  secret provisioned with the helper at deploy time (Intune/GPO); (2) the Teams
  relay or any out-of-band carrier used once to pass a per-session key; (3) a
  short **SPAKE2/PAKE** handshake seeded by a human-entered short code shown on
  the remote screen and typed by the operator - low bandwidth but it only has to
  move a few dozen bytes. Without a real out-of-band step, on-screen key
  exchange is only obfuscation; say so plainly and default AEAD **off** unless a
  key source is configured, rather than imply secrecy the channel cannot give.
- **What stays cleartext:** the envelope (`v/sid/seq/ack/type`) and CRC, so the
  link layer can route, ack and retransmit without the key; only `body` is
  sealed. This keeps retransmit idempotent and lets a frame be re-rendered
  verbatim.

AEAD is independent of carrier: the same sealed bytes ride GVC, clipboard, Teams
or the tunnel. It does not remove the "no secrets in a GVC frame" rule for the
*no-key* case - it is what lets you relax that rule once a key exists.

## Bootstrap: getting the helper onto the remote

The plan assumes the helper can be installed; these are the options in
decreasing convenience:

1. IT-managed deployment (Intune/GPO) or a preinstalled service.
2. One-time manual copy: the user downloads the helper inside the remote
   session or drags it through a redirected drive, then runs it.
3. Blind bootstrap by the host: use the session's own UI - posted keys to open
   `Win+R`, type a download command, Enter. This is the last resort: it is
   blind automation, so the host should screenshot and ask the user to confirm
   each step, and the remote must allow the download.
4. Zero-egress stage-0 (type the binary in). When *nothing* crosses the
   boundary - no drive, no clipboard file, no download - the helper can still be
   planted over the keyboard alone. The host posts keys to open a remote
   PowerShell, then types a tiny stage-0 loader: a `[Convert]::FromBase64String`
   /`Set-Content` one-liner that reconstructs a small stub `.exe` from a
   Base64 stream, with each chunk confirmed by the optical uplink (the stub, or
   even Notepad, draws a GVC ack of the bytes it has). The stub then pulls the
   full agent over whatever carrier is now reachable, or keeps being fed by
   keyboard. A few hundred KB typed at console rates is minutes, not seconds, so
   keep stage-0 minimal and let it fetch the rest. This is the genuine cold
   start for a fully isolated session; gate it behind explicit operator consent
   because it is, by construction, keyboard-driven code delivery.

The helper can also be launched with `--headless-visual` (no console, just the
GVC panel) so it works without keyboard focus.

## Security model

The bridge is effectively a remote-control channel, so:

- The helper never executes arbitrary shell by default. Allowed operations are
  file read/write under a configured root and an allowlist of commands.
- Every `exec` needs either a preconfigured policy or an on-screen consent:
  the helper shows the exact command and waits for a button click / typed
  `yes <id>`. The host must never auto-answer consent, mirroring the Windows
  App verification rule.
- The session token prevents stray clipboard/typed input from other processes
  from driving the helper.
- No secrets are ever displayed in GVC frames: the code is readable by anyone
  who can see the screen (and by screenshots). Sensitive data goes over
  clipboard only when the user asks for it.
- The helper has a Pause button and a 5-minute inactivity lock.
- Log every command locally on the remote side for auditability.

## Integration in goui

New packages/commands:

```text
internal/visualcode/      GVC-1 render/decode (pure Go, image stdlib)
internal/rdpbridge/       host side: session capture, input, protocol, transfers
cmd/goui-helper/          remote helper binary (windows/amd64) [superseded: `goui helper serve`]
cmd/goui/main.go          goui windowsapp bridge <status|exec|read|write|type|consent> [not built: see `goui remote ...`]
internal/mcp/tools.go      goui_windowsapp_bridge_* tools [not built: see internal/mcp/remote_shell.go]
```

Additional `internal/w32` helpers needed: clipboard get/set with restore,
`PostChars`, and posted mouse input at session coordinates (partially present
in `internal/automation`).

### Host-side API: RemoteEngine parity

The payoff of a structured bridge is that the far side is not a pixel puppet - it
is a full `internal/automation` engine running **locally inside the remote
session**, where it has real UIA, real controls and real text. So the host does
not script remote apps by coordinate; it proxies engine calls:

- Inside the session, `goui-helper` embeds the existing `automation.Engine` and
  exposes its operations (`Query`, `Click`, `TypeText`, `Key`, `Screenshot`,
  ...) as GBP `exec` ops. The helper runs them against the remote desktop with
  the same code goui already uses locally.
- On the host, a `RemoteEngine` implements the **same interface** as
  `automation.Engine`, marshalling each call into a GBP `exec` and awaiting the
  `result`. Callers (CLI, MCP tools) cannot tell local from remote except by
  latency - everything above the engine interface is reused unchanged.

```go
// host side
var eng automationEngine // interface satisfied by *automation.Engine (local)
eng = rdpbridge.NewRemoteEngine(link) // ... or by the remote proxy
res, err := eng.Query(ctx, remoteHWND, q) // runs inside the session, returns UIA
```

This keeps the bridge honest: GVC and the typed console are a transport for the
engine, not a parallel automation API to maintain. Coordinate-level clicking
(from GVC calibration) remains available for the cases the in-session engine
cannot reach (the Windows App's own chrome, pre-login, a frozen app).

Example CLI flow (planned names; `goui windowsapp connect` is real, the `bridge` lines were never built, use `goui remote ...`):

```powershell
goui windowsapp connect --device "CLP Digital Virtual Workspace"
goui windowsapp bridge status                 # decode current helper frame
goui windowsapp bridge exec --op read_file --path "C:\logs\deploy.log"
goui windowsapp bridge write --path "C:\temp\input.json" --data '{"x":1}'
goui windowsapp bridge type --text "dir C:\temp"
```

## Test strategy

- `internal/visualcode`: encode -> render to `image.RGBA` -> decode roundtrip;
  scale factors 1x/1.25x/1.5x; blur/noise/JPEG-like artifacts; bad CRC retry.
- `internal/rdpbridge`: fake session window (hidden Win32 window that renders
  a GVC frame and accepts posted keys) driven entirely in-process, like
  `background_windows_test.go` does today.
- Protocol: table tests for framing, chunking, ack/nak, idempotent exec.
- Link stack over `LoopbackTransport`: a pure-Go in-memory transport pair with
  injectable **loss, reordering, duplication, corruption and latency** exercises
  the whole framing + ack/retransmit + GBP + AEAD stack with no screen, no RDP
  and no Teams - the fastest and most deterministic coverage, and the place to
  assert that a retransmitted `exec` runs exactly once and that AEAD rejects a
  tampered body.
- Carrier parity: run the same RPC suite through `LoopbackTransport`,
  `ClipboardTransport` (two processes on one host) and `OpticalHIDTransport`
  (fake session window below) and assert identical results, proving the carriers
  are interchangeable below the link layer.
- `internal/rdpbridge`: fake session window (hidden Win32 window that renders a
  GVC frame and accepts posted keys) driven entirely in-process, like
  `background_windows_test.go` does today, also exercises vsync + two-capture
  stability and the GVC-calibrated coordinate mapping.
- Live: against the real Windows App session with the helper running; verify by
  screenshots and pixel diffs (as done for the warning dialog). Fault injection
  to cover: 150% DPI, a different remote keyboard layout, the GVC panel
  partially occluded, and a capture taken mid-repaint.

## Milestones

1. **Link + loopback.** `Transport` interface, link layer (framing, seq, CRC,
   ack/retransmit), GBP envelope, and a `LoopbackTransport` with injectable
   faults. Proves the whole stack with no screen. Ship the pure-Go harness
   first so every later milestone has deterministic tests.
2. **Codec.** GVC-1 render + decode in `internal/visualcode`, with tests;
   wire it as `OpticalHIDTransport` behind the same interface.
3. **Helper window.** Remote helper draws `hello`, host decodes it, handshake
   over typed console; carrier negotiation picks optical by default.
4. **Command plane / RemoteEngine.** exec/result with allowlist, consent UI,
   chunking; `RemoteEngine` on the host proxies `automation.Engine` calls to the
   in-session engine.
5. **Fast paths.** Clipboard uplink/downlink negotiation, drive transfers when
   redirected; Teams relay and reverse-tunnel transports behind the probe.
6. **Confidentiality.** Optional AEAD with a configured key source; default off
   with a clear warning when no out-of-band key exists.
7. **goui API.** CLI + MCP tools, README, live tests.

## Risks and open questions

- **RDP codec artifacts**: H.264/RemoteFX may smear small modules. Mitigate
  with larger modules, per-module voting, CRC, retransmit; measure on real
  sessions.
- **Resolution/DPI**: dynamic resolution changes require re-calibration every
  frame (GVC finder handles it, but click mapping must use the latest frame).
- **Focus**: posted keys go to the focused remote control. If the user clicks
  elsewhere in the session, the helper's edit box loses focus; the helper
  should re-focus itself or the host should click the console first (click
  coordinates are known from calibration).
- **Session lock / screensaver**: frames stop; host should detect a stalled
  frame counter and ask the user.
- **Multi-monitor**: the session window spans the virtual desktop; GVC finder
  search should scan the whole capture.
- **Consent fatigue**: keep the allowlist tight so consent is rare.
- **Helper distribution**: the biggest practical blocker; decide whether the
  remote can download it or the user installs it manually.
