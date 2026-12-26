# Operations

## Setup
1. Make the link key: `goui remote keygen` on one machine, `goui remote keyimport`
   on the other (see "The link key" below). Other settings can go in a `.env`
   file in the same folder as `goui.exe`: goui loads it at start (only `GOUI_*` and `EDGEAI_*` names, and a
   variable already set in the environment wins). `.env` is gitignored; never
   commit or print it.
   A long-lived process (the hub, an MCP server) also finds a variable set
   **after** it started: `GOUI_*`/`EDGEAI_*` values are read, in order, from the
   process environment, the `.env` next to `goui.exe`, the Windows user
   environment and the Windows machine environment (`internal/envx`). The
   value itself is never logged; `goui remote hub -credentials` shows only
   names and sources.
2. Build with `.\build.ps1` (vet, tests, `bin\goui.exe`).
3. Copy the **same** exe to the remote session and run `goui helper serve`.
   Stop any running hub first (`goui remote hub -stop`). Copy it by hand only
   this once: start the helper with `-disk <path> -disk-update`, and every later
   build reaches it with `goui remote update` (below).

## The link key
Both sides need the same `GOUI_LINK_KEY`. Nobody has to see it:

1. On one machine (normally inside the remote session): `goui remote keygen`. It
   makes 32 random bytes, writes them to your Windows user environment
   (`HKCU\Environment`, no admin), reads them back to check, and copies them to
   the clipboard, marked to stay out of clipboard history and cloud sync.
2. Copy nothing else. On the other machine: `goui remote keyimport`. It takes the
   key from the redirected clipboard, stores and checks it the same way, and
   clears the clipboard. Text that is not a key is refused and left alone.
3. Compare the two fingerprints.

If the clipboard is redirected in one direction only, run `keygen` on the side the
clipboard can be copied from.

**Rotating** is the same two steps again. Running processes keep the old key until
they restart, so after `keyimport`, in this order:

1. Remote session: click **Restart** on the helper's billboard (or stop it and run
   `goui helper serve` again).
2. This PC: `goui remote hub -stop` (the next command starts it again). Restart
   `goui dashboard`, `radar serve` and `disk collect` if they run.
3. `goui remote ping`.

Do the helper restart in the session: once this PC has the new key,
`goui remote restart` cannot reach a helper that still has the old one.

Old copies do not win over the new key. Both commands remove a `GOUI_LINK_KEY`
line from the `.env` next to `goui.exe` (every other line is kept), and record a
hash of each replaced key under `HKCU\Software\goui`. goui passes over those
values wherever it finds them, such as in a terminal opened before the rotation
(an elevated goui does not: restart it from a new terminal). Other programs and
older goui builds know nothing of that list, so open a new terminal for them. A
`.env` elsewhere (say the repo root, for `build.ps1`) is not edited.

Clipboard history on the receiving PC may still record what clipboard
redirection delivers; clear it with Win+V if it is on.

## Settings (environment)
Names are read as described in Setup (process environment, `.env` next to
`goui.exe`, Windows user and machine environment). `.env.example` lists the
common ones. "Where" says which machine reads it: **host** (this PC: `goui
remote ...`, the hub, the MCP server, the dashboard), **helper** (inside the
remote session) or both. A flag, where there is one, wins over the variable.

