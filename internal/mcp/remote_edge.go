package mcp

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"goui/internal/plugin"
)

// strs reads a list of strings argument.
func (a args) strs(k string) []string {
	var out []string
	if l, ok := a[k].([]any); ok {
		for _, v := range l {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// remoteEdgeTool runs one edgeai command in the remote session through the helper.
// It runs goui's own "remote edge" command, so the link, the hub and the helper's
// allowlist are exactly the ones the command line uses.
func remoteEdgeTool() tool {
	return tool{
		Name: "goui_remote_edge",
		Description: "Run one edgeai command (Microsoft Edge: tabs, text, snapshot, teams/slack/mail/powerbi reads, click, type, goto, profiles, session) inside the remote session, through the goui helper running there. " +
			"The helper only runs commands on its allowlist; others (eval, clone, screenshot) are refused unless the helper was started with -plugin-allow. " +
			"When the remote has several Edge profiles, pass `profile` to say which one; without it the helper's default profile is used (its -edgeai-profile / -ep flag or GOUI_EDGEAI_PROFILE), and with a single profile none is needed. " +
			"A `profile-open clone` is skipped when that profile is already cloned; set `force` to clone it again. " +
			"Background-safe for reads. Needs GOUI_LINK_KEY and a visible remote session.",
		InputSchema: schema(map[string]any{
			"args": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": `The edgeai command and its arguments, one per element, e.g. ["teams","chats","--json"] or ["tabs"]. Run ["profiles"] to list profiles.`,
			},
			"profile":         desc(pStr, "Optional edgeai profile name for this call (overrides the helper's default)."),
			"force":           desc(pBool, "clone only: clone the profile again even if it already exists (the default skips it)."),
			"timeout_seconds": desc(pNum, "How long to wait in total (default 120, at most 1800)."),
		}, "args"),
		run: func(a args) (any, error) {
			cmdArgs := a.strs("args")
			if len(cmdArgs) == 0 {
				return nil, fmt.Errorf("args: give the edgeai command, e.g. [\"tabs\"]")
			}
			profile := a.str("profile")
			if profile != "" && !plugin.ValidProfile(profile) {
				return nil, fmt.Errorf("profile %q is not a valid profile name", profile)
			}
			secs := int(a.num("timeout_seconds", 120))
			if secs < 10 {
				secs = 10
			}
			if secs > 1800 {
				secs = 1800
			}
			exe, err := os.Executable()
			if err != nil {
				return nil, err
			}
			argv := []string{"remote", "edge", "-timeout", fmt.Sprintf("%ds", secs)}
			if profile != "" {
				argv = append(argv, "-ep", profile)
			}
			if a.boolean("force") {
				argv = append(argv, "-force")
			}
			argv = append(argv, "--")
			argv = append(argv, cmdArgs...)
			ctx, cancel := context.WithTimeout(context.Background(), time.Duration(secs+30)*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, argv...)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err = cmd.Run()
			out := strings.TrimSpace(stdout.String())
			if len(out) > 64<<10 {
				out = out[:64<<10] + "\n[truncated]"
			}
			if err != nil {
				msg := strings.TrimSpace(stderr.String())
				if i := strings.LastIndexByte(msg, '\n'); i >= 0 {
					msg = msg[i+1:]
				}
				return nil, fmt.Errorf("remote edge: %v: %s", err, msg)
			}
			return map[string]any{"output": out}, nil
		},
	}
}
