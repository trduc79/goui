# AGENTS.md

Instructions for agents working in this repository.

## Paths in output

- Never print a full user profile path (`C:\Users\<name>\...`). Use `~` for the
  home folder and the environment variable form (`%LOCALAPPDATA%`, `%APPDATA%`,
  `%TEMP%`) for the rest - in logs, errors, docs, tests and the web UI alike.
  It keeps a person's name out of everything we share.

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
