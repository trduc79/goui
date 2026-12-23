# The disk path: big results over the redirected drive

The screen link carries commands and small results (a few hundred bytes a second). A result
of a few hundred KB or more would take hours. This path sends it through the folder the RDP
client redirects into the remote session (`\\tsclient\<X>\...`), which moves about 12 KB/s to a
few MB/s. The screen link stays the control plane; the drive is only the data plane. The design
and the reasons are in [plan-disktalk.md](plan-disktalk.md). This page is how to use what is built.

**Status:** Phase D1 is built and tested on this machine (a local folder, a simulated slow and
hanging drive, and a real blocked Windows call). Phase D2 (`-to disk` for SQL, az, the ADF recipes
and ps tables) is built and was tested against a real SQL Server in Docker (see "Testing"). It has
**not** been run on the real remote,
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
goui remote disk ack 7 12                        tell the helper chunks 0..12 arrived (frees its window now)
goui remote job wait 7                           follow the job, then its transfer, and print the result path
goui disk ls                                     what the host has received
goui disk get 7 -o pay.csv                       copy the result (a name ending .gz stays compressed)
goui disk drop 7
```
`goui dashboard` shows the disk path's drive health, rate and transfer totals next to the link
metrics (the helper's and the host's records; open http://localhost:8787).

`goui disk bench -disk-dir <the share as this machine sees it>` measures the drive (Phase D0):
latency of stat, create, close, read, rename, delete and listing, and throughput at several block
sizes, with FILE_FLAG_WRITE_THROUGH and with several files at once. It writes only in its own
folder and deletes it, and prints a table for metrics-and-tuning.md. Run it inside the remote
session; the end-to-end delay and a disconnect need the host and are printed as notes.
`-short` prints a few compact lines instead (rates in MB/s, one latency line in ms, the drive
state), for when the numbers have to be retyped somewhere.
`scripts\Measure-Disk.ps1` runs it for you (goui.exe next to the script), adds the environment facts
(session, PowerShell, redirected drives, free space) and leaves the whole report on the share for the
host: `.\Measure-Disk.ps1 -Share \\tsclient\G\goui-disk`.

A job comes from any shell call that ran long (see "Jobs" in shell.md). `job export` sends what the
job **kept** (up to 256 KB / 5000 rows: values are as the job shaped them, times and ids may be
the short forms, and `more` says if rows were left out). For the whole result, use `-to disk`.

### The whole result: `-to disk`
```
goui remote sql -host rpt -to disk [-fmt csv|jsonl] "SELECT ..."
goui remote az  -to disk ...        goui remote adf runs since=7d -to disk
```
The result does not come back in the reply (no 200 rows, no 6 KB budget). The reply is one small
row (`rows`, `chunks`, `bytes`, `fmt`, `disk`); the call runs as a job like any other, so the job
number is the transfer's number for `disk status`, `disk ls` and `disk get`.
- **sql** streams: PowerShell prints each row as it reads it and the helper cuts chunks as the rows
  arrive, so a result of millions of rows is never held in memory. It is still a read-only
  connection with a rolled-back transaction and the SELECT guard. The output carries an end marker:
  a query that dies half way (or a helper that stops reading) makes the transfer **fail**, never
  look complete. `-cols` does not apply (choose the columns in the SELECT).
- **az, adf and the other recipes, ps as=json** export the whole table the command produced (all
  REST pages are followed). They are not streamed: the helper holds the table first. `-changed`
  and write actions refuse `-to disk`.
- **ps as=table or text** is streamed: CSV records (or text lines) go to the cutter as PowerShell
  prints them, so the capture limit does not apply. The script ends with a marker, and a script
  that dies half way makes the transfer **fail**, never look complete; a script that calls `exit`
  skips the marker and counts as a failure too (let it end instead), and so does a script whose
  last output has no trailing newline (the marker would join it). `-cols` and `-fmt csv|jsonl`
  apply as they would to a reply.
- **Redaction** is applied to every cell exactly as a reply would (card numbers masked) unless the
  operator turned it off.
- **Speed.** The rows are formatted by a small compiled class (`Add-Type`): 120,000 rows of ten
  mixed columns (22 MB) were read and cut in 4 s on this machine against SQL Server 2022 in Docker.
  Where `Add-Type` is not allowed (constrained language mode) the script falls back to a
  PowerShell loop that writes the same lines, about 2,500 rows/s. The drive is then the limit.
- The limits are the disk path's: `-disk-job-max` (default 2 GB, compressed bytes of one transfer), free space, and the
  call's job timeout (`-shell-job-timeout`, default 30 minutes).

### Updating goui or a plugin (host -> remote)
The share can also carry files the other way, but only when the helper allows it with
`-disk-update` (off by default: the disk path alone never brings code to the remote).
The usual way to update the helper is `goui remote update` (MCP `goui_remote_update`),
which wraps `put -install goui` with the checks around it: see "Updating the helper" in
[operations.md](operations.md). The steps below are what it runs.
```
goui remote update [file]                              the same as put -install goui, checked (default: this goui.exe)
goui remote disk put goui.exe -install goui            replace the helper itself, then restart it
goui remote disk put edgeai.exe -install plugin:edge   replace a configured plugin exe
goui remote disk put data.zip                          only stage the file on the remote
```
- `put` needs `-disk-dir` (the share on this machine); it finds the helper's namespace folder, or
  takes `-ns <8 hex>`. It seals the file in 1 MB chunks into `in\u<uid>-<idx>.gdk` with a key from
  the link key, then sends `disk pull <uid>` (about 50 bytes) with the file's sha256.
- The helper reads the chunks by their known names (never a listing), checks the sha256, and keeps
  the file (with a record of its hash) under the shell state folder, `disk\uploads\<uid>\` (default
  `%USERPROFILE%\goui\shell`). The host then removes the chunks from the share. Staged uploads are
  removed after `-disk-keep`, and the area is capped at 1 GB.
- `install` is a second request: `goui` renames the running exe to a `.old` file, puts the upload in its
  place and restarts the helper; a plugin exe is replaced the same way (the old one kept as
  `.old`) and takes effect when the plugin restarts.
- `sql -f @<uid>` and `ps -f @<uid>` use a staged upload as the query or script (a unique prefix
  of its id is enough, at least 4 hex digits; `-f` is what marks it, so a script that merely starts
  with `@deadbeef` still runs as written). The helper reads the file, so nothing of it crosses the
  link; only a verified upload (its sha256 still matches) is accepted.
- Both steps are audited on the helper (`disk.upload`, `disk.install`).

### Running requests with no session open (queue)
When the helper was started with `-disk-queue`, the host can leave requests in the share and the
helper runs them without a screen session, for example an export while nobody is watching:
```
goui remote disk queue -op sql -arg '{"host":"rpt","query":"SELECT ...","to":"disk"}'
```
- `-op` is the family (sql, az, ps, recipe, job, ctx, disk) and `-arg` the request JSON that family
  would have received over the link (what `goui remote ...` sends).
- Each request is sealed with a key from the link key, so only the link key holder can queue one,
  and it runs through the same executor: the same families, allowlists, guards and audit as a
  screen request.
- Requests run in sequence, at most once in normal use: the helper saves the position in
  `disk\queue.json` **before** it runs a request, so a crash does not run it twice, and a copied
  request file cannot run again. If that local file is lost, the current generation runs again (a
  local mishap, not something the host can cause), and the helper audits it.
- `q.gdk` on the share is the queue's head - keep it; it also carries the generation's base (the
  host's clock when it started), so restoring an old head cannot replay old requests. Deleting it
  starts a new generation at seq = the clock, which the helper jumps to.
- A request that fails is not retried (the error is in the helper's audit): queue it again.
- `-arg` is the request JSON as the family's helper handler expects it; only the helper's checks
  apply to it (the host does not plan it like `goui remote` does).
- The small reply comes back as a sealed file in `out\res\` (the collector ignores that folder):
  add `-wait 60` to `disk queue` and it is printed (or its error). Big data still goes the normal
  way: use `-to disk` (or export a finished job) and collect it with `goui disk ls`.
- The queue runs while the session is locked too (that is the point of unattended work).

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
- **Uploads are opt-in.** They need `-disk-update`; every upload is sealed with a key from the link
  key and its sha256 is checked before the helper keeps it, and an install only replaces goui
  itself or a plugin path the helper was configured with (never a path the host names).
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
  families when the job was shaped; `-disk-raw` (a helper flag only) turns it off for the disk path.

## Testing
The unit tests need nothing. The live tests need a SQL Server and are skipped unless set:
```
docker run -d --name goui-sql-test -e ACCEPT_EULA=Y -e MSSQL_SA_PASSWORD=<a password> -p 127.0.0.1:14333:1433 mcr.microsoft.com/mssql/server:2022-latest
set GOUI_TEST_SQL_ADDR=127.0.0.1,14333
set GOUI_TEST_SQL_PW=<the password>
go test ./internal/shellx -run Docker -v
```
Use `127.0.0.1`, not `localhost` (Docker publishes IPv4 only and the client tries IPv6 first). They
run the real PowerShell template and the real disk path with the helper and the collector sharing
one temp folder; they check every value type, quoting, NULLs, the SHA-256 of what arrived, the
fallback formatter, a failing query, a wrong password (no secret in the message) and a cancel in
the middle of a stream (no process left behind).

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
| `-disk-raw` | off | do not redact card numbers and e-mail addresses in disk exports (helper side only; the host cannot ask for it) |
| `-disk-streams` | 1 | chunks written to the drive at once (more only if the bench shows a gain) |
| `-disk-yield` | off | pause disk writes while a screen request runs, and 2 s after |
| `-disk-update` | off | allow host uploads over the disk path, and installing them as goui or a plugin |
| `-disk-queue` | off | run sealed requests the host leaves in the share (the same ops and families as the link) |

Host: `goui remote hub -disk-dir DIR [-disk-recv DIR]`, `goui disk collect|ls|get|drop`.

## MCP tools
`goui_remote_disk` (status, probe, export of a finished job, resend, cancel, resume, ack) and
`goui_disk_received` (list, get, drop on this machine) run the same `goui remote disk` and
`goui disk` commands. They never return the data: `get` names the local gzip file and the model
opens it with its own tools. The export tool needs `-disk` on the helper.
`goui_remote_update` (check, install) runs `goui remote update`: it compares the helper's goui
build with this one and, with the user's OK, installs this build (or a given file) there. It
needs `-disk` and `-disk-update` on the helper.

## Not built yet
- **D0** measurements on the real drive: `goui disk bench` is built, but it has not run on the real
  remote, and the table is not in metrics-and-tuning.md yet. The defaults above are estimates from
  the plan. Antivirus and disconnect behaviour still need a person.
- **D3** the long run test.
