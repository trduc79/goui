package plugin

// godisktalkManifest is the built-in plugin for godisktalk, the catalog of read
// operations on blobs, parquet and delta tables, local files and databases. The
// helper runs "godisktalk op --json '{...}'", the inline form that godisktalk
// itself limits (it refuses powershell.run and agent.update, and any operation
// that writes unless --allow-write is given). So the manifest allows only op with
// --json; the capability "write" also lets --allow-write through, for the rare
// data fix (blob.break_lease today).
//
// There is no hub: every call starts the program, reads the prod .env next to it
// and exits.
const godisktalkManifest = `{
  "name": "godisktalk",
  "description": "godisktalk operations (blob, parquet, delta, files, SQL) run on the remote as one-shot commands: op --json '{\"op\":\"blob.head\",\"args\":{...}}'.",
  "exe": {
    "env": "GOUI_GODISKTALK",
    "names": ["godisktalk.exe", "godisktalk"],
    "dirs": ["$EXEDIR", "$EXEDIR/bin", "~/godisktalk", "%LOCALAPPDATA%/godisktalk"],
    "on_path": true
  },
  "max_output": 65536,
  "commands": [
    {"name": "ops", "no_flags": true},
    {"name": "version", "no_flags": true},
    {"name": "op", "only_flags": {"json": true}}
  ],
  "capabilities": {
    "write": {
      "description": "Let operations that change data run (op --json ... --allow-write).",
      "risk": "godisktalk decides which operations write; with this on, the remote's identity may change data (for example break a blob lease)",
      "commands": [{"name": "op", "only_flags": {"json": true, "allow-write": false}}]
    }
  }
}`
