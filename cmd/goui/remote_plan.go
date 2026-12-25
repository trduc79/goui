//go:build windows

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"goui/internal/plugin"
	"goui/internal/rdpbridge"
)

// remoteOpts are the parsed options of `goui remote <sub>`.
type remoteOpts struct {
	teamsSub                    string
	pluginName                  string
	pluginArgs                  []string
	pluginProfile               string
	pluginForce                 bool
	actForeground               bool
	actAction, actName, actType string
	actValue                    string
	actNth                      int
	app, out                    string
	max                         int
}

// remoteCall is one helper operation: what to send, and how to print the reply.
// Building it needs no connection, so it works the same for a direct session and
// for the hub.
type remoteCall struct {
	op     uint8
	arg    string
	render func(res []byte, session uintptr) error
}

func planRemoteCall(sub string, fs *flag.FlagSet, o remoteOpts) (remoteCall, error) {
	jsonOut := func(res []byte, _ uintptr) error {
		var out any
		if err := json.Unmarshal(res, &out); err != nil {
			return err
		}
		return printJSON(out)
	}
	switch sub {
	case "ping":
		return remoteCall{rdpbridge.ExecLinkPing, "", func(res []byte, session uintptr) error {
			return printJSON(map[string]any{"reply": string(res), "session": session})
		}}, nil
	case "restart":
		return remoteCall{rdpbridge.ExecRestart, "", func(res []byte, session uintptr) error {
			return printJSON(map[string]any{"reply": string(res), "session": session})
		}}, nil
	case "teams":
		// Forward exactly the options that were given, as `goui teams` takes them.
		fwd := []string{o.teamsSub}
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "chat", "limit", "direction", "steps", "query", "tab", "search-mode",
				"filter", "team", "channel", "text", "team-input-mode":
				fwd = append(fwd, "-"+f.Name, f.Value.String())
			}
		})
		arg, err := json.Marshal(map[string]any{"args": fwd})
		if err != nil {
			return remoteCall{}, err
		}
		return remoteCall{rdpbridge.ExecTeams, string(arg), jsonOut}, nil
	case "edge", "plugin":
		req := map[string]any{"plugin": o.pluginName, "args": o.pluginArgs}
		if o.pluginForce {
			req["force"] = true
		}
		if o.pluginProfile != "" {
			if !plugin.ValidProfile(o.pluginProfile) {
				return remoteCall{}, fmt.Errorf("-edgeai-profile %q is not a valid profile name (letters, digits, space, . _ -; no leading dash)", o.pluginProfile)
			}
			req["profile"] = o.pluginProfile
		}
		arg, err := json.Marshal(req)
		if err != nil {
			return remoteCall{}, err
		}
		// A plugin prints JSON for some commands and text for others; show it as is.
		return remoteCall{rdpbridge.ExecPlugin, string(arg), func(res []byte, _ uintptr) error {
			_, err := os.Stdout.Write(append(res, '\n'))
			return err
		}}, nil
	case "act":
		req := map[string]any{"app": o.app, "action": o.actAction, "name": o.actName, "type": o.actType, "nth": o.actNth, "value": o.actValue}
		if o.actForeground {
			req["foreground"] = true
		}
		arg, err := json.Marshal(req)
		if err != nil {
			return remoteCall{}, err
		}
		return remoteCall{rdpbridge.ExecAppAct, string(arg), jsonOut}, nil
	case "apps":
		return remoteCall{rdpbridge.ExecAppList, "", jsonOut}, nil
	default: // snapshot, teams-snapshot
		app := o.app
		if sub == "teams-snapshot" {
			app = "teams"
		}
		if _, ok := remoteApps[app]; !ok {
			return remoteCall{}, fmt.Errorf("unknown app %q (supported: %s)", app, strings.Join(remoteAppNames(), ", "))
		}
		return remoteCall{rdpbridge.ExecAppSnapshot, app + " " + strconv.Itoa(o.max), func(res []byte, _ uintptr) error {
			path := o.out
			if path == "" {
				path = filepath.Join(os.Getenv("LOCALAPPDATA"), "goui", "remote-"+app+".json")
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(path, res, 0o600); err != nil {
				return err
			}
			var summary struct {
				ElementCount int  `json:"element_count"`
				Truncated    bool `json:"truncated"`
				Elements     []struct {
					Name string `json:"name"`
				} `json:"elements"`
			}
			_ = json.Unmarshal(res, &summary)
			return printJSON(map[string]any{
				"app":           app,
				"path":          path,
				"element_count": summary.ElementCount,
				"written":       len(summary.Elements),
				"truncated":     summary.Truncated,
			})
		}}, nil
	}
}
