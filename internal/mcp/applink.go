package mcp

import (
	"fmt"

	"goui/internal/applink"
)

// appLinkTool exposes the native/web app link table and its planner. It is
// read-only: it never starts an app, Edge or a remote session.
func appLinkTool() tool {
	return tool{
		Name: "goui_app_link",
		Description: "Link the native desktop variant and the web variant (Edge through edgeai) of the same app (slack, teams, outlook, powerbi, onenote, storageexplorer). " +
			"Without `capability` it returns the table: which backend supports which capability and in which input mode (background, brief, foreground). " +
			"With `capability` it returns a plan: the backends to try, in order, honoring `mode` (maximum allowed intrusiveness), `prefer`, `fallback` and `unavailable`. " +
			"Use it to decide whether to read Slack in the background through Edge (web) instead of the native app, or to fall back when one variant cannot do something. " +
			"Read-only; takes no action and does not check whether an app is running (pass `unavailable` if you know it is not reachable).",
		InputSchema: schema(map[string]any{
			"app":         desc(pStr, "App name or alias, e.g. slack, teams, outlook or mail. Optional for the full table."),
			"capability":  desc(pStr, "Plan this purpose, e.g. read, open, search, list, act, send, threads, snapshot. Omit for the table."),
			"mode":        desc(pStr, "Maximum input mode allowed: background, brief or foreground (default: no limit)."),
			"prefer":      desc(pStr, "Preferred backend: native or web."),
			"fallback":    desc(pBool, "Keep the other backend as a fallback instead of only one candidate."),
			"unavailable": map[string]any{"type": "array", "items": pStr, "description": "Backends that cannot be reached now, e.g. [\"web\"] when Edge or the remote session is not available."},
		}),
		run: func(a args) (any, error) {
			reg := applink.Default()
			if a.str("capability") == "" {
				if a.str("mode") != "" || a.str("prefer") != "" || a.boolean("fallback") || len(a.strs("unavailable")) > 0 {
					return nil, fmt.Errorf("mode, prefer, fallback and unavailable need capability")
				}
				m := reg.Matrix()
				if name := a.str("app"); name != "" {
					var err error
					if m, err = m.Filter(name); err != nil {
						return nil, err
					}
				}
				return m, nil
			}
			mode, err := applink.ParseMode(a.str("mode"))
			if err != nil {
				return nil, err
			}
			prefer, err := applink.ParseBackend(a.str("prefer"))
			if err != nil {
				return nil, err
			}
			var unavailable []applink.Backend
			for _, name := range a.strs("unavailable") {
				if name == "" {
					continue
				}
				b, err := applink.ParseBackend(name)
				if err != nil {
					return nil, err
				}
				unavailable = append(unavailable, b)
			}
			plan, err := reg.Plan(applink.Request{
				App:             a.str("app"),
				Capability:      a.str("capability"),
				Prefer:          prefer,
				MaxMode:         mode,
				AllowFallback:   a.boolean("fallback"),
				FallbackOnError: a.boolean("fallback_on_error"),
				Unavailable:     unavailable,
			})
			if err != nil {
				return nil, err
			}
			return plan, nil
		},
	}
}
