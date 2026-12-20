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
a goodbye, and times out on the helper after 20 s without traffic or running
command (`-session-timeout`).

## Command set (allowlist)
`ping`, `apps`, `snapshot <app>`, `act` (click/invoke/select/toggle/expand/
setvalue/key/type/text), and Teams: `status`, `chats`, `open`, `read`,
`scroll`, `search`, `clear-search`, `snapshot`. Teams `write` (sending
messages) is **refused by the helper**; anything else is rejected.

## Edge control (edgeai hub)
`goui remote edge [options] [--] <edgeai command> [args]` runs an edgeai command
inside the remote session, so Microsoft Edge (tabs, Teams/Slack/Outlook on the
web, Power BI, bookmarks) can be read and driven the same way as the desktop apps.
- The helper finds edgeai.exe (`-edgeai`, `GOUI_EDGEAI`, PATH, next to goui.exe,
  `~/.edgeai`, `%LOCALAPPDATA%\edgeai`).
- **Discovery:** it reads the port in `~/.edgeai/orchestrator.json` and connects
  on loopback. If the hub answers it is used as it is; if not, the helper runs
  `edgeai serve` (starts the orchestrator group only, it does not open Edge) and
  waits up to 10 s. `-edge-start=false` turns the start off.
- The edgeai command then runs through the hub (edgeai CLI uses it by itself);
  its output comes back as the result (text or JSON, cut at 64 KB).
- The helper never reads the hub token, and does not log command arguments.
- **Allowlist:** status, tabs, select, open, goto, back, snapshot, text, query,
  click, type, press, scroll, wait, dialog, bookmarks, profiles, session; teams/
  slack (open, chats|channels, read, search, find); mail (open, folders, list,
  read, search); powerbi (read-side and slicer/drill view changes). Refused:
  screenshot, close, stop, serve, portal, mcp, profile-open, mail changes,
  powerbi refresh, and the flags `--yes`, `--allow-eval`, `--file`, `--no-session`,
  `--endpoint`, `--user-data-dir` (and their short forms).
- `eval` (JavaScript in the page, can do anything the signed-in page can) is
  refused unless the helper runs with `-edge-eval`; `--file` stays blocked.
- Edge in attach mode shows one Allow prompt on the first connection; someone
  in the session must accept it, or use a clone profile (see the edgeai README).

## Security notes
- Pre-shared key in `.env` (gitignored); only a fingerprint is logged.
- Helper refuses to run while the session is locked, and `Insert` x5 stops
  host or helper at once.
- The hub socket authenticates with a hash of the key (constant-time compare).
- Message content in Teams/Slack/OneNote belongs to other people: tests and
  reports use counts and structure, never message text.
- Sending anything on someone's behalf needs explicit approval; the helper has
  no write path for chat.
- No IP addresses are stored in the repo (dashboard defaults to `localhost`).
