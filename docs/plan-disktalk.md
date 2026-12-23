# Plan: disktalk, the bulk data path over the RDP-redirected drive

Status: **D1, D2, D3 (except the long-run test) and D4 are implemented**: the
sealed format and drive worker, the sender and collector, `-to disk` for SQL
(streamed), az, the ADF recipes and ps (streamed table/text), `-disk-raw`,
`disk ack`, the dashboard disk metrics, the request queue, and host uploads with
a gated install. `goui disk bench` and `scripts\Measure-Disk.ps1` are ready for
D0, but **D0 has not run on the real remote**, so most numbers below are still
estimates. See [disk.md](disk.md) for what is built and tested. The owner has
answered the compliance questions (plan-powershell-helper.md section 13) and
approved the D4 build (13.10).

Code today: `internal/disktalk` (format, drive worker, sender, collector, bench,
`queue.go` for the request queue), `cmd/goui/disk.go` (helper `-disk*` flags,
`goui disk collect|ls|get|drop|bench`), `cmd/goui/remote_shell.go` (`goui remote
job export`, `disk ...`, `disk put`, `disk queue`, `update`),
`internal/mcp/remote_disk.go`. **Names that differ from this spec:** the MCP
tools are `goui_remote_disk` (action `status|probe|export|resend|cancel|resume|ack`),
`goui_disk_received` (action `list|get|drop`) and `goui_remote_update`; the
`to: "disk"` argument of `goui_remote_sql|ps|az|adf|dbx|blob` starts a bulk
export. `goui_remote_export`, `goui_disk_status` and `goui_disk_get` (8.3) do
not exist. Uploads are `goui remote disk put <file> [-install goui|plugin:<name>]`
(no separate `disk pull` command for users; `pull` and `install` are helper ops)
and `goui remote update`. There is no `-disk-recv-keep` flag: the received-result
retention is the collector's `Keep`, 7 days by default (`internal/disktalk/collector.go`).
This document is the spec. It
replaces the short "bulk path" note in
[plan-powershell-helper.md](plan-powershell-helper.md) section 11.

## 1. Goal

Move **large job results** (SQL exports, long az/ADF listings, PowerShell
output, whole job spools) from the remote session to the host. The path is the
host disk that the RDP client redirects into the remote session
(`\\tsclient\<X>\...`).

The screen link stays the **control plane**. It starts jobs, asks for status,
requests resends and carries small results. The redirected drive becomes the
**data plane**. It carries only large, sealed, self-checking files.

| | Screen link (today) | Redirected drive (this plan) |
|---|---|---|
| Direction | both (typed up, GVC down) | both, mainly remote -> host |
| Throughput | up about 78 B/s, down about 200-500 B/s | about 12 KB/s (100 kbps) to about 600 KB/s (5 Mbps) |
| Latency per operation | about 1 s per round trip | **seconds to minutes** per file operation, sometimes no answer |
| Always there | yes | only when drive redirection is on and the client is connected |
| Good for | commands, status, results up to a few KB | results from about 100 KB to a few GB, background only |

Example: a 1,000,000-row SQL export is about 150 MB of CSV, or about 25 MB
gzipped. Over the screen link at 300 B/s that takes about **23 hours**. Over the
drive at 100 kbps it takes about **35 minutes**, and at 2 Mbps about **2 minutes**.

### Non-goals

- Not an interactive channel. Nothing that a person waits on in a tight loop
  goes through the drive.
- Not a replacement for the screen link's frame carrier (section 14.3 says why).
- Not a general file sync. The remote does not browse, list or mirror host
  folders, and the host does not pull arbitrary remote files (section 13.6).
- No compatibility with godisktalk's folder layout (section 15).

### Assumption about the setup

The host is the machine running the RDP client (mstsc or Windows App). One
folder on a **local disk of the host** is redirected into the remote session,
where it appears as `\\tsclient\<letter>\...`. If the redirected drive is itself
a network share on the host, every operation pays two network hops. Phase D0
checks which case we have, and section 12 recommends a local folder.

## 2. What we know about the drive, and what it means

