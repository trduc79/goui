# AGENTS.md

Instructions for agents working in this repository.

## Branches and pull requests

- Always start a PR from the latest `main`. Before opening one, fetch and
  update `main`, then rebase your branch onto it:

  ```powershell
  git fetch origin
  git switch main
  git pull --ff-only
  git switch <your-branch>
  git rebase main
  ```

- Resolve conflicts during the rebase, then run `go build ./...` and
  `go test ./...` again before pushing.
- If `main` moves while the PR is under review, rebase onto the new `main`
  again, resolve the conflicts and re-run the tests. Do not merge a PR that is
  behind `main`.
- Never force-push someone else's branch. On your own PR branch use
  `--force-with-lease`, never a bare `--force`.
- Keep unrelated gofmt-only changes out of a commit: format the files you
  edited, not whole folders.
