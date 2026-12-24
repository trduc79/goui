# Bringing an offline tool into the remote session

How to put a portable command-line tool (a zip) onto the Remote Desktop
session's machine when that machine has **no internet** and is **hardened**
(it may have no `tar`, no PowerShell and no script host). The helper's
`disk unzip` op (PR #110) unpacks the zip with Go's own `archive/zip`, so no
tool on the remote is needed to expand it.

The `powershell-portable` and `git-portable` skills are two uses of this flow;
read this first, then the skill for the specific tool.

## Before anything: get permission and check preconditions

- A hardened image usually has PowerShell (and often `tar`) **removed on
  purpose**. Bringing a runtime back is a change to that machine's security
  posture. Confirm the machine's owner (IT/security) allows it before you
  start. A checkbox in this tool is not that approval.
- The helper must run a goui build with the `disk unzip` op and be started with
  `-disk <path> -disk-update`, with `GOUI_DISK_DIR` set on the host. Check with
  `goui remote update -check`; if it is behind, update it first (see
  [operations.md](operations.md), "Updating the helper").
- Everything below runs in the **background** input lane (the default since
  PR #109): the session stays behind the user's windows. Confirm with a
  foreground sample if in doubt, but do not switch to foreground to "make it
  work".

## Steps

1. **Download on the host, verify, never run from the download dir.** Fetch the
   tool's official release zip into its own empty folder. Verify its SHA-256
   against the publisher's checksum, and the signature of the main `.exe` where
   the publisher signs it. Treat the download as untrusted data.

2. **Send it over the share.**

   ```powershell
   goui remote disk put <tool>.zip        # prints the upload id, e.g. af27d4bb...
   ```

   The helper re-checks the SHA-256 on arrival and stages the file; it does not
   run it. A big file can take a while and the host may report a timeout while
   the transfer keeps going — re-check with the staged path rather than resending
   blindly.

3. **Pick an absolute destination.** The `disk unzip` op takes a **literal
   absolute path**; it does not expand `%LOCALAPPDATA%` or `~`. Read the value
   first, then build the path:

   ```powershell
   goui remote cmd -c "echo %LOCALAPPDATA%"
   # -> C:\Users\<user>\AppData\Local  ; use e.g. ...\Programs\<tool>\<version>
   ```

4. **Unpack with the helper.**

   ```powershell
   goui remote disk -timeout 600s unzip <upload-id> -to <abs dir>
   ```

   It re-verifies the staged file's SHA-256, refuses path-traversal entries, is
   bounded (50k files, 2 GB total, 1 GB per file) and is audited as
   `disk.unzip`. The staged upload is kept, so you can retry to another path.

5. **First run is slow; that is expected.** The first launch of a freshly
   extracted tree pays cold JIT and, more importantly, a Windows Defender scan
   of the new files. On a loaded VM that can exceed the helper's task timeout
   and every command crawls for a few minutes. Give long `-timeout` values, use
   `-wait` so a slow call becomes a background job you poll with
   `goui remote job get`, and retry transient `context deadline exceeded` and
   `no hello within 15s`. Warm runs are fast.

6. **Wire the environment (persistently).**
   - For a short value (a `GOUI_*` var, or a PATH that stays well under 1024
     characters) use `setx`:

     ```powershell
     goui remote cmd -c "setx GOUI_PS_EXE \"%LOCALAPPDATA%\Programs\pwsh\7.7.1\pwsh.exe\""
     ```

   - To give the tool **priority on PATH**, prepend its folder. Read the current
     per-user PATH first and keep the rest:

     ```powershell
     goui remote cmd -c "reg query \"HKCU\Environment\" /v Path"
     goui remote cmd -c "setx Path \"%LOCALAPPDATA%\Programs\<tool>\<ver>;<the rest>\""
     ```

     If the existing PATH is long, write it with `reg add ... /t <its type> /f`
     instead, so `setx`'s 1024-character truncation cannot corrupt it.
   - Also append the `GOUI_*` var to the helper's `.env` (next to its exe, found
     with `wmic process where "name='goui.exe'" get ExecutablePath`). **Append
     only; never read the file** — it holds the link key. Use `>>` and confirm
     the new line is at the start of its own line with
     `findstr /b /c:"GOUI_PS_EXE="` (that reveals only the tool path, not the
     key). The helper's `dotenv` loads `.env` at startup, so this makes a
     restart pick the var up even when the restart inherits a stale environment.

7. **Restart the helper so it reads the new environment.** A host-driven
   `goui remote update -force` restarts the helper, but the restarted process
   **inherits the running helper's old environment**, so registry changes made
   with `setx` are not picked up that way — only the `.env` append is. The
   reliable way is a **fresh start by the user** (from a shell/Explorer that has
   the updated registry environment), or rely on the `.env` append. Ask the user
   to restart if a host restart does not take.

8. **Confirm through goui.**

   ```powershell
   goui remote ps -c "$PSVersionTable.PSVersion.ToString()"   # pwsh
   goui remote cmd -c "git --version"                          # git
   ```

## Rules

- Keep real user paths out of everything you show: write `~` for the home
  folder and `%LOCALAPPDATA%` / `%APPDATA%` / `%TEMP%` for the rest (AGENTS.md).
- Never read the helper's `.env`; append to it only.
- Do not weaken a control to "make it work" (no foreground fallback for a write,
  no disabling the `ps` TTL, no turning off Defender).
- The `ps` family still switches off `-shell-ps-ttl` (60 min) after the helper
  starts; a restart turns it back on. That is a safeguard — leave it.
