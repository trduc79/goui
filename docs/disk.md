# The disk path: big results over the redirected drive

The screen link carries commands and small results (a few hundred bytes a second). A result
of a few hundred KB or more would take hours. This path sends it through the folder the RDP
client redirects into the remote session (`\\tsclient\<X>\...`), which moves about 12 KB/s to a
few MB/s. The screen link stays the control plane; the drive is only the data plane. The design
and the reasons are in [plan-disktalk.md](plan-disktalk.md). This page is how to use what is built.

**Status:** Phase D1 is built and tested on this machine (a local folder, a simulated slow and
hanging drive, and a real blocked Windows call). It has **not** been run on the real remote,
and the measurements of Phase D0 (how the real drive behaves) are still to do. See "Not built yet".

## Set up
1. **Host:** a folder on a local disk, not in OneDrive or any synced folder, for example
   `C:\goui-share\goui-disk`. Redirect only that folder as its own drive (`subst G: C:\goui-share`
   and redirect `G:` only; see plan section 12).
2. **Remote:** `goui helper serve -shell sql,az -disk \\tsclient\G\goui-disk ...`
3. **Host:** `goui remote hub -disk-dir G:\goui-disk` (the collector runs inside the hub), or
   `goui disk collect -disk-dir G:\goui-disk` on its own. `GOUI_DISK_DIR` and `GOUI_DISK`
   set the same from the environment.
4. **Check:** `goui remote disk probe` writes a small file; `goui disk ls` and the hub log show
   when the host saw it.

## Use
```
goui remote job export 7 [-fmt csv|jsonl|text]   send the stored result of job 7
goui remote disk status [7]                      drive health and transfers (rate, ETA)
goui remote disk resend 7 18,20-22               write chunks again (a new attempt)
goui remote disk cancel 7 | resume 7
goui disk ls                                     what the host has received
goui disk get 7 -o pay.csv                       copy the result (a name ending .gz stays compressed)
goui disk drop 7
```
A job comes from any shell call that ran long (see "Jobs" in shell.md). `job export` sends what the
job **kept** (up to 256 KB / 5000 rows: values are as the job shaped them, times and ids may be
the short forms, and `more` says if rows were left out). Streaming a whole table beyond that
(`-to disk`) is Phase D2, not built.

Results are gzip files (`.csv.gz`, `.jsonl.gz`, `.txt.gz`) in `%LOCALAPPDATA%\goui\disk\recv\<id>\`,
checked against the SHA-256 in the manifest before they are called done. `-o file.csv` decompresses.
A `-o` target inside OneDrive, Dropbox or Google Drive is refused without `-force`.

## How it stays safe and robust
- **Default off.** Without `-disk` the helper registers no op 0x2C and sets no capability bit.
- **Sealed files.** Every file on the shared folder is AES-256-GCM with keys derived from the link
  key; the header is authenticated. Anyone who can read the folder sees ciphertext; anyone who can
  write to it can delay a transfer but never inject data (a file that does not open is ignored).
- **One gate to the drive.** All drive calls run on a worker locked to an OS thread with a deadline;
  at the deadline `CancelSynchronousIo` frees a thread blocked in the redirector (tested against a
  real blocked pipe write). A worker that does not come back is abandoned; after
  `-disk-max-stuck` (2) the drive stays off until the helper restarts. Nothing else in the helper
  touches the drive (a test greps for it).
- **The remote only creates and writes.** It never lists, renames or deletes on the drive; it reads
  one small file, the host's `ack.gdk`. The host deletes what it consumed.
- **Resume everywhere.** Chunks are cut to the remote's local disk first, so a stalled drive never
  holds a database connection. Chunk content is fixed; retries use a new attempt number in the name.
  A helper restart, a host restart or an RDP reconnect continue where they stopped.
- **Limits** (helper flags, defaults in brackets): `-disk-job-max` (2GB per transfer),
  `-disk-spool-max` (5GB staging), `-disk-window` (512MB written but not acknowledged),
  `-disk-host-min-free` (2GB), `-disk-give-up` (6h without progress), `-disk-keep` (72h).
  Chunk size adapts to the measured rate (`-disk-chunk-target` 30s, `-disk-chunk-min/max`).
- **Audit, both sides, no data:** the helper's `audit.jsonl` gets `disk.export`, `disk.done`,
  `disk.failed`, `disk.cancel`; the host's `%LOCALAPPDATA%\goui\disk\audit.jsonl` gets `recv.done`,
  `recv.copy`, `recv.delete`.
- The owner confirmed that data may leave the remote for the host and that the environment is
  managed and audited (plan-powershell-helper.md section 13). Redaction is applied by the shell
  families when the job was shaped; `-disk-raw` is not built.

## Helper flags
| Flag | Default | Meaning |
|---|---|---|
| `-disk PATH` (env `GOUI_DISK`) | off | the shared folder as seen from the remote |
| `-disk-chunk-target` | 30s | wanted time per chunk |
| `-disk-chunk-min`, `-disk-chunk-max` | 256KB, 16MB | chunk size limits |
| `-disk-io-block` | 1MB | bytes per `WriteFile` |
| `-disk-op-timeout` | 90s | deadline of one drive operation |
| `-disk-max-stuck` | 2 | abandoned workers before the drive is off |
| `-disk-slow` | 32KB | under this rate per second the drive counts as slow |
| `-disk-window` | 512MB | written but not acknowledged |
| `-disk-ack-every`, `-disk-ack-wait` | 20s, 30m | ack polling; silence before waiting for the host |
| `-disk-host-min-free` | 2GB | stop when the host reports less free space |
| `-disk-job-max`, `-disk-spool-max` | 2GB, 5GB | per transfer, all staging |
| `-disk-keep`, `-disk-give-up` | 72h, 6h | staging retention; no-progress limit |

Host: `goui remote hub -disk-dir DIR [-disk-recv DIR]`, `goui disk collect|ls|get|drop`.

## MCP tools
`goui_remote_disk` (status, probe, export of a finished job, resend, cancel, resume) and
`goui_disk_received` (list, get, drop on this machine) run the same `goui remote disk` and
`goui disk` commands. They never return the data: `get` names the local gzip file and the model
opens it with its own tools. The export tool needs `-disk` on the helper.

## Not built yet
- **D0** measurements on the real drive (latency, throughput, antivirus, disconnect behaviour). The
  defaults above are estimates from the plan.
- **D2** `-to disk` producers (SQL streaming with no row cap, ps streaming, az/recipe paging); `-disk-raw`;
  the compact binary form of the request (it is a JSON request of about
  30 bytes after `Pack`); the extended options byte.
- **D3** several streams, `-disk-yield`, `disk ack` over the screen link, the dashboard, the long run
  test; `ReadDirectoryChangesW` (the collector rescans every 2 s instead).
- **D4** host to remote uploads and the request queue (needs its own review).
