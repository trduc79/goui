# Plugins: driving other tools in the remote session

The helper can run other programs that are installed in the remote session and
send their output back over the screen link. A **plugin** is a manifest: which
program, how to find or start its background hub, which commands the helper may
run, and which extra commands are opt-in **capabilities**. edgeai (Microsoft Edge
control) is the built-in plugin `edge`, and `godisktalk` is the second built-in one (below); more can be added as JSON files without
changing goui.

```
goui plugins                    # what is known, commands and opt-ins
goui plugins -name edge -check  # also look for the program and its hub here
goui plugins -json
goui remote edge tabs           # plugin "edge"
goui remote plugin <name> [options] [--] <arguments>
```

## What the helper enforces
The manifest is enforced by the **helper**, never by the host's command line:

1. The command must come first and match a rule of the manifest, or of an
   enabled capability. Anything else is refused with the reason.
2. Flags are checked: the manifest's `blocked_flags` and `blocked_short` are
   refused everywhere (`--yes`, `--allow-eval`, `--file`, `--no-session`,
   `--endpoint`, `--user-data-dir`, `--force-restart` for edge), including inside short bundles.
3. A capability adds only the commands it lists. A refused command says which
   capability would allow it, for example
   `edge eval needs the "eval" capability (start the helper with -plugin-allow edge:eval)`.
4. The program runs with the hub started if needed (below); its output is cut at
   `max_output` (64 KB by default); it is killed when the task limit passes.
5. The helper never reads a hub token and does not log command arguments.

## Helper flags
| Flag | Meaning |
|---|---|
| `-plugin-allow <plugin>:<capability>` | turn an opt-in on; repeatable |
| `-plugin-exe <plugin>=<path>` | the program's path; repeatable |
| `-plugin-start` (default true) | start a plugin's hub when it is not running |
| `-edgeai-profile <name>`, `-ep <name>` | default edgeai profile for calls that name none; env `GOUI_EDGEAI_PROFILE` (the flag wins) |
| `-plugin-profile <plugin>=<profile>` | the same for any plugin whose manifest has a `profile_flag`; repeatable |
| `-edgeai`, `-edge-eval`, `-edge-clone`, `-edge-start` | older names for the edge ones above |
| `-debug` | show the last log lines under the billboard code, including the plugin metrics below |

### Plugin metrics (`-debug`)
Started with `-debug`, the helper also reports how its plugins behave, in its log and so
in the billboard's debug area:
```
plugin edge: edgeai.exe found, hub up on port 9222        at start, one line per plugin
plugin edge tabs: ok 412ms, out 1.2KB                       after each call ...
plugin totals - edge: 5 calls, 0 failed, avg 380ms, max 900ms   ... and that plugin's totals
plugin edge tabs: failed 3.1s (hub start 2.9s), out 0B
plugin totals - edge: 6 calls, 1 failed, avg 700ms, max 3.1s, 1 hub starts
plugin totals - edge: 6 calls, ...                              every minute, while calls happen
```
Each call line gives the plugin, the command, `ok`, `failed` or `timeout`, how long the call
took (and how much of it was starting the hub) and the bytes returned (`cut` when the manifest's
`max_output` truncated them). The totals line gives that plugin's calls, failures, average and
slowest call, timeouts and hub starts. Lines are kept short because the billboard's debug area
cuts them at about 95 characters. Only the plugin name and the command name the manifest allowed are
logged: never arguments, output or error text, and only the program's file name, not its path.
Without `-debug` the numbers are still counted but nothing is shown.

### Plugins button (restart plugins)
When a plugin's manifest has a hub `stop` command and its program is found, the
billboard gets a third button, **Plugins**. Click it and a menu opens over the
button bar, below the code, with **All** (when there are several) and one entry per plugin; click an
entry to stop that plugin's hub, wait for it to go, and start it again. The code
turns yellow while it runs so the host does not type, and the helper log (and the
`-debug` lines on the billboard) say what happened. For `edge` the hub stop is
`edgeai stop`, which stops the group but leaves Edge and its tabs open. A plugin
whose manifest has no `hub.stop` is not listed. A click elsewhere (or **Close**) closes the menu.

At start the helper logs, for each plugin, whether the program was found, whether
its hub is running, and which opt-ins are on.

Environment values (`GOUI_EDGEAI`, `EDGEAI_STATE_DIR`, `GOUI_PLUGIN_BLOCKLIST`,
...) are read again on every call, from the process environment, the `.env` next
to `goui.exe`, and the Windows user/machine environment. A value set after the
helper started is therefore picked up without a restart. Manifest files are
re-read when they change (path, size or modification time), so a new or edited
JSON file is picked up on the next plugin call. Helper flags (`-plugin-allow`,
`-plugin-exe`, ...) are read at start: restart the helper (billboard
**Restart**) after changing them.

## The built-in `edge` plugin
Program `edgeai.exe`, found through `GOUI_EDGEAI`, `$EXEDIR`, `$EXEDIR/bin`,
`~/.edgeai`, `%LOCALAPPDATA%\edgeai` and `PATH`. Hub: the orchestrator whose port
is in `~/.edgeai/orchestrator.json` (`EDGEAI_STATE_DIR` overrides the folder); if
it does not answer, the helper runs `edgeai serve`, which starts the orchestrator
group only and does not open Edge.