| Variable | Where | Meaning |
|---|---|---|
| `GOUI_LINK_KEY` | both | the shared link key (`goui remote keygen` / `keyimport`, see "The link key"); must be equal on both sides |
| `GOUI_STRICT=1` | host | same as `-strict`: never press Enter unless the target was just verified |
| `GOUI_CODE_RESISTANCE` | both | billboard code error correction `low` (default), `medium`, `high`; must match |
| `GOUI_KEEP_ALIVE`, `GOUI_KEEP_ALIVE_FOR` | host | same as the hub's `-keep-alive` (default `5m`; `0` = off) and `-keep-alive-for` (default `0`, no end); see "Keep-alive" below |
| `GOUI_REMOTE_INPUT` | host | input mode of every remote command: `background` (default), `foreground` or `auto` (same as `-input`; the MCP remote tools follow it) |
| `GOUI_DEBUG=1` | helper | only the logging of `-debug`; it turns on no capability |
| `GOUI_SESSION_TIMEOUT` | helper | same as `-session-timeout`, e.g. `45s` |
| `GOUI_SHELL` | helper | same as `-shell` (`az`, `sql`, `ps`, `cmd`) |
| `GOUI_SQL_<ALIAS>_SERVER`, `_DATABASE`, `_AUTH`, `_USER`, `_PASSWORD`, `_TRUST_CERT` | helper | one block per SQL alias for `-shell sql` ([shell.md](shell.md)) |
| `GOUI_DBX_<ALIAS>_PROFILE`, `GOUI_DBX_<ALIAS>_HOST` | helper | a Databricks workspace for the `dbx.*` recipes: the CLI profile (a person logged in with `databricks auth login`) and the workspace host |
| `GOUI_BLOB_ALLOW` | helper | allowlist `account/container[/prefix],...` for the `blob.*` recipes (they never read blob contents) |
| `GOUI_FIX_LEASE_ALLOW` | helper | narrower allowlist of blobs whose lease the `fix.lease` recipe may break (needs `-fix lease`; preview, then confirm) |
| `GOUI_EDGE_DOWNLOAD_EXTENSIONS` / `GOUI_EDGE_DOWNLOAD_PATTERNS` | host | optional case-insensitive download allowlists for `goui edge keep-download` / `goui_edge_keep_download`; entries are comma/semicolon-separated or a JSON string array. Extensions may omit the leading dot. Explicit `--extension` / `--pattern` or MCP `extensions` / `patterns` override the corresponding list; supplied selector fields are AND, entries in a list are OR. Approval still requires confirmation and exactly one blocked item must match |
| `GOUI_EDGE_DOWNLOAD_DIR` | host | Edge's downloads directory (default `%USERPROFILE%\Downloads`); after Keep, goui verifies the exact nonzero file exists there before reporting success |
| `GOUI_CYBERARK_<ALIAS>_USERNAME`, `_VM`, `GOUI_CYBERARK_URL` | host/helper integration | compatibility names consumed by edgeai's CyberArk workflow; goui itself does not drive CyberArk pages. Goui's native role is fallback Keep approval in Edge Downloads only |
| `GOUI_PS_EXE` | helper | PowerShell program for `ps` (same as `-shell-exe`) |
| `GOUI_DISK` / `GOUI_DISK_DIR` | helper / host | the bulk-data folder as the remote / this PC sees it ([disk.md](disk.md)) |
| `GOUI_EDGEAI`, `EDGEAI_STATE_DIR` | helper | path of `edgeai.exe`; edgeai's state folder |
| `GOUI_EDGEAI_PROFILE` | helper | same as `-edgeai-profile` |
| `GOUI_GODISKTALK` | helper | path of `godisktalk.exe` for the godisktalk plugin ([plugins.md](plugins.md)) |
| `GOUI_PLUGIN_BLOCKLIST` | host or helper | file of disabled plugins (default `~/goui/plugins-disabled.json`) |
| `GOUI_AUDIT_FILE` | host | the audit log of portal actions and remote commands (default `~/goui/audit.jsonl`, rotated at 4 MB) |
| `GOUI_JOBS_DIR` | host | the job store the queue and the portal share (default `~/goui/jobs`) |
| `GOUI_PORTAL_TOKEN` | host | bearer token for the portal's actions (same as `goui dashboard -token`) |
| `GOUI_RADAR_DIR` | host | the Radar folder the `radar_*` MCP tools read and write |
| `GOUI_RADAR_URL`, `GOUI_RADAR_TOKEN` | host | where the dashboard finds the Radar hub (default `http://127.0.0.1:8788`) and its token |

The test-only variables (`GOUI_*_LIVE`, `GOUI_ROUNDS`, `GOUI_TYPE_DELAY`,
`GOUI_EDGE_PROFILE`, ...) are in [testing.md](testing.md).

