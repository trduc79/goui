package plugin

// edgeManifest is the built-in plugin for edgeai (Microsoft Edge control over the
// Chrome DevTools Protocol). Not allowed without an opt-in: eval, screenshot,
// close, stop, serve, portal, mcp, mail changes, Power BI refresh, cloning.
const edgeManifest = `{
  "name": "edge",
  "description": "Microsoft Edge through edgeai: tabs, pages, Teams/Slack/Outlook on the web, Power BI, bookmarks, profiles.",
  "exe": {
    "env": "GOUI_EDGEAI",
    "names": ["edgeai.exe", "edgeai"],
    "dirs": ["$EXEDIR", "$EXEDIR/bin", "~/.edgeai", "%LOCALAPPDATA%/edgeai"],
    "on_path": true
  },
  "hub": {
    "state_dir_env": "EDGEAI_STATE_DIR",
    "state_dir": "~/.edgeai",
    "state_file": "orchestrator.json",
    "port_key": "port",
    "start": ["serve"],
    "stop": ["stop"],
    "start_timeout": "60s"
  },
  "max_output": 65536,
  "profile_flag": "--use",
  "no_profile": ["profiles", "profile-open", "session"],
  "blocked_flags": ["yes", "allow-eval", "file", "no-session", "endpoint", "user-data-dir", "force-restart"],
  "blocked_short": "yEFOed",
  "commands": [
    {"name": "status"}, {"name": "tabs"}, {"name": "select"}, {"name": "open"}, {"name": "goto"},
    {"name": "back"}, {"name": "snapshot"}, {"name": "text"}, {"name": "query"}, {"name": "click"},
    {"name": "type"}, {"name": "press"}, {"name": "scroll"}, {"name": "wait"}, {"name": "dialog"},
    {"name": "profiles"}, {"name": "session"},
    {"name": "bookmarks", "positional": true},
    {"name": "teams",   "subs": ["open", "chats", "read", "search", "find"]},
    {"name": "slack",   "subs": ["open", "channels", "read", "search", "find"]},
    {"name": "mail",    "subs": ["open", "folders", "list", "read", "search"]},
    {"name": "powerbi", "subs": ["bookmarks", "open", "pages", "read", "slicers", "slicer", "drill", "fields", "model", "measures", "measure", "lineage", "cache"], "deny": ["cache clear"]},
    {"name": "cyberark", "subs": ["open", "accounts"]},
    {"name": "profile-open", "positional": true, "needs_word": true, "except": ["clone"], "no_flags": true}
  ],
  "capabilities": {
    "eval": {
      "description": "Run JavaScript in a page (edgeai eval).",
      "risk": "can do anything the signed-in page can; --file stays blocked, so the script is the expression in the command",
      "commands": [{"name": "eval"}]
    },
    "clone": {
      "description": "Copy an Edge profile into ~/.edgeai/profiles (edgeai profile-open clone).",
      "risk": "copies the profile's sign-ins and history; only --profile, --text and --yes are accepted",
      "commands": [{"name": "profile-open", "subs": ["clone"], "require_sub": true, "only_flags": {"yes": false, "profile": true, "text": true}}]
    },
    "screenshot": {
      "description": "Take a page screenshot (edgeai screenshot).",
      "risk": "the image can show anything on the page",
      "commands": [{"name": "screenshot"}]
    }
  }
}`