| Fact (from use and from RDP's design) | Consequence for the design |
|---|---|
| Throughput is about 100 kbps to a few Mbps | Compress everything (CSV/JSONL gzip, about 5-8x). Plan in MB per hour, not per second (section 10). |
| The delay from Ctrl+V to "copy starts" can be long | There is a large **fixed cost per file**. Use few, large files, never many small ones. Start the first chunk while the job is still running, so the delay overlaps with useful work. |
| The drive is sometimes unresponsive | Any call (`CreateFile`, `WriteFile`, `CloseHandle`, even `GetFileAttributes`) can block in the kernel for minutes. **No code path that matters may ever touch the drive directly** (section 7.1). |
| Every file operation is a request through the RDP client's device redirection channel (RDPDR), and that channel shares the connection with graphics | Directory listings, renames, attribute queries and deletes each cost a round trip. **The remote never lists, renames or deletes on the drive.** The GVC billboard animation also competes with the transfer for bandwidth. D0 measures this. |
| Explorer adds its own work before copying (enumerating, sizing, free space checks, shell notifications) | Raw `CreateFile` + `WriteFile` should start faster than Explorer's paste. We still design for the worst case. |
| When the RDP client disconnects, `\\tsclient` disappears; when it reconnects, it comes back | Transfers must pause and resume on their own at chunk granularity. |
| The host side of the drive is a normal local folder | The **host** can list, watch, read, rename and delete there quickly. All bookkeeping and cleanup happen on the host side. |
| Files on the host folder may be scanned by antivirus, indexed, or synced by OneDrive if placed badly | Chunks are encrypted, so a scanner or a sync tool sees only ciphertext. The folder must not be inside a synced folder (section 12). |
| The screen link is authenticated (AES-GCM with the link key) | The host can trust what the screen link says. The drive is **not** trusted: anything read from it must be authenticated with a key derived from the link key. |

## 3. Design rules

Every later section follows these rules.

1. **R1 Screen link for control, drive for data.** Requests, status, small
   results and resend requests go over the screen link. Only sealed bulk files
   go over the drive.
2. **R2 Open by known name only.** The remote side never enumerates a folder on
   `\\tsclient`. Every name it opens is computed (sequence numbers, IDs).
3. **R3 Few big files.** A chunk is sized to take about 30 s at the measured
   rate (256 KB to 16 MB). That keeps the fixed cost per file below about 15%.
4. **R4 Produce locally, ship later.** A job writes its full result to the
   remote's local disk first (fast). A separate sender copies sealed chunks to
   the drive. A stalled drive never holds open a SQL connection, a PowerShell
   process or an az call.
5. **R5 One gate to the drive.** Every drive call runs in the drive worker, with
   a deadline and a cancel (section 7.1). Nothing else touches `\\tsclient`. A
   transfer never turns the billboard amber.
6. **R6 Self-checking chunks.** Each chunk carries its own authenticated header
   and AES-GCM tag. The host knows a chunk is complete and correct when it
   opens. No rename, no marker file and no hash round trip are needed.
7. **R7 The remote only creates and writes.** It never deletes, renames or reads
   large files on the drive. It reads exactly one small file, the host's ack
   file. The host deletes what it has consumed.
8. **R8 Restartable at every step.** Chunk content is fixed once cut, names
   include an attempt number, and state is persisted on both sides. A helper
   restart, a host restart or an RDP reconnect resumes the transfer instead of
   restarting it.
9. **R9 Off by default, audited, redacted.** Bulk export moves whole datasets
   off the remote. It needs compliance sign-off (section 13).

## 4. Architecture overview

```
HOST                                                    REMOTE (helper)
goui remote sql -to disk "SELECT ..."                   goui helper serve -shell sql -disk \\tsclient\G\goui-disk
  | typed request, about 10-60 B  ---- screen link ---->  ExecSQL, Opts.To=disk
  |                                                       |
  | <- {"job":7,"xs":"cut",...}  ------ screen link -----  job 7 starts (jobs.go), detaches
                                                          |
                                                          v
                                                  producer: SQL/ps/az rows (local, fast)
                                                          | rows
                                                          v
                                                  cutter: row-aligned gzip members,
                                                  sealed with the transfer key
                                                  -> %LOCALAPPDATA%\goui\disk\stage\<xid>\c000017
                                                          |
                                                          v
                                                  sender (scheduler, window, retry)
                                                          |  only through
                                                          v
                                                  drive worker (deadline + CancelSynchronousIo)
                                                          |
   G:\goui-disk\<ns>\out\x<xid>-000017-a1.gdk  <== RDPDR =+   (create, write, close: nothing else)
          |
          v
collector (in goui hub, or goui disk collect)
  watch the local folder, open+verify each chunk,
  append to recv\<xid>\part.gz, delete the chunk,
  write ack.gdk (tmp + rename, local)  ==== RDPDR ====>  sender reads ack.gdk every 20 s
  when manifest + all chunks: check sha256 -> output file, audit
          |
goui remote job wait 7  /  goui disk get 7 -o pay.csv   (status over the screen link)
```

Three loops run independently:

- the **job** produces rows and finishes in seconds or minutes (local work);
- the **sender** copies chunks whenever the drive is healthy (minutes to hours);
- the **collector** on the host assembles whatever has arrived and acks it.

None of them waits on another except through files and the bounded window
(section 7.5).

## 5. Folder layout and names

### 5.1 Paths

| Side | Path | Set by |
|---|---|---|
| Host, local view | `G:\goui-disk\` (or `C:\goui-share\goui-disk\`) | `-disk-dir` on `goui hub` / `goui disk collect` |
| Remote, view of the same folder | `\\tsclient\G\goui-disk\` | `-disk` on `goui helper serve` |
| Remote, local staging | `%LOCALAPPDATA%\goui\disk\stage\<xid>\` | fixed, under the shell state dir |
| Remote, transfer state | `%LOCALAPPDATA%\goui\disk\xfer\<job>.json` | fixed |
| Host, receive area | `%LOCALAPPDATA%\goui\disk\recv\<xid>\` | `-disk-recv` |

### 5.2 Inside the shared folder

```
goui-disk\
  <ns>\                         one namespace per helper (8 hex, see below)
    out\                        remote -> host (the remote only creates here)
      x<xid>-<idx6>-a<n>.gdk    a data chunk, attempt n
      x<xid>-man-a<n>.gdk       the manifest, written after the last chunk
      p<rand8>.gdk              a probe (section 7.2)
    in\                         host -> remote (the host writes here)
      ack.gdk                   the host's acknowledgements (section 6.4)
      u<uid>-<idx6>.gdk         upload chunks (phase D4)
      r<seq8>.gdk               queued requests (phase D4, optional)
```

- `<ns>` = the first 8 hex chars of `HMAC-SHA256(diskKey, "ns" | helper host | user)`.
  Host names and user names never appear in folder names.
- `<xid>` = 16 hex chars, random per transfer. It names files and derives the
  transfer key. On the screen link a transfer is referred to by its **job
  number**, which is small (section 9).
- The helper creates `<ns>\out\` once at start (one or two operations). The host
  collector creates `<ns>\in\` when it first sees `<ns>\out\`.
- File names never contain table names, query text or anything from the data.

## 6. File formats

### 6.1 Keys

```
diskKey  = HMAC-SHA256(linkKey, "goui disk v1")            32 bytes
xferKey  = HMAC-SHA256(diskKey, "x" | xid)                 AES-256-GCM, one per transfer
ackKey   = HMAC-SHA256(diskKey, "ack" | ns)                AES-256-GCM, the ack file
probeKey = HMAC-SHA256(diskKey, "probe" | ns)
upKey    = HMAC-SHA256(diskKey, "u" | uid)                 uploads (phase D4)
```

- The key comes from the **link key**, not the per-connection session key. A
  transfer outlives a knock or a new connection.
- Rotating the link key makes transfers that are not finished unreadable.
  `goui disk` warns about this when it starts with a new key fingerprint and
  there are open transfers.

### 6.2 Sealed file (all `.gdk` files)

Little endian. The 32-byte header is clear text and is passed to GCM as
additional data, so changing it breaks the tag.

| Offset | Size | Field |
|---|---|---|
| 0 | 4 | magic `GDK1` |
| 4 | 1 | kind: 1 chunk, 2 manifest, 3 probe, 4 ack, 5 upload chunk, 6 request |
| 5 | 1 | flags: bit0 the payload is a gzip member, bit1 last chunk |
| 6 | 8 | xid (or uid, or 0) |
| 14 | 4 | index |
| 18 | 2 | attempt |
| 20 | 4 | plain length |
| 24 | 4 | sealed length (ciphertext plus the 16-byte tag) |
| 28 | 4 | CRC32 of bytes 0-27 (quick check for a torn header) |
| 32 | n | AES-256-GCM ciphertext and tag |

- Nonce (12 bytes) = kind (1) | direction (1) | 0 (2) | index (4) | attempt (2) | 0 (2).
  The key is per transfer and (kind, index, attempt) never repeats for one key,
  so nonces never repeat.
- **Complete** means: file size = 32 + sealed length, and the GCM tag verifies.
  The host reads a file only after its size has reached that value.
- The size is about 50 bytes larger than the payload. There is no padding.

### 6.3 Chunk payload and the final file

- Each data chunk is **one gzip member** holding **whole rows**. Concatenated
  gzip members form a valid `.gz` file. So the host's output is simply the
  decrypted chunk payloads appended in index order. No re-compression is needed.
- Formats (`-fmt`):
  - `csv` (default): RFC 4180, UTF-8, `\n`. The header row is in chunk 0 only.
  - `jsonl`: line 1 is `{"cols":[...]}`, then one JSON array per row. This keeps
    types (numbers, null) that CSV loses.
  - `text`: raw lines (ps text output), cut at line boundaries.
- Values are converted the same way as the shell's screen results (ISO times,
  decimal as text, binary as `base64:`), but **without** shortening (no short
  IDs, no cut cells, full times). The disk path is for full data.

### 6.4 Manifest (kind 2, sealed JSON)

Written after the last chunk has been cut, and sent like a chunk (attempt-named,
resent if lost).

```json
{"v":1,"xid":"9f2c...","job":7,"src":"sql","verb":"sql rpt","fmt":"csv",
 "cols":["id","status","amount","created"],"chunks":40,"rows":1000000,
 "plain":152345678,"gz":24801234,"sha256":"<of the concatenated .gz>",
 "redact":true,"created":"2026-12-21T10:00:00Z","name":"sql-rpt-20261221-1000"}
```

`name` is a suggested output file name made from the family, the alias and the
time only, never from query text.

### 6.5 Ack file (kind 4, sealed JSON, host -> remote)

The host writes it locally as `in\ack.gdk` through a temp file and a rename
(atomic, fast on the host). The helper reads it through the drive worker.

```json
{"v":1,"epoch":"<host collector start id>","t":"2026-12-21T10:03:12Z",
 "free":53687091200,
 "x":{"9f2c...":{"upto":17,"have":[19,20],"bad":[18],"done":false},
      "41aa...":{"done":true}}}
```

- `upto`: every chunk up to this index has been received and verified.
- `have`: chunks received after a gap. `bad`: chunks that failed to verify (to
  resend with the next attempt number).
- `done`: the manifest and every chunk arrived and the sha256 matched. The helper
  can then free its staging space.
- `free`: free bytes on the host volume. The sender stops when it falls under
  `-disk-host-min-free` (default 2 GB).
- The file is small (under 4 KB). Transfers that are done are dropped from it
  24 h after `done`.

## 7. Helper side: package `internal/disktalk`

### 7.1 Drive worker and watchdog (`drive_windows.go`)

This is the most important part. A call to a network redirector can block in
the kernel with no Go-level way to interrupt it.

- **Drive worker:** a goroutine that calls `runtime.LockOSThread()`, keeps a
  real handle to its own thread (`DuplicateHandle(GetCurrentThread())`), and
  runs drive operations one at a time from a channel. It uses raw syscalls
  (`CreateFileW`, `WriteFile`, `ReadFile`, `CloseHandle`,
  `GetFileAttributesExW`) so it knows exactly which thread is blocked.
- **Operations** are small and fixed: `stat(root)`, `mkdir(path)`,
  `create(path)` (`CREATE_NEW`, `GENERIC_WRITE`, share read),
  `write(h, buf)` (in pieces of `-disk-io-block`, default 1 MB; D0 decides),
  `close(h)`, `readSmall(path, max 64 KB)` (for `ack.gdk` and uploads).
- **Deadlines** for each operation:
  - create, stat, mkdir, close, readSmall: `-disk-op-timeout` (default 90 s);
  - write: `max(90 s, 4 x bytes / rate)` where rate is the current estimate.
- **Watchdog:** a timer per operation. On the deadline it calls
  `CancelSynchronousIo(threadHandle)` and waits a grace time of 10 s.
  - The call returns (usually `ERROR_OPERATION_ABORTED`): the operation counts
    as a **stall**. The chunk is retried later with attempt + 1 (never the same
    name, because the old handle may still finish writing on the host).
  - The call does not return: the worker is **abandoned**. Its goroutine and OS
    thread stay blocked. A new worker is started and `stuck` goes up by one.
  - `stuck >= -disk-max-stuck` (default 2): the drive goes to `down` for the rest
    of the helper's life, with the message "drive stuck; restart the helper
    after the RDP connection is healthy". This limits leaked threads.
- **Workers:** one per stream (`-disk-streams`, default 1), plus one small
  **control worker** for `ack.gdk` reads and probes. A slow data write then never
  delays reading the ack.
- **Exit:** helper exit, `Insert` x5 and session end never wait for a drive
  worker. They close the staging state and call `os.Exit`. D0 checks whether the
  process can exit while a thread is blocked in a redirector call. If it cannot,
  the docs say so and `goui helper stop` falls back to `TerminateProcess`.
- **Nothing else** in the helper (billboard, executor, jobs, shell) calls `os.*`
  on a `\\tsclient` path. A unit test greps the code for `tsclient` outside
  `internal/disktalk` (section 16).
- Non-Windows builds get a plain `os` implementation with the same interface, for
  tests.

### 7.2 Health and probe (`health.go`)

| State | Meaning | Sender behavior | Probe interval |
|---|---|---|---|
| `off` | no `-disk` flag | nothing | none |
| `unknown` | started, no operation done yet | probe first | at once |
| `ok` | the last operations finished within their deadlines | send | none (the sending itself is the probe) |
| `slow` | rate under `-disk-slow` (32 KB/s), or create/close over 15 s | send; smaller chunks (7.6) | none |
| `stalled` | an operation hit its deadline and was cancelled | pause; requeue the chunk | 30 s, then 60 s, then 2 min |
| `down` | root not reachable (`ERROR_BAD_NETPATH`, `ERROR_NETWORK_UNREACHABLE`, `ERROR_ACCESS_DENIED`, `ERROR_DEV_NOT_EXIST`), or too many stuck workers | pause | 60 s, backing off to 5 min (none after too many stuck workers) |

- **Probe** (on the control worker): `stat(root)`. When that works, `create` +
  `write` (about 60 bytes) + `close` of `out\p<rand8>.gdk`, sealed with
  `probeKey`, holding the helper's clock. The host collector notes when it sees
  the file, which gives the **end-to-end delay** (remote create until the host
  sees a complete file). The host deletes probe files.
- `disk status` (screen link) returns the state, the rate estimate, the last
  create, write and close latencies, `stuck`, and the last error code.
- Health changes are written to the helper log and to the billboard `-debug`
  line (for example `disk: slow 41 KB/s, job 7 12/40`). They are **not** shown
  in the GVC code colour. The colour keeps its meaning (black, red, amber).

### 7.3 Transfers and their states (`xfer.go`)

One transfer per job. It is stored in `xfer\<job>.json` and updated on every
state change. The write is local and atomic.

```
            cut done                 all chunks written         host ack done
 cutting ------------> sending -------------------------> sent --------------> done
    |                   |   ^                              |
    | producer error    |   | ack: bad/missing ->          | keep -disk-keep
    v                   v   |   resend (attempt+1)          v
  failed            waiting-host (window full / host       expired (staging removed)
                     free space low / no ack for 30 min)
                        |
   cancel (any state) -> cancelled (staging removed, host told through the manifest kind "cancel")
```

Per chunk the transfer keeps: `idx`, size, attempt, and state (`staged`,
`writing`, `written`, `acked`, `bad`). It also keeps the time and rate of the
last write.

### 7.4 Cutter (`cutter.go`)

- Producers (7.8) push **rows** (or text lines) into the cutter.
- The cutter writes them into a gzip member (`compress/gzip`, level 6). When the
  member's compressed size reaches the current target (7.6), or the producer
  ends, it closes the member, seals it with `xferKey`, and writes
  `stage\<xid>\c<idx6>` to local disk.
- Rows are never split across chunks. A single row larger than the maximum chunk
  size (16 MB) fails the job with "row too large for the disk path".
- **Local caps** (so a big job cannot fill the remote's disk):
  - `-disk-job-max` (default 2 GB compressed per transfer); over it, the job
    fails with "result larger than -disk-job-max; filter or split it";
  - `-disk-spool-max` (default 5 GB for all staging); a new export is refused
    when staging is full;
  - free space on the remote's local volume is checked before each chunk
    (keep at least 2 GB free).
- The producer **never waits** for the sender. When a cap is reached, the job
  fails, and a SQL transaction is never held open because of a slow drive (R4).
- The manifest is cut after the last data chunk and has its own index
  (`man`).

### 7.5 Sender (`sender.go`)

- **Queue:** transfers in priority order, then first-in first-out.
  - class 0: interactive exports (`job export` of a spool under 4 MB);
  - class 1: bulk exports.

  The sender picks the next chunk from the best class each time, so a big
  export gives way to a small one **between chunks**.
- **Streams:** `-disk-streams` (default 1; D0 decides whether 2 helps). Each
  stream has its own drive worker and writes one chunk at a time:
  `create` -> `write` (in blocks) -> `close`.
- **Window:** bytes written but not yet acked must stay under `-disk-window`
  (default 512 MB). When the window is full, or there has been no ack for
  `-disk-ack-wait` (30 min), the transfer goes to `waiting-host` and stops
  writing. This protects the host disk when no collector is running.
- **Ack reading:** the control worker reads `in\ack.gdk` every
  `-disk-ack-every` (20 s) while any transfer is active, and every 5 min when
  idle. A missing or invalid ack file is not an error, only "no news". A sharing
  violation (the host is renaming it) is retried at the next round.
- **Retries:** a failed or stalled chunk is retried with attempt + 1 after a
  backoff of 10 s, 30 s, 2 min, 5 min, then every 10 min. After
  `-disk-give-up` (6 h) with no progress, the transfer is `failed`. The staging
  data is kept until `-disk-keep`, so `disk resume <job>` can try again.
- **Resend on request:** chunks listed in `bad` in the ack, or named by
  `disk resend <job> 18,20-22` on the screen link, are written again with
  attempt + 1.
- **No yield to the screen link by default.** If D0 shows that transfers slow
  down the GVC link noticeably, `-disk-yield` pauses writing while the executor
  is busy with a screen request (the existing work hook) and for 2 s after.

### 7.6 Chunk size (`sizing.go`)

```
rate      = EWMA of measured write throughput (bytes/s), alpha 0.3, start 25 KB/s
fixed     = EWMA of (create + close) latency, start 5 s
target    = -disk-chunk-target (default 30 s)
size      = clamp(rate * target, -disk-chunk-min 256 KB, -disk-chunk-max 16 MB),
            rounded down to 64 KB
efficiency ~ size / (size + rate * fixed)
```

| Rate | Chunk size at 30 s | Fixed 5 s, efficiency | Fixed 30 s, efficiency |
|---|---|---|---|
| 12.5 KB/s (100 kbps) | 375 KB | 86% | 50% |
| 62.5 KB/s (500 kbps) | 1.8 MB | 86% | 50% |
| 250 KB/s (2 Mbps) | 7.3 MB | 86% | 50% |
| 625 KB/s (5 Mbps) | 16 MB (cap) | 84% | 46% |

- When `fixed` grows over 10 s, the target rises to `3 x fixed` (at most 120 s),
  so efficiency stays around 75%. It goes back down when `fixed` falls.
- The **first** chunk of a transfer is always the minimum size, so the host sees
  progress early and the first measurement comes quickly.
- Chunks are cut ahead of sending, so a chunk's size uses the estimate at cut
  time. That is good enough. Sizes are not changed after cutting (R8).
- When the state is `slow`, the target is halved, so less is lost when a single
  write stalls.

### 7.7 Resume

| Event | What happens |
|---|---|
| Helper restart | `xfer\*.json` is loaded. Chunks in `writing` go back to `staged` with attempt + 1. A job that was still producing is `lost` (the jobs.go rule), and its transfer becomes `failed` with "producer lost", keeping the chunks already cut. Transfers that were fully cut carry on. |
| RDP disconnect | `\\tsclient` goes away -> `down`. Writes in progress fail or are cancelled by the watchdog. Probes back off. On reconnect a probe succeeds -> `ok` -> sending continues with the next attempt numbers. |
| Remote session locked | Behavior is set by `-disk-while-locked` (open question 13.3): `send` (default proposed: already-started transfers continue, no new jobs start, as today) or `pause`. |
| Host collector stopped or host rebooted | No ack -> after the window is full or `-disk-ack-wait`: `waiting-host`. Files already written stay in `out\`. When the collector starts it scans `out\` (local, fast), rebuilds its state from its journal and the files, and writes a new ack. |
| Host deleted the shared folder | The next create fails with path-not-found -> the helper recreates `<ns>\out\` once and resends every chunk that is not acked. |
| Link key changed | The host cannot open the chunks -> they are reported as `bad` with the reason `key`; `goui disk` prints a clear error. Nothing can be recovered; the job must run again. |

### 7.8 Bulk producers (integration with `internal/shellx`)

The jobs work (`jobs.go`, op 0x2A, in progress) already detaches long calls and
keeps a spool of up to 256 KB / 5000 rows. disktalk adds a second output: when a
call is made with `Opts.To = "disk"`, the job streams **every** row into the
cutter instead of stopping at the screen budget.

| Family | Bulk mode | Notes |
|---|---|---|
| `sql` | The .NET template gets a `bulk` switch: no `max_rows`; it writes CSV (or TSV with escaping) to stdout row by row; the helper parses each row, redacts it, and passes it to the cutter. Same guard, read-only intent, rollback and `CommandTimeout` (default 30 min for bulk, at most `-shell-job-timeout`). | The rollback transaction lasts only as long as the query and local writing, never as long as the drive transfer (R4). |
| `ps` | `-as table` streams CSV, `-as text` streams lines. No 50 MB stdout cap; the cap is `-disk-job-max`. | Family `ps` stays high risk; bulk does not change that. |
| `az` / `adf` recipes | Recipes with `continuationToken` paging (for example `adf.runs`, `adf.acts`) fetch **all** pages and emit rows. Plain `az` writes the projected JSON as `jsonl` rows when `--query` gives an array. | |
| any finished job | `job export <id>`: the existing spool is cut and sent. | 256 KB takes about 15 min on the screen link and about 20 s on the drive. |

- Redaction (`-shell-redact`, on by default) runs on every row before cutting.
  `-disk-raw` turns it off, and it is a **separate helper flag**: the host
  cannot ask for unredacted data unless the person who started the helper
  allowed it.
- The job's screen reply for a bulk call is the first rows (as today, cut to the
  caller's budget) plus the transfer fields (section 9.3). The host sees a
  preview at once and the full data later.

### 7.9 Helper flags

| Flag | Default | Meaning |
|---|---|---|
| `-disk PATH` | off | the shared folder as seen from the remote, for example `\\tsclient\G\goui-disk` |
| `-disk-streams N` | 1 | chunks written at once |
| `-disk-chunk-target` | 30s | wanted time per chunk |
| `-disk-chunk-min` / `-disk-chunk-max` | 256KB / 16MB | chunk size limits |
| `-disk-io-block` | 1MB | size of each `WriteFile` call |
| `-disk-op-timeout` | 90s | deadline for create, close, stat and small reads |
| `-disk-max-stuck` | 2 | abandoned workers before the drive is turned off |
| `-disk-slow` | 32KB/s | under this rate the state is `slow` |
| `-disk-window` | 512MB | written but not acked |
| `-disk-ack-every` / `-disk-ack-wait` | 20s / 30m | ack polling, and how long without an ack before waiting |
| `-disk-host-min-free` | 2GB | stop when the host reports less free space |
| `-disk-job-max` | 2GB | largest compressed result per transfer |
| `-disk-spool-max` | 5GB | all staging together |
| `-disk-keep` | 72h | staging kept after `done`, `failed` or `expired` |
| `-disk-give-up` | 6h | no progress for this long -> `failed` |
| `-disk-while-locked` | send | `send` or `pause` (open question 13.3) |
| `-disk-raw` | off | allow unredacted exports |
| `-disk-yield` | off | pause writing while a screen request runs |

## 8. Host side

### 8.1 Collector (`collector.go`)

The collector runs **inside `goui hub`** when `-disk-dir` is set, so it is up
whenever the hub is. It can also run alone as `goui disk collect`. It does not
need a screen session at all.

- **Watch:** `ReadDirectoryChangesW` on `<dir>\*\out\`, with a full rescan every
  10 s in case events are lost (the folder is local, so a scan is cheap).
- **For each `.gdk` file:**
  1. Read the header. If the size is under 32 + sealed length, the file is still
     being written: look again later. A sharing violation (the RDP client still
     has the file open) also means "later".
  2. Open with the right key. If the tag fails and the size has stopped changing
     for 2 min, mark the chunk `bad` (it goes into the ack) and move the file to
     `recv\<xid>\bad\` for diagnosis. Never trust anything inside a file that
     fails.
  3. Good chunk: if it is the next index, append the payload to
     `recv\<xid>\part.gz` and `fsync`. Otherwise store it as
     `recv\<xid>\c<idx6>` until the gap is filled. Keep the first good attempt
     and delete duplicates.
  4. Delete the chunk file from `out\` (local, fast). This frees the shared
     folder and is the only cleanup there is.
- **Ack:** write `in\ack.gdk` (temp + rename) after every 4 chunks, or every
  10 s while anything changed, and at once when a transfer completes or a chunk
  is `bad`.
- **Done:** when the manifest and every chunk are in, compute the sha256 of
  `part.gz` and compare it with the manifest. On a match, rename it to the
  output (8.4), write the audit line and set `done` in the ack. On a mismatch,
  ask for every chunk again with a new attempt number (this should never
  happen with tags, but it is a cheap check).
- **Journal:** `recv\<xid>\state.json` (chunks held, upto, manifest) so a host
  restart continues without losing anything.
- **Stale files:** an invalid `.gdk` file in `out\` whose size has not changed
  for `-disk-stale` (30 min) is deleted, and its index is reported in `bad`.
  Probe files are deleted after reading.
- **Free space:** the collector reports `free` in the ack. It also stops
  accepting new transfers (it leaves their chunks in `out\`) when the receive
  volume has less than `-disk-host-min-free`.

### 8.2 CLI

```
goui remote sql -to disk [-fmt csv|jsonl] "SELECT ..."        start a bulk export, print the preview and the job number
goui remote ps  -to disk -f export.ps1 [-as table|text]
goui remote adf runs -since 30d -to disk
goui remote job export <id> [-fmt ...]                         send a finished job's spool over the drive
goui remote job wait <id>                                      follow the job, then the transfer (screen polls), then print the output path
goui remote disk status [<id>]                                 helper view: health, rate, latencies, queue
goui remote disk probe                                         write a probe, report the end-to-end delay
goui remote disk resend <id> <chunks> | cancel <id> | resume <id>

goui disk collect [-disk-dir G:\goui-disk]                     run the collector alone
goui disk ls                                                   host view: transfers, chunks held, bytes, rate, ETA
goui disk get <id|xid> [-o file] [-gunzip]                     copy (or decompress) a finished result to a chosen place
goui disk drop <id|xid>                                        delete a received result and its journal
goui disk bench                                                phase D0: the measurement tool (section 15, D0)
```

- `-to disk` without a helper `-disk` fails on the host before typing (Hello
  Caps bit, section 9.1).
- `job wait` polls over the screen link (3 s, 5 s, then 10 s; each poll is its
  own hub request) for the job state, then for the transfer state. It also
  reads the local collector state directly, so it can show the host-side
  progress without using the link.
- `-o file.csv` decompresses. `-o file.csv.gz` copies as is.

### 8.3 MCP tools

Superseded: as built, the tools are `goui_remote_disk` (action `export`, `status`,
`probe`, `resend`, `cancel`, `resume`, `ack`), `goui_disk_received` (action `list`,
`get`, `drop`; `get` returns the path) and the `to: "disk"` argument of the remote
shell tools for bulk exports. The three names below were never built.

Same pattern as the other remote tools (they call `goui remote ...`):

- `goui_remote_export` (now `goui_remote_sql|ps|az|adf` with `to=disk`, or `goui_remote_disk` action `export` for a finished job): start a bulk SQL, ps or recipe export; returns the job
  number and the preview.
- `goui_disk_status` (now `goui_remote_disk` action `status`): helper health plus host progress for one job or for all.
- `goui_disk_get` (now `goui_disk_received` action `get`): when done, returns the output **path**, row count, size and
  sha256. **It never returns the file content.** An agent that wants to look at
  the data reads the file with its own tools, under the user's normal
  permissions.

### 8.4 Output files

- Default: `%LOCALAPPDATA%\goui\disk\recv\<xid>\<name>.<fmt>.gz`, folder ACL user
  only (the same helper that sets the shell's host files).
- Retention: 7 days by default (collector `Keep`; the `-disk-recv-keep` flag named here was not built), then deleted, with an audit line.
- `goui disk get -o` puts a copy where the user wants. If the target is under a
  OneDrive, Dropbox or Google Drive folder (known environment variables and
  paths), `goui` prints a warning and asks for `-force`.

## 9. Wire format on the screen link

### 9.1 Opcode and capability

```go
ExecDisk     uint8  = 0x2C // disk status/probe/export/resend/cancel/resume/ack/pull
HelloCapDisk uint16 = 4    // the helper was started with -disk (not necessarily healthy)
```

`ExecDisk` is registered only when `-disk` is given (the same posture as the
shell families). `IsDiskOp` sits next to `IsShellOp`.

### 9.2 Requests

`shellreq.DiskReq`:

```go
type DiskReq struct {
    Op     string `json:"op"`               // status probe export resend cancel resume ack pull
    ID     int    `json:"id,omitempty"`     // job number
    Chunks string `json:"chunks,omitempty"` // "18,20-22" for resend
    Fmt    string `json:"fmt,omitempty"`    // csv jsonl text
    Upto   int    `json:"upto,omitempty"`   // ack over the screen link (optional, faster than the ack file)
    UID    string `json:"uid,omitempty"`    // pull (phase D4)
}
```

`shellreq.Opts` gets `To string` (`"disk"`) and `Fmt string`.

Compact forms (`shellcodec.go`, the same rules: append-only tables, round trip
checked, used only when shorter):

```
ExecDisk:  sub byte (1 status, 2 probe, 3 export, 4 resend, 5 cancel, 6 resume, 7 ack, 8 pull) |
           [id uvarint] | sub-specific:
             export: fmt byte (0 none, 1 csv, 2 jsonl, 3 text)
             resend: count uvarint, then (start uvarint, len uvarint) ranges
             ack:    upto uvarint
             pull:   uid 8 bytes, sha256 prefix 8 bytes
Opts: the flags byte is full (0x80 is wait), so the as byte carries 0x40
      "extended options byte follows" (with 0x80 changed); the byte follows the
      options block: bit0 to disk, bits1-2 fmt, others reserved
```

Sizes: `disk status 7` is 3 bytes. `job export 7` is 4 bytes. `sql -to disk`
adds 1 byte to the SQL request.

### 9.3 Replies

Flat fields, appended to the jsonb key table, so a status reply stays around
40-60 bytes:

```json
{"job":7,"xs":"send","xc":12,"xn":40,"xb":7340032,"xt":24801234,
 "kbs":180,"eta":95,"disk":"ok","rows":1000000}
```

| Key | Meaning |
|---|---|
| `xs` | transfer state (`cut`, `send`, `waitHost`, `sent`, `done`, `failed`, `cancel`, `expired`) |
| `xc` / `xn` | chunks acked / total (total is 0 while still cutting) |
| `xb` / `xt` | bytes acked / total compressed bytes |
| `kbs` | current rate in KB/s |
| `eta` | seconds left, from the rate (null when unknown) |
| `disk` | helper drive health (7.2) |
| `lat` | `[create, write per MB, close]` in ms, `disk status` only |
| `stuck` | abandoned workers, `disk status` only |
| `xid` | full transfer id, only with `-full-ids` (the host also learns it from the manifest) |

New jsonb keys: `xs`, `xc`, `xn`, `xb`, `xt`, `kbs`, `eta`, `disk`, `lat`,
`stuck`, `xid`, `fmt`. New jsonb values: `send`, `cut`, `sent`, `waitHost`,
`expired`, `slow`, `stalled`, `down`, `csv`, `jsonl`.

## 10. Throughput and time model

Data rate on the drive (payload, before the per-file cost):

| Link | KB/s | MB per hour | 25 MB (1M rows, gz) | 250 MB (10M rows, gz) |
|---|---|---|---|---|
| 100 kbps | 12.5 | 45 | 33 min | 5.6 h |
| 500 kbps | 62.5 | 225 | 7 min | 67 min |
| 2 Mbps | 250 | 900 | 1.7 min | 17 min |
| 5 Mbps | 625 | 2,250 | 40 s | 7 min |

Add about 15-25% for the per-file cost (7.6), and the first-byte delay once.
For comparison, the screen link at about 300 B/s moves about 1 MB per hour.

Rule of thumb for users: **under about 100 KB, use the screen link; from 100 KB
to about 50 MB, use the drive for interactive work; above that, run it as a
background export and collect it later.** `goui remote ... -stats` prints the
estimate for both paths when the size is known.

CPU: gzip level 6 compresses about 30-60 MB/s on one core and AES-GCM runs over
1 GB/s, so the drive is always the bottleneck.

## 11. Failure modes

| Scenario | Detection | Behavior |
|---|---|---|
| Create takes 40 s, then works | latency measured | counted in `fixed`; chunk target grows (7.6) |
| Write hangs | write deadline | `CancelSynchronousIo` -> `stalled`; retry with attempt + 1 after backoff |
| Cancel does not free the thread | grace time exceeded | worker abandoned, `stuck++`; at the limit -> `down` until restart |
| RDP client disconnected | `ERROR_BAD_NETPATH` / `ERROR_DEV_NOT_EXIST` | `down`; probe with backoff; resume on reconnect |
| RDP client minimized or the host is asleep | writes slow down or stall | same as stall; resume when the client is awake |
| Half-written chunk left on the host | size under the header length, unchanged for 30 min | host deletes it, reports `bad`; helper resends with attempt + 1 |
| Two attempts of the same chunk both arrive | both verify | host keeps the first good one and deletes the other |
| Chunk tampered with or corrupted | GCM tag fails | `bad`, moved to `bad\`, resent; repeated failures (3) fail the transfer with "integrity" |
| A file someone else put in `out\` | unknown name or tag fails | ignored, deleted after `-disk-stale`, logged |
| Host disk full | collector `free` low, or write error `ERROR_DISK_FULL` on the remote | `waiting-host`; resume when space is back |
| Host collector not running | no ack for 30 min, or window full | `waiting-host`; nothing is lost while the staging data is kept |
| Remote local disk full | free space check before cutting | job fails with a clear message; no partial transfer starts |
| Helper crashes during cutting | job `lost` on restart | transfer `failed` (producer lost); chunks already sent stay valid; run the job again |
| Helper crashes during sending | `writing` chunks found on restart | resent with attempt + 1 |
| Link key rotated mid-transfer | tags fail with every key | `bad` with reason `key`; transfer cannot complete; clear error |
| Drive redirection disabled by policy | probe at start fails with access denied or no `\\tsclient` | `down`; `disk status` explains; Caps bit stays set, but `-to disk` gets an immediate error from the helper |
| Screen link down, drive up | (the sender does not depend on the screen) | transfers finish; the host collects them; status is visible with `goui disk ls` |

## 12. Host setup

1. **A dedicated folder on a local host disk,** for example
   `C:\goui-share\goui-disk`, ACL for the user only. **Not** inside OneDrive or
   any synced folder, not a network drive, and excluded from Windows Search
   indexing.
2. **Redirect only that folder, not `C:`.** RDP redirects whole drives, so map
   the folder to its own letter and redirect only that letter:
   - `subst G: C:\goui-share` at logon (a scheduled task or a logon script), or
     a small VHDX mounted as `G:` (survives reboots, and the size limits how
     much can land there);
   - in the `.rdp` file: `drivestoredirect:s:G:\;`, or in mstsc: Local Resources
     -> More -> Drives -> only `G:`. Windows App has the same setting per
     connection.
   - D0 checks that a `subst` drive is offered for redirection by the client in
     use. If not, use the VHDX.
3. **Antivirus:** chunks are ciphertext, so scanning them finds nothing, but it
   can add close latency. D0 measures it. Any exclusion is an IT/security
   decision and is **not** part of this plan by default.
4. **Remote:** start the helper with `-disk \\tsclient\G\goui-disk`.
5. **Host:** start the hub with `-disk-dir G:\goui-disk` (or `goui disk collect`).
6. **Check:** `goui remote disk probe` reports the end-to-end delay, and
   `goui disk ls` shows the probe as received.

## 13. Security and compliance

Read with [remote-link.md](remote-link.md) "Security notes" and
[plan-powershell-helper.md](plan-powershell-helper.md) section 7. This is a
regulated environment: every item is a requirement.

1. **Default off.** No `-disk`, no `ExecDisk`, no Caps bit, and `-to disk` is
   refused.
2. **Bulk export needs compliance sign-off before use on production data.** It
   moves whole datasets (possibly customer or financial data) from the remote
   environment to the host PC. This is a bigger step than the shell's small,
   capped screen results. Until sign-off, use only test data and synthetic data.
3. **Encryption on the share:** every file is AES-256-GCM with keys from the link
   key. Anyone who can read the share (the host's other processes, a sync tool,
   a backup) sees only ciphertext. Plaintext exists only on the remote's local
   staging (already holding the data) and in the host's receive folder (user-only
   ACL, retention).
4. **Authentication of the share:** the host accepts only files that open with
   the right key. Anyone who can write into the share can at most delay a
   transfer, never inject data. The remote reads only `ack.gdk` (and, in D4,
   uploads and requests), all sealed and authenticated, and acts on nothing that
   fails to open.
5. **Redaction on by default** (Luhn card numbers, e-mail addresses), applied
   before cutting. `-disk-raw` is a helper-side flag; the host cannot turn
   redaction off.
6. **No arbitrary file export.** There is no "send remote file X". Only job
   results leave. A `files` family with allowlisted roots would need its own
   review (open question 13.7).
7. **Audit, both sides, no data:**
   - helper `audit.jsonl`: `disk.export` (job, xid, family, verb hash, fmt, rows,
     plain bytes, gz bytes, sha256, redact flag) and `disk.done` / `disk.failed`
     / `disk.cancel`;
   - host `%LOCALAPPDATA%\goui\disk\audit.jsonl`: `recv.done` (xid, job, rows,
     bytes, sha256 check, output path), `recv.copy` (`disk get -o` target),
     `recv.delete` (retention or `drop`).
8. **Limits:** `-disk-job-max` per transfer. A per-day volume cap (`-disk-day-max`)
   is a candidate if compliance asks for one (open question 13.4).
9. **Locked session:** the helper never starts new work while locked (existing
   rule). Whether already-started transfers may continue is open question 13.3.
10. **Upload and request paths (D4)** add host -> remote data and commands over
    the share. They use the same allowlists, families, audit and sealing as the
    screen link. They need their own review before they are built.

## 14. Design choices considered

### 14.1 Rename to mark completion

A temp name and a rename (as in godisktalk) costs one more round trip per chunk
on the slow side, and a rename can hang like any other call. Self-validating
sealed chunks give the same guarantee for free. **Rejected.**

### 14.2 Hashes over the screen link

Sending each chunk's sha256 over the screen link would authenticate the chunks
without encryption, but it costs 32 bytes per chunk on the slowest path and needs
the screen to be up. AES-GCM per chunk authenticates and also hides the data on
the share. **Rejected;** only the manifest's total sha256 is checked, and it is
also returned in `disk status` when the host asks.

### 14.3 The drive as an `rdpbridge.Transport` for frames

godisktalk's `DirTransport` has the right shape, and the Link would make it
reliable. But round trips of seconds to minutes would make every command that
slow, the Link's ack and retransmit timers are tuned for the screen, and
directory polling by sequence names still costs a call per poll. It could be a
**fallback carrier** when the screen link is impossible, but that is a separate
project. **Not in this plan.**

### 14.4 Stream one big file instead of chunks

One file has the least fixed cost, but a stall in the middle loses everything
since the last good byte, and there is no way to append after a reconnect
without reading the remote file back. **Rejected;** chunks with adaptive size get
most of the efficiency.

### 14.5 Directory listing on the remote to find acks or requests

A listing can return thousands of entries through a slow channel and is the
call most likely to hang. **Rejected;** one fixed-name ack file and sequence-named
requests.

### 14.6 Running the drive writes in a child process

A child process would isolate stuck I/O, but a process blocked in a redirector
call often cannot be killed either, and it adds process start costs.
`CancelSynchronousIo` plus abandoned threads is simpler. D0 checks whether that
is enough. **Kept as the fallback** if D0 shows that cancel does not work.

## 15. Relation to godisktalk

| godisktalk | disktalk |
|---|---|
| A whole job queue on the share: `jobs/<id>/main.json`, `state.json`, `log.log`, `result.json`, heartbeats, agents registry, schedules | Only sealed data files and one ack file. Control stays on the screen link. |
| The agent polls and lists folders on the share | The remote never lists; it opens known names only. |
| Plaintext JSON on the share | AES-GCM sealed, keys from the link key. |
| Temp + rename for each file on the share | No renames on the slow side (14.1); the host side (local) still uses temp + rename for `ack.gdk`. |
| Separate binary with third-party dependencies (go 1.26) | Inside goui, standard library only (go 1.22). |
| Approvals, cron schedules | Out of scope; D4 may add a sealed request queue for unattended runs. |

What we **reuse** as ideas (written again, not imported): sequence-named files so
no listing is needed (`transport.DirTransport`), rename with retry on Windows
sharing violations (`shared.retryReplace`, used on the host side), and process
tree kill (already in `shellx/procjob_windows.go`).

The two can share one redirected drive in separate folders
(`G:\talkdisk` and `G:\goui-disk`).

## 16. Testing

Unit tests (no remote needed):

| Test | Covers |
|---|---|
| `format_test.go` | seal/open round trip for each kind; a flipped bit in the header, the payload or the tag is rejected; wrong key; truncated file; torn header (CRC); nonce uniqueness across (kind, index, attempt) |
| `cutter_test.go` | rows never split; the concatenated chunk payloads decode as one gzip stream equal to the input; CSV header only in chunk 0; jsonl first line; size target honored within one row; `-disk-job-max` fails cleanly; an oversized row fails |
| `sizing_test.go` | EWMA, clamps, 64 KB rounding, a larger target when `fixed` is high, halved when `slow` |
| `sender_test.go` | with a fake drive (`fsys` interface): latency, a hang that ends on cancel, a hang that never ends (worker abandoned, `stuck` limit -> `down`), `ERROR_BAD_NETPATH`, disk full, sharing violation on the ack; priorities (a small export overtakes a big one between chunks); window and `waiting-host`; attempt numbers grow; resend from `bad`; give-up timer |
| `xfer_test.go` | persisted state; helper restart turns `writing` into `staged` with attempt + 1; a lost producer gives `failed` |
| `collector_test.go` | in a temp folder: chunks out of order, duplicates, a partial file that grows, a stale partial file, a wrong-key file, the probe, a sha256 mismatch, journal restart, the ack file written atomically, deletion after consumption, a low free-space stop |
| `e2e_test.go` | the helper sender and the host collector on one temp folder, through a "slow folder" shim (delays, random stalls, a 30 s disconnect): a 50 MB synthetic export arrives intact with the same sha256 |
| `drive_windows_test.go` | the watchdog on a real blocked call: `WriteFile` to a named pipe whose server never reads blocks; `CancelSynchronousIo` must free it within the grace time |
| `shellcodec_test.go` (extend) | `DiskReq` compact round trip for every sub-op; the extended options byte; JSON fallback |
| `notsclient_test.go` | greps the source: no `tsclient` path use outside `internal/disktalk` (rule R5) |

Live tests (opt-in, like the other `*_live_test.go`): `GOUI_LIVE_DISK=1` with
`GOUI_LIVE_DISK_REMOTE` (the `\\tsclient` path, seen from the remote) and
`GOUI_LIVE_DISK_DIR` (the same folder on the host). They send synthetic random
data only (never real data), and print sizes and timings only.

## 17. Phases and tasks

### Phase D0: facts about the real drive (no code merged except the bench tool)

`goui disk bench` (helper side, read-mostly, writes only into its own test folder
and deletes its own files at the end) measures, and prints a table to paste into
metrics-and-tuning.md. It is built (with `-short` for a compact summary), and
`scripts\Measure-Disk.ps1` runs it in the remote session and leaves the report on
the share. The measurements below are still to do:

- [ ] Is `\\tsclient\<X>` there? Which client (mstsc or Windows App)? Does
      Group Policy allow drive redirection? Does a `subst` drive get offered?
- [ ] Latency (median and p95 over 20 tries) of: `GetFileAttributesEx` on the
      root, `CreateFile` of a new file, `CloseHandle` after 1 MB and after 16 MB,
      rename, delete, listing a folder with 10 and with 1000 entries, reading a
      1 KB file.
- [ ] Throughput of one 64 MB file written in blocks of 64 KB, 256 KB, 1 MB and
      4 MB; with and without `FILE_FLAG_WRITE_THROUGH`.
- [ ] Throughput with 1, 2 and 4 files written at once.
- [ ] The same while the billboard is busy (a screen request running) and while
      idle: does one slow down the other, and by how much?
- [ ] End-to-end delay: remote `CloseHandle` until the host sees the full size;
      whether the host can read the file while the RDP client still holds it.
- [ ] Disconnect in the middle of a write: which error, after how long, and does
      the call hang?
- [ ] `CancelSynchronousIo` on a blocked `CreateFile`, `WriteFile` and
      `CloseHandle` over RDPDR: does it work? Can the process exit while one is
      blocked?
- [ ] Host antivirus: close latency with and without scanning (measure only; no
      exclusion without IT).
- [ ] Any size limit per file, and the longest path.
- [ ] Is the redirected host drive local or itself a network share?

Done when the table is in metrics-and-tuning.md and the defaults in 7.9 are
confirmed or changed.

### Phase D1: format, drive worker, sender, collector (export of existing jobs)

- [x] `internal/disktalk`: keys, the sealed format, names, `fsys` interface,
      the Windows drive worker and watchdog, health and probe.
- [x] Cutter, transfer store, sender (1 stream, priorities, window, ack reading,
      retries, attempts), adaptive sizing.
- [x] Host collector (in `goui hub` and `goui disk collect`), journal, ack file,
      cleanup, assembly and sha256 check, output files with ACLs and retention.
- [x] Op 0x2C with `status`, `probe`, `export`, `resend`, `cancel`, `resume`,
      `ack`, `pull`, `install`; compact form; jsonb keys; Caps bit 4.
- [x] `goui remote job export`, `goui remote disk ...`, `goui disk ls|get|drop|bench`.
- [x] Audit lines on both sides.
- [ ] Done when `job export` of a 256 KB spool arrives on the host with a
      matching sha256 on the real remote, survives an RDP disconnect and
      reconnect in the middle, and the screen link stays usable the whole time
      (a `ctx show` during the transfer answers within its normal time).

### Phase D2: bulk producers

- [x] `Opts.To` / `Opts.Fmt` and the extended options byte.
- [x] SQL bulk template (stream, no row cap), ps streaming (table and text),
      recipe paging to the end, plain az to jsonl.
- [x] Redaction on every row; `-disk-raw` (helper side only).
- [x] Preview rows plus transfer fields in the first reply; `job wait` follows the
      transfer. `-stats` shows the estimate for both paths: not built.
- [x] MCP tools.
- [ ] Done when a 1,000,000-row synthetic SQL export (a generated `SELECT` from
      a numbers table, no real data) arrives complete, the SQL transaction ends
      before the transfer does, and the time is within 30% of the D0 model.

### Phase D3: speed and resilience

- [x] Several streams (`-disk-streams`), `-disk-yield`; whether they help is a
      D0 question.
- [x] Ack over the screen link (`disk ack`) when a session is open, so the window
      moves faster than the 20 s ack file.
- [x] Dashboard: drive health, rate and transfers in the metrics page.
- [x] Collector watches the shared folder (`ReadDirectoryChangesW`, with the
      timer as fallback) instead of scanning only every 2 s.
- [ ] Long-run test: 8 hours with random disconnects, a helper restart and a host
      restart; every transfer ends `done` or has a clear reason.

### Phase D4 (reviewed and approved): host -> remote

- [x] **Uploads and install (built, -disk-update):** the host seals a file into
      `u<uid>-<idx>.gdk` in `in\` and sends `disk pull <uid>` with its sha256
      (about 50 bytes in compact form). The helper reads them through the drive
      worker, checks the sha256 and stages them; `disk install` then replaces
      goui itself (the old exe kept, then a restart) or a plugin exe the helper
      was configured with - never a path the host names. `sql -f @<uid>` and
      `ps -f @<uid>` use an upload as the query or script (a unique prefix of
      the id is enough).
- [x] **Request queue (built, -disk-queue):** sealed `r<16hex>.gdk` requests and
      a fixed-name head `q.gdk`, read by name (no listing), with the same ops,
      families, allowlists and audit as the screen link (the helper calls the
      same executor). Replay protection: the helper persists the last sequence
      number in `disk\queue.json` and only moves forward. This allows unattended
      work when no screen session is open. The small reply comes back as a sealed
      `out\res\r<seq>-res.gdk` (`disk queue -wait <s>` prints it); big results use
      `-to disk`. The owner approved the build (13.10).

## 18. Open questions (owner: the user, and compliance where marked)

1. **Compliance:** may whole query results (possibly customer or financial data)
   be exported to the host PC through the redirected drive? Under which limits,
   redaction and retention? Who signs off?
2. **Compliance:** is AES-GCM on the share with keys derived from the link key
   enough, or is a separate key (or a hardware-backed one) required?
3. **Compliance / operations:** may transfers continue while the remote session
   is locked (`-disk-while-locked send`), or must they pause?
4. **Compliance:** is a per-day volume cap needed, and what value?
5. Which drive letter and folder will be redirected, and is it a local disk of the
   host? Is a `subst` drive or a VHDX acceptable on the host?
6. Does Group Policy on the remote allow drive redirection for this user (D0)?
7. Is a `files` family (send an allowlisted remote file) wanted later? It is not
   in this plan.
8. Are uploads and the disk request queue (D4) wanted at all?

## 19. Files to add or change

| File | Change |
|---|---|
| `internal/disktalk/` (new) | `keys.go`, `format.go`, `names.go`, `fsys.go`, `drive_windows.go`, `drive_other.go`, `health.go`, `cutter.go`, `sizing.go`, `xfer.go`, `sender.go`, `ack.go`, `collector.go`, `assemble.go`, `audit.go`, `bench.go`, later `upload.go`, `queue.go`; tests as in section 16 |
| `internal/w32` | `CancelSynchronousIo`, `DuplicateHandle` of the current thread (if not already there) |
| `internal/shellreq/shellreq.go` | `DiskReq`; `Opts.To`, `Opts.Fmt` |
| `internal/rdpbridge/ops.go` | `ExecDisk 0x2C`, `HelloCapDisk 4`, `IsDiskOp` |
| `internal/rdpbridge/shellcodec.go`, `argcodec.go` | compact `DiskReq`; extended options byte |
| `internal/jsonb/jsonb.go` | appended keys and values (9.3) |
| `internal/shellx/jobs.go`, `service.go` | bulk mode: route rows to the cutter; transfer fields in job status |
| `internal/shellx/sql.go`, `ps.go`, `recipes.go`, `az.go` | streaming producers (D2) |
| `cmd/goui/remote.go` | helper `-disk*` flags; register `ExecDisk`; Caps bit |
| `cmd/goui/remote_disk.go` (new) | `goui remote disk ...`, `job export`, `-to disk` handling |
| `cmd/goui/disk.go` (new) | `goui disk collect|ls|get|drop|bench` |
| `cmd/goui/hub.go` | run the collector when `-disk-dir` is set |
| `internal/mcp/remote_disk.go` (new), `tools.go` | MCP tools (8.3) |
| `docs/` | `disk.md` (user guide, when D1 ships); updates to protocol.md, operations.md, remote-link.md (security), testing.md, metrics-and-tuning.md (D0 table), plan-powershell-helper.md section 11 (points here) |
