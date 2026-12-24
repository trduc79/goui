---
name: git-portable
description: Install portable Git (MinGit) into a hardened, offline Remote Desktop session and put it on PATH. Use when the remote has no git (goui remote cmd "git --version" fails) and git is needed there. Sends a verified MinGit zip over the share and unpacks it with the helper's disk unzip; no tar or script host needed on the remote.
---

# Portable Git (MinGit) on the remote

Read [docs/remote-offline-tools.md](../../../docs/remote-offline-tools.md)
first — this is that flow for git. Get the machine owner's approval before
bringing a tool onto a hardened image.

Use **MinGit** (a plain `.zip`), not PortableGit (a self-extracting `.7z.exe`
the helper cannot unpack). git has no `GOUI_*` variable, so the mechanism here
is **PATH priority** (plus calling git by absolute path when needed).

## Steps

1. **Check the remote.** `goui remote update -check`, then confirm git is
   absent: `goui remote cmd -c "where git.exe"`.

2. **Download + verify on the host.** Take the current MinGit 64-bit zip from
   the official Git for Windows releases (do not run from the download folder):

   ```powershell
   gh release download <tag> --repo git-for-windows/git \
     --pattern "MinGit-*-64-bit.zip" --dir <dir>
   # e.g. tag v2.56.1.windows.2 -> MinGit-2.56.1.2-64-bit.zip
   ```

   Verify its SHA-256 against the release's checksum/digest. Prefer the plain
   `MinGit-*-64-bit.zip` over the `busybox` variant. Pin the version in the
   destination path.

3. **Send + unpack.**

   ```powershell
   goui remote disk put MinGit-2.56.1.2-64-bit.zip      # note the upload id
   goui remote cmd -c "echo %LOCALAPPDATA%"             # build an absolute path
   goui remote disk -timeout 600s unzip <upload-id> -to C:\Users\<user>\AppData\Local\Programs\git\2.56.1.2
   ```

   MinGit's launcher is at `<dest>\cmd\git.exe`.

4. **Confirm it runs** (first run may be slow — Defender scan of new files;
   retry):

   ```powershell
   goui remote cmd -timeout 300s -wait 15 -c "\"%LOCALAPPDATA%\Programs\git\2.56.1.2\cmd\git.exe\" --version"
   ```

5. **Put it on PATH with priority** (read the current per-user PATH and keep the
   rest; see the shared doc for the long-PATH `reg add` variant):

   ```powershell
   goui remote cmd -c "reg query \"HKCU\Environment\" /v Path"
   goui remote cmd -c "setx Path \"%LOCALAPPDATA%\Programs\git\2.56.1.2\cmd;<the rest>\""
   ```

6. **Restart the helper** so it reads the new PATH — a fresh start by the user
   is most reliable (a host `update -force` restart inherits the old
   environment). Then confirm:

   ```powershell
   goui remote cmd -c "git --version"     # -> git version 2.56.1...
   ```

## Notes

- Until the helper restarts, call git by its absolute path.
- Set `git config --global user.name/user.email` and `safe.directory` as needed;
  MinGit ships no global config.
- Keep real user paths out of output (`~`, `%LOCALAPPDATA%`).
