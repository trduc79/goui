---
name: powershell-portable
description: Install portable PowerShell 7 (pwsh) into a hardened, offline Remote Desktop session and make goui's ps family use it. Use when the remote has no PowerShell (goui remote ps says "powershell.exe was not found"), or when pwsh 7 is wanted there. Sends a verified zip over the share and unpacks it with the helper's disk unzip; no tar or script host needed on the remote.
---

# Portable PowerShell 7 on the remote

Read [docs/remote-offline-tools.md](../../../docs/remote-offline-tools.md)
first — this is that flow for pwsh. Get the machine owner's approval before
bringing a runtime onto a hardened image.

goui's `ps` family looks for `powershell.exe` (Windows PowerShell 5.1) unless
`GOUI_PS_EXE` points elsewhere. A hardened image often has neither 5.1 nor
`pwsh`, so set `GOUI_PS_EXE` to a portable pwsh.

## Steps

1. **Check the remote.** `goui remote update -check` (helper on a build with
   `disk unzip`, started with `-disk -disk-update`). Confirm 5.1/pwsh really are
   absent before installing:

   ```powershell
   goui remote cmd -c "if exist %SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe (echo 5.1 present) else (echo 5.1 absent)"
   goui remote cmd -c "where pwsh.exe"
   ```

2. **Download + verify on the host.** Get the pinned release from the official
   PowerShell repo (do not run anything from the download folder):

   ```powershell
   gh release download v7.7.1 --repo PowerShell/PowerShell \
     --pattern "PowerShell-7.7.1-win-x64.zip" --pattern "hashes.sha256" --dir <dir>
   ```

   Verify the zip's SHA-256 against `hashes.sha256` (and the GitHub asset
   digest), and that `pwsh.exe` in a local test-extract is Microsoft-signed
   (`Get-AuthenticodeSignature`). Pick the current stable release; pin the
   version in the destination path.

3. **Send + unpack.**

   ```powershell
   goui remote disk put PowerShell-7.7.1-win-x64.zip     # note the upload id
   goui remote cmd -c "echo %LOCALAPPDATA%"              # build an absolute path
   goui remote disk -timeout 600s unzip <upload-id> -to C:\Users\<user>\AppData\Local\Programs\pwsh\7.7.1
   ```

   `pwsh.exe` sits at the zip root, so it lands at `<dest>\pwsh.exe`.

4. **Confirm it runs** (first run is slow — cold JIT + Defender scan; retry,
   warm runs are fast):

   ```powershell
   goui remote cmd -timeout 300s -wait 15 -c "\"%LOCALAPPDATA%\Programs\pwsh\7.7.1\pwsh.exe\" -NoProfile -Command \"exit 7\""
   ```

5. **Wire the environment** (persistently; see the shared doc for the PATH
   read-modify-write and the `.env` append):

   ```powershell
   goui remote cmd -c "setx GOUI_PS_EXE \"%LOCALAPPDATA%\Programs\pwsh\7.7.1\pwsh.exe\""
   # prepend to PATH for priority (keep the rest of PATH), and append
   # GOUI_PS_EXE=<path> to the helper's .env (append only; never read it).
   ```

6. **Restart the helper** so it reads the new environment — a fresh start by the
   user is most reliable (a host `update -force` restart inherits the old
   environment; the `.env` append covers that case). Then confirm:

   ```powershell
   goui remote ps -c "$PSVersionTable.PSVersion.ToString()"   # -> 7.7.1
   ```

## Notes

- The `ps` family switches off after `-shell-ps-ttl` (60 min from helper start);
  a restart re-enables it. Leave the TTL alone.
- Keep real user paths out of output (`~`, `%LOCALAPPDATA%`).
