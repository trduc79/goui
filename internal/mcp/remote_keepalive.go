package mcp

import (
	"fmt"
	"time"
)

// remoteKeepAliveTool turns the hub's keep-alive on or off, or shows it:
// goui remote keepalive.
func remoteKeepAliveTool() tool {
	return tool{
		Name: "goui_remote_keepalive",
		Description: "Keep the remote desktop VM from disconnecting or signing out for being idle, so the goui helper in it does not have to be started again by hand. " +
			"on: the hub pings the helper whenever goui has been quiet for every (default 4m; keep it under the VM's idle limit), until for has passed (default 8h; \"0\" = until turned off or the hub stops). " +
			"The ping always uses background input (it never brings the session forward), types only while the helper's billboard is seen focused, and is written to the remote audit log; " +
			"it waits while this PC is locked or while the user is working in the session. " +
			"off: stop pinging. status (default): whether it is on, when it ends, and how the last ping went. " +
			"Turn it on only when the user asked for it: it keeps the VM's idle policy from acting.",
		InputSchema: schema(map[string]any{
			"action": map[string]any{"type": "string", "enum": []string{"status", "on", "off"}, "description": "status (default), on or off."},
			"every":  desc(pStr, `on: quiet time before a ping, e.g. "4m" (30s to 1h).`),
			"for":    desc(pStr, `on: how long keep-alive stays on, e.g. "8h"; "0" for no end.`),
		}),
		run: func(a args) (any, error) {
			act := a.str("action")
			switch act {
			case "":
				act = "status"
			case "status", "on", "off":
			default:
				return nil, fmt.Errorf("unknown action %q (status, on or off)", act)
			}
			argv := []string{"remote", "keepalive", act}
			if act == "on" {
				for _, f := range []string{"every", "for"} {
					v := a.str(f)
					if v == "" {
						continue
					}
					if _, err := time.ParseDuration(v); err != nil {
						return nil, fmt.Errorf("%s %q: want a duration such as 4m or 8h", f, v)
					}
					argv = append(argv, "-"+f, v)
				}
			}
			out, err := runGoui(30, argv...)
			if err != nil {
				return nil, err
			}
			return map[string]any{"keepalive": out}, nil
		},
	}
}
