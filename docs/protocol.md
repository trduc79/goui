# Wire protocol

Layers, bottom to top. Both sides must run the same build: formats are not
backward compatible.

## 1. Physical
- **helper -> host:** GVC optical code on the billboard (N=32, 12 px module,
  480 px, about 100 bytes per code). Colour of the code is status: **black**
  focused and idle, **red** no focus, **amber/yellow** a task is running.
  `-dwell` (default 150 ms) is the least time each code of a burst stays up.
- **host -> helper:** base32 text lines typed with SendInput into the focused
  billboard. Typed in pieces of 24 chars; each piece is checked (code black
  again, no red/yellow since line start) before the next. `-type-delay`
  (default 8 ms) follows every character.

## 2. Frames (v2, compact)
`tag | seq? | ack? | payload | check3`
- tag = `0xB0 | flags` (bit0 data, bit1 poll, bit2 ack present)
- uvarint seq (data only), uvarint ack (if present)
- 3-byte check = low 24 bits of CRC32
- A pure ack is 5-6 bytes. Frame overhead is 8 bytes.

## 3. Burst link (UDP-like)
`SendBatch` writes all frames at once; only the last carries the poll flag.
The receiver acks only when polled, buffers out-of-order frames (up to 4096)
and the sender resends from the cumulative ack (go-back-N). The first batch
waits for the host (`BatchWait` 1.5 s), then everything flows without per-frame
round trips. A MessagePipe splits larger messages into chunks.

## 4. Messages (`codec.go`)
`Hello`, `Exec`, `Result`, `Bye`, all binary. `Pack` deflates with a preset
dictionary (flag byte says whether it was packed).

### Compact requests (`argcodec.go`)
Exec op byte `|0x80` marks a compact request. App/action/sub-command/flag/type
names become one-byte table codes (tables are append-only; 0 = empty,
0xFF = escape + literal text). The encoder verifies a round trip and falls back
to plain JSON arguments when shorter or inexact. Examples: act click
77 -> 14 B, teams read 35 -> 9 B, search 50 -> 14 B, status 24 -> 6 B.

### Compact results (`internal/jsonb`)
Result byte `ok` bit0 = success, bit1 = data is jsonb. jsonb is a lossless
binary JSON: known keys (about 150 real field names) and common values
(control types, actions, apps) are table indexes; small ints and short strings
carry their size in the tag; other keys and values are literal. `Encode`
verifies an exact round trip (same tokens, key order and number text) and
returns `ErrNotExact` otherwise, in which case the old length-prefixed form is
used. Decoding yields compact JSON (no spaces); the host re-indents for
display. Non-JSON replies (`pong`, error text) stay raw.
Measured on real Teams output (after deflate): status 253 -> 185 B,
chats 548 -> 436 B, read 242 -> 174 B.

Operations: ping 0x10, snapshot 0x20, apps 0x21, act 0x22, restart 0x23,
teams 0x24, plugin 0x25 (JSON `{plugin, args:[...], profile?}`, not table-coded; deflate handles it).

The helper also trims `act` results (`compactAct`): action, matched,
element type and name (60 runes), window (80 runes).
