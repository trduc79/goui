package mcp

import (
	"fmt"
	"strings"
)

// remoteUpdateTool checks, and updates, the goui helper in the remote session:
// goui remote update. It is its own tool, named for what it does, so a model
// finds it when the helper is older than this goui.
func remoteUpdateTool() tool {
	return tool{
		Name: "goui_remote_update",
		Description: "Check or update the goui helper that runs inside the remote desktop session, so it runs the same goui build as this machine. " +
			"check (the default) pings the helper and compares its build with this goui's; it changes nothing. " +
			"install sends a goui.exe (this machine's goui by default, or file=) over the redirected drive, replaces the helper's exe (the old one is kept next to it as .old), " +
			"restarts the helper and waits until it answers on the new build; if the helper already runs that build it does nothing (force=true installs it again). " +
			"Use check after goui was rebuilt or updated here, after a merge that changes code the helper runs, or when a remote reply says the helper runs an older goui build or refuses a feature; " +
			"then install, after asking the user, since it replaces the program running on the remote machine. " +
			"target=plugin:<name> with file= replaces a plugin's exe there instead (it takes effect when the plugin restarts). " +
			"Needs the helper started with -disk and -disk-update (set once, by hand, in the session) and GOUI_DISK_DIR here; without them the reply says so.",
		InputSchema: schema(map[string]any{
			"action":          map[string]any{"type": "string", "enum": []string{"check", "install"}, "description": "check (default): compare the builds, change nothing. install: update the helper."},
			"file":            desc(pStr, "install: the goui.exe (or plugin exe) to send; default this machine's goui.exe. A goui.exe must answer \"version\" like goui."),
			"target":          desc(pStr, "install: goui (default, the helper itself) or plugin:<name>."),
			"force":           desc(pBool, "install: send it even when the helper already runs that build."),
			"timeout_seconds": desc(pNum, "Total time for the upload, the restart and the first answer (default 300, at most 1800)."),
		}),
		run: func(a args) (any, error) {
			var fl, pos []string
			switch act := a.str("action"); act {
			case "", "check":
				fl = append(fl, "-check")
			case "install":
				if t := a.str("target"); t != "" {
					if t != "goui" && t != "helper" && !strings.HasPrefix(t, "plugin:") {
						return nil, fmt.Errorf("target %q: use goui or plugin:<name>", t)
					}
					fl = append(fl, "-target", t)
				}
				if a.boolean("force") {
					fl = append(fl, "-force")
				}
				if f := a.str("file"); f != "" {
					pos = append(pos, f)
				}
			default:
				return nil, fmt.Errorf("unknown action %q (check or install)", act)
			}
			return runRemoteShell("update", fl, pos, int(a.num("timeout_seconds", 300)))
		},
	}
}