Allowed: `status tabs select open goto back snapshot text query click type press
scroll wait dialog profiles session bookmarks`, `profile-open <name|attach>`, and
`teams`, `slack`, `mail`, `powerbi` with their read-side subcommands (no mail
changes, no Power BI refresh or cache clear).

Opt-in capabilities:

| Capability | Adds | Risk |
|---|---|---|
| `edge:eval` | `eval <js>` | JavaScript can do anything the signed-in page can; `--file` stays blocked |
| `edge:clone` | `profile-open clone --profile <folder> --text <name> --yes` only | copies the profile's sign-ins and history into `~/.edgeai/profiles`; no other flag is accepted |
| `edge:screenshot` | `screenshot` | the image can show anything on the page |

### Cloning an Edge profile through the link
```
# on the remote
goui helper serve -plugin-allow edge:clone -task-timeout 30m

# on the host
goui remote edge profiles                        # lists the Edge profile folders
goui remote edge -timeout 30m -- profile-open clone --profile Default --text work --yes
goui remote edge -ep work tabs                   # then drive the clone
```
The first copy takes minutes, so raise the helper's `-task-timeout` and the host's
`-timeout` (a task that runs past the helper's limit is stopped). A clone whose
profile already exists in the helper's `~/.edgeai/profiles` is **skipped** (the
helper prints that and exits 0); `-force` on the host command, or `force` on the
MCP tool, clones it again:
```
goui remote edge -force -timeout 30m -- profile-open clone --profile Default --text work --yes
```
Cookies and saved passwords may not decrypt in the copy, so someone signs in once
in the clone's Edge window on the remote; those sign-ins then stay. To avoid
naming the profile every time, start the helper with `-ep work` or put
`GOUI_EDGEAI_PROFILE=work` in the `.env` next to `goui.exe` on the remote.

### Choosing the profile
edgeai needs to know which profile a command is for. With **one** profile (usually
only `attach`) it uses that one; nothing to choose. With **several**:

1. A call can name it: `goui remote edge -ep work tabs`, or
   `goui remote edge -ep work -- teams chats --json`, or `--use work` inside the
   edgeai arguments. The MCP tool `goui_remote_edge` takes a `profile` input.
2. Otherwise the helper's default applies: `-edgeai-profile` / `-ep` at start, or
   `GOUI_EDGEAI_PROFILE`.
3. Otherwise edgeai answers `NO PROFILE SELECTED` and lists the choices.

The helper adds `--use <profile>` to the command; a command that already has
`--use` keeps it, and `profiles`, `profile-open` and `session` never get one. A
profile name is letters, digits, space, `.`, `_`, `-` (at most 64, no leading
dash), so it cannot be taken for a flag. For another plugin, set `profile_flag` in
its manifest (and optionally `no_profile`).

## The built-in `godisktalk` plugin
Program `godisktalk.exe`, found through `GOUI_GODISKTALK`, `$EXEDIR`, `$EXEDIR/bin`,
`~/godisktalk`, `%LOCALAPPDATA%\godisktalk` and `PATH`. It has **no hub**: every call starts the
program, which reads its own `.env` next to it and exits. Allowed: `ops` and `version` (no flags) and
`op --json '{"op":"blob.head","args":{...}}'` (only `--json`); godisktalk itself refuses
`powershell.run` and `agent.update` and any operation that writes unless `--allow-write` is given.
The one opt-in, `godisktalk:write`, lets `--allow-write` through (for the rare data fix such as
breaking a blob lease). Run it with `goui remote plugin godisktalk -- op --json '...'`.

## Switching a plugin off
A plugin can be disabled without editing its manifest: a JSON list of names in
`plugins-disabled.json` under `~/goui` (or the file in `GOUI_PLUGIN_BLOCKLIST`). A disabled plugin's
commands are refused. The plugins tab of the portal ([portal.md](portal.md)) has the on/off switch
that writes the file.

## Adding a plugin
Put a JSON file in `plugins\` next to `goui.exe`, or in `~/goui/plugins`. A file
with the name of a built-in replaces it. Minimal example:

```json
{
  "name": "demo",
  "description": "Example tool",
  "exe": {"env": "GOUI_DEMO", "names": ["demo.exe"], "dirs": ["$EXEDIR"], "on_path": true},
  "blocked_flags": ["force"],
  "blocked_short": "f",
  "commands": [
    {"name": "list"},
    {"name": "get", "subs": ["item", "status"]}
  ],
  "capabilities": {
    "delete": {
      "description": "Delete things",
      "risk": "removes data",
      "commands": [{"name": "rm", "only_flags": {"id": true}}]
    }
  }
}
```
Fields: `exe` (`env`, `names`, `dirs` with `$EXEDIR`, `~`, `%VAR%`, `on_path`);
optional `hub` (`state_dir_env`, `state_dir`, `state_file`, `port_key`, `start`,
`start_timeout`, `stop`) for a program that talks to a background process; `max_output`;
`blocked_flags`; `blocked_short`; `commands` and `capabilities`, whose command
rules take `name`, `subs`, `require_sub`, `positional` (second word is free text),
`needs_word`, `except`, `no_flags`, `only_flags` (flag name to takes-a-value, and
nothing else is accepted) and `deny` (second+third word pairs). A broken file is
reported in the helper log and by `goui plugins`, and skipped.

Then: `goui remote plugin demo list`, `goui remote plugin demo -- get item 7`.
Keep a plugin's rules tight: the manifest is the only thing between the host and
the program.