## Helper (`goui helper serve`)
| Flag | Default | Meaning |
|---|---|---|
| `-debug` | off | turn on every optional capability ([shell.md](shell.md#-debug-everything-on)), show the last 5 log lines under the code and log plugin metrics. `GOUI_DEBUG=1` does only the logging |
| `-dwell` | 150ms | least time per code of a burst |
| `-task-timeout` | 2m | longest one task; the light is yellow meanwhile if the task drives windows |
| `-max-parallel` | 2 | commands that may run at once when none drives windows (shells, az, sql, disk); one that drives windows (app, Teams, plugin) always runs alone |
| `-session-timeout` (env `GOUI_SESSION_TIMEOUT`) | 30s | end a session after this idle time (0 = never) |
| `-stop-key` | insert | press 5x quickly to stop the helper |
| `-wake-keys` | F15,F16 | up to four of F13 to F24, registered as hotkeys and counted (see `goui remote wake-probe`); `off` for none |
| `-plugin-allow plugin:cap` | none | turn on an opt-in plugin capability (`edge:clone`, `edge:eval`, `edge:screenshot`, `godisktalk:write`; see `goui plugins`); repeatable. `-edge-eval` and `-edge-clone` are the older spellings of the first two |
| `-plugin-exe plugin=path` | search | a plugin's program path (older: `-edgeai`) |
| `-plugin-profile plugin=profile` | none | default profile of a plugin; repeatable |
| `-edgeai-profile`, `-ep` | none | default edgeai profile when there are several (env `GOUI_EDGEAI_PROFILE`); a call can override it |
| `-plugin-start` | true | start a plugin's hub when it is not running (older: `-edge-start`) |
| `-shell families` | none | turn on shell commands: `az` (also the adf, dbx and blob recipes), `sql`, `ps`, `cmd` (comma list; env `GOUI_SHELL`); see shell.md. `sql` also needs `GOUI_SQL_<ALIAS>_*` in the `.env` |
| `-shell-exe`, `-shell-pwsh`, `-az-exe` | search | program paths for PowerShell 5.1, PowerShell 7 and Azure CLI |
| `-shell-max-bytes`, `-shell-max-rows` | 6KB, 200 | default size of a reply (a call can ask for another) |
| `-shell-ps-ttl`, `-shell-cmd-ttl` | 60m | `ps` and `cmd` stay available this long after the helper starts, then they are refused (0 = never) |
| `-shell-ps-clm` | off | run `ps` scripts in Constrained Language mode |
| `-shell-audit` | full | audit log: `full` (arguments, SQL and script text), `hash` (hash of the request only), `off` |
| `-shell-redact` | true | mask card numbers and e-mail addresses in `ps` results |
| `-shell-script-cache` | 32 | `ps` scripts kept in memory so the host can run them again by hash (0 = none) |
| `-disk PATH` and `-disk-*` | off | the disk (bulk) path, see [disk.md](disk.md) |
| `-shell-adf-write` | off | allow the adf write actions `rerun` and `cancel` (preview, then confirm token) |
| `-shell-adf-rest` | true | ADF recipes call the ADF REST API directly from the helper (az is the fallback) |
| `-shell-dir` | `~/goui/shell` | context file, audit log, stored job results |
| `-shell-wait` | 15s | how long a call waits before it becomes a background job (a call can ask for up to 100s) |
| `-shell-jobs`, `-shell-job-timeout`, `-shell-keep` | 2, 30m, 24h | jobs running at once, longest job, how long finished jobs are kept |
| `-keep-focus` / `-focus-interval` | true / 5s | keep the billboard focused (skipped while busy) |
| `-focus-idle` | 5s | do not retake focus while the mouse or keyboard was used in the VM less than this ago (0 = retake at once) |
| `-fix lease` | off | allow the `fix.lease` recipe (break a blob lease listed in `GOUI_FIX_LEASE_ALLOW`; preview, then confirm token) |
| `-radar <radar.json>` | off | run the Radar watch from this schedule file inside the helper (the host can only pause, resume or force a run; see plan-radar.md) |
| `-module`, `-quiet` | 6, 2 | module size in px and quiet zone in modules (a 216 px code); give the host the same values |
| `-code-resistance` | low (env `GOUI_CODE_RESISTANCE`) | billboard code error correction `low`, `medium` or `high`; must equal the host's |
| `-dock` | off | hide the billboard while no session is open and keep a small tab that is only a code; with `-debug` it also shows a greeting that changes every 2 s while the helper runs (below) |
| `-dock-after`, `-dock-trial` | 8s, 10m | how long after a session, key or click the board docks; a helper never woken shows the board again after the trial and stays shown |
| `-x -y -corner -margin -w -h` | br, 16, fitted (260x236 and the 44 px button bar) | billboard placement and size |

### One helper per session

A helper starts only when no other helper of the same or a newer build runs in
its Windows session. Start a newer build and it stops the older one first: it
closes the older helper's board, and ends the process if it has not exited
after 5 seconds, so commands that helper was still running are cut off. Builds
are ordered by commit time; a helper from before this rule counts as older.
Stopping a helper that runs elevated needs the new one to be elevated too.

To replace a newer helper with an older build, stop the newer one first (its
**Stop** button).

### Docking (`-dock`)

With `-dock` the billboard leaves the screen while nothing needs it: when no
session is open, or during a session once a task has run for 5 s with nothing
typed or sent (the time the host has to read the command's ack). A small
topmost tab stays in the corner of the work area; its code says where the board
is, whether a person is using the session, and which `-wake-keys` wake it.

- The host wakes the board before it knocks: the wake keys, posted with the
  focus technique, then a posted click on the tab. With the session in front, or
  for foreground input, it clicks the tab for real. Clicking the tab yourself
  also brings the board back.
- **During a task.** The helper brings the board back, without taking the
  focus, before it sends a result, an ack or output; the host clicks it before
  typing as usual. Before the host sends on an open session (stdin, the next
  command, goodbye) it wakes a board whose tab says "docked in a session",
  before the send's time limit starts. While a task that drives windows runs
  the tab says "busy": the host waits, and the board only docks if it does not
  have the focus. A held result waits while a person uses the session.
- Before docking the code is red for 1.5 s; a key or a click cancels it.
- The helper docks only after a host that can wake it has connected, so an
  older host is never locked out. `-debug` does not turn docking on.
- **In use.** While a person uses the session (`-focus-idle`, default 5 s; 0
  turns this off) the tab says "in use": the host sends nothing and retries
  until the command's time runs out, the keep-alive skips its ping, and a wake
  is held. The helper reads only the session's last-input time (no hooks). It
  cannot tell a person typing into or clicking the billboard or tab from the
  host, and input injected by another program looks like a person.
- Every dock and wake is logged.

### A person in the session and window tasks

With or without `-dock`, a task that drives windows (snapshot, act, teams,
plugin, restart, probe-focus) is not started while a person is using the
session; it starts once the session has been quiet for `-focus-idle` (0 turns
this off). Shells, CLI, SQL and disk ops are not delayed.

- The host does not get a message while a task is held: the helper logs it, and
  with `-dock` the tab says "in use".
- The hold ends at the task timeout, or 30 s before the host's own `-timeout`,
  whichever is first (1 minute for the disk queue). Then the task fails with
  "the remote session is in use; the task was not started" and never runs
  later. Cancelling on the host does not reach a held task unless the session
  is closed, so it may still start within that time.
- With one worker, commands queued behind a held task wait too.
- If a person starts working during a task, it stops before the next real
  keystroke, chord or click and says how much was typed. Plugin programs,
  posted and UI Automation actions (teams, background act) and restart cannot
  be interrupted. It takes about 0.6 s to tell a person from goui's input.

The billboard has **Stop** and **Restart** buttons, and **Plugins** (restart plugins: a row to pick one plugin or all; see plugins.md) when a plugin has a hub that can be stopped. The helper acks the
goodbye before exiting a session and sends results from a goroutine so it
still hears goodbye while a result is unacked.

## Host (`goui remote <sub>`)
Subcommands: keygen, keyimport, ping, apps, snapshot, teams-snapshot, act, restart (the
helper), teams (status, chats, open, read, scroll, search, clear-search,
snapshot), `edge` and `plugin <name>` (plugins.md), `az`, `ps`, `cmd`, `ctx`,
`adf`, `recipe`, `sql`, `job` (shell.md), `disk` (disk.md), `update`, `keepalive` (below), hub, paste,
probe-input (dev: the decoy probes of plan-stealth-input.md), wake-probe (dev:
posts the helper's wake keys with each technique and reads from the helper
which arrived; `-front` brings the session forward for the run).
Useful flags: `-direct` (skip the hub), `-stats` (default true), `-type-delay`,
`-timeout 3m`, `-chat`, `-limit`, `-direction`, `-steps`, `-query`, `-tab`,
`-app`, `-o`, `-max`, `-action -name -type -nth -value -foreground` (act: force real input),
`-module`, `-quiet`, `-stop-key`, `-hwnd` (which session window),
`-edgeai-profile`/`-ep` (edge, plugin), `-input foreground|background|auto`
(env `GOUI_REMOTE_INPUT`) with `-technique`, `-strict` (env `GOUI_STRICT`) and
`-code-resistance` (env `GOUI_CODE_RESISTANCE`). (`-search-mode` belongs to the
local `goui teams search`, not to `goui remote teams`.)
`goui remote paste` types clipboard text into the foreground remote session
(hotkey Ctrl+Alt+Shift+V) when clipboard sharing is unavailable; no helper.

## Updating the helper (`goui remote update`)
The helper should run the same goui build as the host. Every helper says its
build in its hello (the commit, the one on its billboard), and the host compares
it with its own:

- `goui remote update -check` (MCP `goui_remote_update`, action `check`) pings
  the helper and prints both builds. It changes nothing.
- A remote command whose helper runs another build prints a line saying so
  (with `-stats`, the default), and an error from such a helper ends with the
  same note, so a model calling the MCP tools sees it too. A helper from before
  builds were reported is "an older goui build".
- `goui remote update [file]` (MCP action `install`) brings the helper to this
  goui build, or to `file`'s:
  1. it pings the helper for its build, and stops if the helper already runs
     that one (`-force` sends it anyway);
  2. it asks `file` for `goui version`: a file that does not answer like goui
     is not installed as the helper;
  3. it sends the file over the disk path and installs it
     (`disk put -install goui`, [disk.md](disk.md)): the helper renames its exe to
     `goui.exe.<time>.old`, puts the new one in its place and restarts. A
     restarting helper (also `goui remote restart`) keeps its board until the
     host has stopped typing, at most 7 s, so no key arrives after the window
     is gone;
  4. it waits (`-restart-wait`, 2m) until the helper answers on the new build,
     and prints it. If the helper does not come back, start it again in the
     session; the `.old` file is the previous build, to go back to.
- It needs the helper started with `-disk <path> -disk-update` (once, by hand)
  and `GOUI_DISK_DIR` on this PC; without them it stops and says which is missing.
- `-target plugin:<name> file` replaces a plugin's exe in the session the same
  way (no build check; it takes effect when the plugin restarts).
- When: after rebuilding goui here (restart the hub and the MCP server too, they
  keep the old binary), after a merge that changes code the helper runs, or when
  a note says the builds differ. It replaces the program running on the remote
  machine, so an agent asks the user before it installs.

## Safe typing
Typing goes to the remote session only while the billboard is seen focused
(black). Before each line the host clicks the code, types in 24-char pieces,
and requires a black sighting between pieces. If the code turns red (focus
lost) typing stops. A locked session is refused. Emergency stop: **Insert x5**.
A line begins with an extra Enter, which ends a half-typed line left in the
board, only when one may be there (first line of a connection, after a probe or
an interrupted line).

## Hub
`goui remote hub [-reuse 15s] [-idle 30m] [-stop] [-status] [-reload]
[-credentials] [-stop-key] [-strict] [-disk-dir DIR] [-disk-recv DIR]
[-keep-alive 5m] [-keep-alive-for 0]` is one background process holding one helper
session so commands reuse it instead of reconnecting (connect about 1.4 s,
goodbye about 0.8 s). Commands run one at a time (FIFO). It auto-starts on the
first `goui remote ...` call. Unix socket `~/goui/hub.sock`, log
`~/goui/hub.log`, authenticated by a hash of the key. Stop it before replacing
`goui.exe`.

- `-credentials` lists which credential variables are set and where they come
  from (process, `.env`, user or machine environment), never their values.
- `-reload` re-reads the link key from every configured source and adopts the
  first value that differs from the one in use, re-reads the plugin manifests,
  then closes the helper session so the next command reconnects. It reports
  only what changed.
- `-disk-dir` (env `GOUI_DISK_DIR`) runs the disk collector inside the hub and
  `-disk-recv` says where received results are kept (default
  `%LOCALAPPDATA%\goui\disk\recv`); see [disk.md](disk.md).
- If a hub was started with an old key and a caller presents the key that the
  environment now holds, the hub adopts it (and logs that it did) instead of
  refusing. A key that matches neither is still refused.

- `-keep-alive` (env `GOUI_KEEP_ALIVE`, default `5m`) configures automatic
  keep-alive after the first successful helper connection. Set it to `0` to
  disable; see "Keep-alive" below.

## Keep-alive (`goui remote keepalive`)
The VM's idle policy (a Remote Desktop / AVD "idle session limit", or the
screen lock) counts keyboard and mouse input that comes in through the Remote
Desktop client. goui's typing counts as such input, so the session stays up while goui
is in use. After a long quiet spell the VM disconnects or signs out, and the
helper has to be started again by hand. The keep-alive stops that from happening:

```powershell
goui remote keepalive on              # explicitly ping after 5m, for 8h
goui remote keepalive on -every 10m -for 0   # every 10m, until turned off or the hub stops
goui remote keepalive                 # status: on/off, end time, last ping
goui remote keepalive off
```

MCP: `goui_remote_keepalive` (action `on`, `off` or `status`; `every`, `for`).

- Automatic keep-alive starts after the first successful helper connection.
  The hub sends the ordinary `ping` when the Remote Desktop window has been
  inactive for `-every`, or it is foreground and the whole PC has had no
  keyboard/mouse activity for that long (30s to 1h; keep it under the VM's
  limit). Commands reset the timer, so while goui is busy no ping is sent.
- The ping always uses **background input**, whatever `-input` or
  `GOUI_REMOTE_INPUT` says: it never brings the session forward. It follows
  safe typing (keys go out only while the billboard is seen focused), so it
  cannot type into another window in the VM. Each ping is a line in the
  remote audit log and in `~/goui/hub.log`.
- It waits while this PC is locked (nothing can be typed then; it pings again
  once it is unlocked), and it skips a ping while the session window is in
  front and the keyboard or mouse was used within the interval (the VM sees
  that input already).
- It pings the window, code settings and technique of the last command that
  reached the helper (or those given to `keepalive on`: `-hwnd`, `-module`,
  `-quiet`, `-code-resistance`, `-technique`, `-type-delay`).
- Automatic keep-alive runs with no fixed end by default (`-for 0`). The
  explicit `remote keepalive on` command still defaults to 8h. Manual `off`
  suppresses automatic restart for the lifetime of that hub process. The
  status says when and why it ended. While it is on, the hub does not exit
  for `-idle`.
- A failed ping (session minimized or closed, helper gone) is logged and shown
  in the status; keep-alive keeps trying at each interval. It cannot bring
  back a session that has already disconnected or a helper that has stopped.
- `goui remote hub -status` shows the keep-alive state after the hub's own.
- The VM's idle limit is an IT security control. Keep `-every` below the VM
  limit, and use `GOUI_KEEP_ALIVE=0` where automatic activity is not allowed.

Plugins re-read their environment (`GOUI_EDGEAI`, `EDGEAI_STATE_DIR`,
`GOUI_PLUGIN_BLOCKLIST`, ...) on every call, so a value set in Windows after
the helper started is picked up without restarting it. Manifest files are
re-read when they change (path, size or modification time), so a new or edited
JSON file is picked up on the next plugin call. Helper flags (`-plugin-allow`,
`-plugin-exe`, ...) still need a helper restart.

## Browsing results
Dashboard (the web portal): `goui dashboard [-addr localhost:8787] [-dir]
[-token]` (see [metrics-and-tuning.md](metrics-and-tuning.md) and
[portal.md](portal.md)).

## Teams window selection
goui uses the Teams window already open (visible, not minimised, foreground
preferred) and never launches Teams or restores it from the tray when a window
exists. Multiple profiles are supported.

## Troubleshooting: blank or half-drawn billboard
Seen on the remote: the billboard showed only the top rows of the code and was
white below, so the host reported that the code was not visible. Cause: the window
was drawn straight on the screen (erase to white, then the code row by row) and a
remote desktop client can send, and then keep, a half-drawn frame. The billboard
now draws into a memory bitmap and copies it in one step, never erases to white,
and repaints itself every 2 seconds, so a lost or torn frame heals by itself. If
an older helper is stuck that way, press **Restart helper** on the billboard (the
bar is still clickable when the code is blank), or restart it from the host by
clicking the button.
