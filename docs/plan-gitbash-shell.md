# Plan: a Git Bash shell family (`-shell bash`)

Status: plan only, not implemented. Checked against the code: there is no `bash` family
(`shellx.ParseFamilies` accepts only `az`, `ps`, `cmd`, `sql`), no `-shell-bash-exe`, `GOUI_BASH_EXE`,
`-shell-bash-ttl`, `Service.Bash`, `goui remote bash` or `goui_remote_bash`; the names below are the
proposal, not existing settings. The opcode in the design is also taken now (see below). The `cmd` family ([shell.md](shell.md)) was written so that
this is small.

## Why
Some VMs have no PowerShell the helper may use, but have Git for Windows. Bash gives the usual
tools (`grep`, `curl`, `ls`, `ipconfig` through `cmd`) and scripts people already know.

## Design
- A new `plainShell` value in `internal/shellx/plainshell.go` (`shellBash`), its own opcode
  (`ExecBash`, added to `IsShellOp`; the planned 0x2F is no longer free, since `ExecProbeFocus` took it, and 0x30 is the next unused code), `Service.Bash`, and `Config.BashTTL`.
- `spec`: `bash.exe -c "<command>"` through `procSpec`, with arguments quoted by `winQuote`
  (bash, unlike cmd, parses a normal argv). Use `--noprofile --norc` so a profile cannot change
  the output or hang.
- **Finding bash.exe** (proposed names, neither exists yet): `-shell-bash-exe` / `GOUI_BASH_EXE`, else `%ProgramFiles%\Git\bin\bash.exe`,
  `%ProgramFiles%\Git\usr\bin\bash.exe`, `%ProgramFiles(x86)%\Git\...`, `%LocalAppData%\Programs\Git\...`.
  **Never** take `bash` from PATH or `System32\bash.exe`: that is the WSL launcher, which would run
  commands in a Linux distribution, outside the audit and policy the owner thinks they have.
- Single-line rule as for cmd (line breaks refused); a multi-line script can come later via the
  script cache the ps family has.
- Output: UTF-8 already; same `buildTextReply`, redaction and budget.

## Safeguards (same as ps and cmd)
Opt-in `-shell bash`, start-up warning, `-shell-bash-ttl` (60m, 0 = never), hash-only audit,
scrubbed environment, no key material in the child's environment.

## Host side
`goui remote bash -c "<command>"` in `cmd/goui/remote_shell.go`, MCP tool `goui_remote_bash`
(HIGH RISK description, read-only intent), and the entry in the tool-name test.

## Tests
`ParseFamilies("bash")`; family off; TTL; refusals (empty, line break); finder prefers Git's
`bash.exe` and rejects `System32\bash.exe` (table test with a fake root); run test skipped when no
Git is installed (`echo hi`, `exit 3`, stderr).

## Open questions for the owner
- Is exposing a second free shell acceptable under the compliance review that covers `ps`?
- Should `bash` and `cmd` share one TTL flag?
