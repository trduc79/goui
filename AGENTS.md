# AGENTS.md

Instructions for agents working in this repository.

## Paths in output

- Never print a full user profile path (`C:\Users\<name>\...`). Use `~` for the
  home folder and the environment variable form (`%LOCALAPPDATA%`, `%APPDATA%`,
  `%TEMP%`) for the rest - in logs, errors, docs, tests and the web UI alike.
  It keeps a person's name out of everything we share.

## The helper in the remote session

- The goui helper inside the RDP session must run the same goui build as the
  host. Update it yourself; never ask the user to copy `goui.exe` into the
  session. Use the MCP tool `goui_remote_update` (or `goui remote update`):
  `check` compares the builds, `install` sends a goui.exe over the redirected
  drive, restarts the helper and waits until it answers on the new build.
- When: after a change merges that alters code the helper runs (the helper
  side of `cmd/goui`, `internal/rdpbridge`, `internal/shellx`,
  `internal/disktalk`, the plugins), before a live check of such a change (send
  a release-style build of your branch with `file`, then the merged build), and
  whenever a remote reply says the helper runs another goui build.
- `install` replaces the program running on the remote machine: show the user
  what you will install (file, build) and ask before you run it.
- It needs the helper started with `-disk <path> -disk-update` and
  `GOUI_DISK_DIR` on the host; if either is missing the tool says so, and only
  then does the user need to restart the helper by hand, once. Details:
  docs/operations.md, "Updating the helper".

## Branches and pull requests

- Always use `origin/main` (the fetched remote ref) as the reference - for
  branching, rebasing, comparing, logging, anything - and never the local
  `main` branch, which can be stale or checked out in another worktree:

  ```powershell
  git fetch origin
  git switch -c <your-branch> origin/main   # branch from it
  git rebase origin/main                    # rebase onto it
  git log --oneline origin/main..HEAD       # compare with it
  ```

- Never commit to `main`. Every change goes on its own branch (made from
  `origin/main`) and comes back as a pull request, opened with `gh`:

  ```powershell
  git switch -c <your-branch> origin/main
  # ... edit, then commit ...
  git push -u origin <your-branch>
  gh pr create --fill          # or --title "..." --body "..."
  ```

- Before opening a PR, fetch and rebase your branch onto the latest
  `origin/main`, resolve conflicts, then run `go build ./...` and
  `go test ./...` again before pushing.
- If `origin/main` moves while the PR is under review, rebase onto it again,
  resolve the conflicts and re-run the tests. Do not merge a PR that is behind
  `origin/main`.
- Never force-push someone else's branch. On your own PR branch use
  `--force-with-lease`, never a bare `--force`.
- Keep unrelated gofmt-only changes out of a commit: format the files you
  edited, not whole folders.

## Local-only branches

- A local branch that has no remote ref always stays local. Never push it,
  never give it an upstream (`git push -u`), and never create a remote branch
  from it. Only a branch that goes through the pull request steps above gets
  a remote ref.
