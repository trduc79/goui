# Wire protocol

Layers, bottom to top. Both sides must run the same build: formats are not
backward compatible.

## 1. Physical
- **helper -> host:** GVC optical code on the billboard (N=32, 6 px module,
  216 px with its quiet zone; about 70 usable bytes per code). Colour of the code is status: **black**
  focused and idle, **red** no focus, **amber/yellow** a task that drives
  windows is running (app, Teams, plugin; `rdpbridge.DrivesWindows`). Shell,
  CLI and disk commands leave it black and may overlap, up to the helper's
  `-max-parallel` (default 2); a task that drives windows runs alone.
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

`Hello` is op, version, caps (2 bytes; flag values 2 = shell, 4 = disk, 8 = decodes typed lines case-insensitively, needed for background input), host, user and token, then the helper's
goui **build** (its commit, as on the billboard) as the last string. The build
is new: an older host ignores the bytes after the token, and a hello from an
older helper simply has none (the hub reports it as `unreported`). The host
compares it with its own build to say when the helper is out of date (see
"Updating the helper" in operations.md).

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
teams 0x24, plugin 0x25 (also named `ExecEdge`; JSON `{plugin, args:[...], profile?}`, not table-coded; deflate handles it),
probe-focus 0x2F (whole seconds, at most 15: the helper keeps its code red that long
for probe 7b; plan-stealth-input.md 13.3).

### Shell operations (`shellcodec.go`, `internal/shellreq`)
Only on a helper started with `-shell` (the helper sets bit 1 of `Hello.Caps`,
so the host can refuse before typing). `ps` 0x26 (JSON `PSReq`, deflate only), `cmd` 0x2E (JSON `CmdReq`, one cmd.exe line; only with `-shell cmd`),
`az` 0x27 (JSON `AzReq`, compact form), `ctx` 0x2B (JSON `CtxReq`, compact form);
0x28 SQL, 0x29 recipes and 0x2A jobs, and the disk path `disk` 0x2C (JSON `DiskReq`, only with `-disk`, Hello cap bit 4; see disk.md). The
`ps-stream` 0x2D is `PSReq` served with stdin lines (host sends `OpInput`
messages with the exec id, see `docs/shell.md`). The
request types live in `internal/shellreq`, shared by the helper and the codec.

Compact az request: an options byte (`0x01` max_bytes, `0x02` max_rows, `0x04`
raw, `0x08` full_ids, `0x10` cols, `0x20` cell, `0x40` as; the values follow in
that order), the query as a string, a token count, then the tokens. A token is a
code 1..252 from `cAzWords` (az groups, verbs, common flags and filter values),
`0xFD`+key byte for `@rg`/`@df`/... (`shellreq.CtxKeys`), `0xFE`+4 bytes for a
short id `#a1b2c3d4`, or `0xFF`+string. Compact ctx: op byte (1 show, 2 set, 3
unset), count, then keys (table code or `0xFF`+string) and, for set, values. Both
are used only when the round trip is exact and shorter, like the other ops.
Examples: `datafactory pipeline list -g @rg --factory-name @df` 76 -> 12 bytes;
`ctx show` 13 -> 2.

Pack (every message): a flag byte, then the payload. 0 raw; 1 deflate with the base
dictionary; 2 PowerShell words; 3 SQL words; 4 az/ADF words (`internal/rdpbridge/dicts.go`).
`Pack` tries all four and keeps the smallest, which costs microseconds. Host and helper
have to be the same build: a peer from before this change refuses flags 2-4 ("bad pack
flag"). Example (the test sentences use words the dictionaries hold, so real gains vary):
a 166-byte SQL request packs to 56 bytes against 138 with the base dictionary, a 230-byte
PowerShell request to 86 against 188.

Job requests (op 0x2A, `shellreq.JobReq`): options, an op code (1 list, 2 status, 3 get,
4 cancel, 5 drop), id, from, sort, sum, where strings. `job get 7 -wait 90` is 9 bytes. Every
shell request can carry `wait` (options flag 0x80, seconds). A reply with a `job` field holds
the id of the stored full result; a reply `{"job":7,"state":"run","ms":15000}` is a call that
went to the background. `job`, `state` and `verb` were appended to the jsonb key table.

SQL requests (op 0x28, `shellreq.SQLReq`): options, host alias, database, query text,
timeout, parameter count and parameters, all length-prefixed strings.

Recipe requests (op 0x29, `shellreq.RecipeReq`: `name`, `args`, options) pack as
options, an argument count, the name token and the argument tokens, with the same
token codes as az (recipe names and `since=24h`, `status=Failed` are in the word
table). `adf.runs since=24h status=Failed` is 4 bytes.

Shell replies are columnar JSON, carried as jsonb: `{"cols":[...],"rows":[[...]],
"n":N,"more":true,"y":2026,"tz":"Z","ms":N}` or, for text, `{"text":...,"n":lines,
"more":true}`. `cols`, `rows`, `n`, `more`, `ms`, `tz`, `s`, `key` and the ADF run
states (`Succeeded`, `Failed`, `InProgress`, `Cancelled`, `Queued`, `Cancelling`)
were appended to the jsonb tables. Measured: 50 ADF runs, az output 41,911 bytes,
reply 782 bytes on the link (6 columns picked), request 16 bytes.

The helper also trims `act` results (`compactAct`): action, matched,
element type and name (60 runes), window (80 runes).
