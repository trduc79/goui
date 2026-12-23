# Remote-session link

## Purpose
Automate apps (Teams, Slack, OneNote, Storage Explorer, any UIA app) that run
**inside a company Remote Desktop session** from the local PC, when no file,
network or clipboard channel is available between the two. The only channels
are the **screen** (remote to local) and the **keyboard** (local to remote).

## Roles
- **helper** (`goui helper serve`) runs *inside* the remote session. It shows a
  small always-on-top "billboard" window containing an optical code (GVC), runs
  allowed commands locally with UI Automation, and returns results through the
  billboard.
- **host** (`goui remote ...`) runs on the local PC. It screenshots the remote
  session, decodes the code, and types base32 lines into the session; the
  helper reads them from the billboard window, which keeps keyboard focus.

Everything is carried as AES-GCM encrypted frames with a pre-shared key
(`GOUI_LINK_KEY`, 64 hex chars). The key is never printed, shown or typed.

## Data flow
```
host                                         helper (in the remote session)
 goui remote teams chats                      billboard shows GVC code
   |-- plan -> Exec (compact) -> frames ----> typed as base32 lines (keyboard)
   |<-- screenshots decode GVC codes <------- Result (jsonb) -> frames -> codes
```
A session starts with a **knock** (encrypted hello typed by the host), ends with
a goodbye, and times out on the helper after 30 s (default) without traffic or running
command (`-session-timeout`, env `GOUI_SESSION_TIMEOUT`, 0 = never).

## Command set (allowlist)
`ping`, `apps`, `snapshot <app>`, `act` (click/invoke/select/toggle/expand/
setvalue/key/type/text), and Teams: `status`, `chats`, `open`, `read`,
`scroll`, `search`, `clear-search`, `snapshot`. Teams `write` (sending
messages) is **refused by the helper**; anything else is rejected.

## Shell commands (Azure CLI, SQL, PowerShell, cmd)
Off by default. A helper started with `-shell az,sql,ps,cmd` (pick the families) also serves `az` (a
read-only allowlist of Azure CLI commands, for exploring Azure Data Factory and
the like, with the `adf`, `dbx`, `blob` and `map` recipes), `sql` (read-only SELECT on
configured aliases), `ps` (any PowerShell script; high risk, so it has a time limit,
an optional Constrained Language mode and an audit log), `cmd` (one cmd.exe line, the same safeguards
as `ps`) and `ctx` (a small saved
context such as `@rg` and `@df`, so requests stay short). Long calls become background jobs
(`goui remote job`), and `-to disk` moves big results over the redirected drive ([disk.md](disk.md)). The host checks a
request before typing it and checks again on the helper; the helper never logs
arguments. Results come back as small tables. Usage, sizes and limits:
[shell.md](shell.md); design and open compliance questions:
[plan-powershell-helper.md](plan-powershell-helper.md).

## Plugins (Edge control and others)
`goui remote edge ...` runs edgeai inside the remote session; `goui remote plugin
<name> ...` does the same for any plugin. The helper finds the plugin's program,
uses its hub when it answers and starts it when it does not, runs only the
commands the plugin's manifest allows (opt-ins such as `edge:eval` and
`edge:clone` are helper flags), and sends the output back. Full description,
the edge allowlist, cloning an Edge profile and how to add a plugin:
[plugins.md](plugins.md).

## Security notes
- Pre-shared key in `.env` (gitignored); only a fingerprint is logged.
- Helper refuses to run while the session is locked, and `Insert` x5 stops
  host or helper at once.
- The hub socket authenticates with a hash of the key (constant-time compare).
- Message content in Teams/Slack/OneNote belongs to other people: tests and
  reports use counts and structure, never message text.
- Sending anything on someone's behalf needs explicit approval; the helper has
  no write path for chat.
- Shell commands are opt-in per helper. `az` is a positive allowlist (no
  writes, no token or login commands, no `rest`/`extension`); `sql` is read-only
  (SELECT guard, read-only intent, rolled-back transaction); `ps` and `cmd` are not
  restricted and needs a compliance decision before real use (plan section 13).
  Both run as the session's user, so use a read-only role (for ADF: Data
  Factory Reader).
- No IP addresses are stored in the repo (dashboard defaults to `localhost`).
