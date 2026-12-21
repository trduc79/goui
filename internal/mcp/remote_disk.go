package mcp

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// The disk tools never return the data itself: a result of megabytes would only
// fill the model's context. They start and watch the transfer, and name the file
// on this machine, which the model (or the user) can then open with its own tools.

// runGoui runs a goui command line and returns its trimmed standard output.
func runGoui(secs int, argv ...string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(max(10, min(secs, 600)))*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, argv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if i := strings.LastIndexByte(msg, '\n'); i >= 0 {
			msg = msg[i+1:]
		}
		return "", fmt.Errorf("%s: %s", argv[0], msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

func remoteDiskTools() []tool {
	return []tool{
		{
			Name: "goui_remote_disk",
			Description: "Move a big result from the remote machine over the redirected drive instead of the slow screen link, and watch the transfer. " +
				"export sends a finished background job (job=N, from a reply with \"job\") as sealed chunks; status shows progress and speed (job optional); probe checks that the drive is alive; " +
				"resend asks for missing chunks (chunks like \"18,20-22\"); cancel stops a transfer; resume continues one; " +
				"ack tells the helper that every chunk up to upto arrived, moving its sending window without waiting for the ack file. " +
				"Needs the helper started with -disk. The data is NOT returned: when a transfer is done, call goui_disk_received to get the file path on this machine.",
			InputSchema: schema(map[string]any{
				"action":          map[string]any{"type": "string", "enum": []string{"status", "probe", "export", "resend", "cancel", "resume", "ack"}},
				"job":             desc(pInt, "Job number (export, resend, cancel, resume, ack; optional for status)."),
				"chunks":          desc(pStr, `For resend: chunk numbers, e.g. "18,20-22".`),
				"upto":            desc(pInt, "For ack: the highest chunk index the host has received."),
				"fmt":             map[string]any{"type": "string", "enum": []string{"csv", "jsonl", "text"}, "description": "For export: the file format (default csv for tables)."},
				"timeout_seconds": desc(pNum, "Total time to wait for the helper (default 150, at most 1800)."),
			}, "action"),
			run: func(a args) (any, error) {
				act := a.str("action")
				job := int(a.num("job", 0))
				var fl, pos []string
				sub := "disk"
				switch act {
				case "export":
					if job < 1 {
						return nil, fmt.Errorf("export needs job")
					}
					// "job export" and "disk export" are the same request.
					sub = "job"
					pos = []string{"export", strconv.Itoa(job)}
					if f := a.str("fmt"); f != "" {
						fl = append(fl, "-fmt", f)
					}
				case "status", "probe":
					pos = []string{act}
					if act == "status" && job > 0 {
						pos = append(pos, strconv.Itoa(job))
					}
				case "resend":
					if job < 1 || a.str("chunks") == "" {
						return nil, fmt.Errorf("resend needs job and chunks")
					}
					pos = []string{act, strconv.Itoa(job), a.str("chunks")}
				case "cancel", "resume":
					if job < 1 {
						return nil, fmt.Errorf("%s needs job", act)
					}
					pos = []string{act, strconv.Itoa(job)}
				case "ack":
					up := int(a.num("upto", -1))
					if job < 1 || up < 0 {
						return nil, fmt.Errorf("ack needs job and upto")
					}
					pos = []string{act, strconv.Itoa(job), strconv.Itoa(up)}
				default:
					return nil, fmt.Errorf("unknown action %q", act)
				}
				return runRemoteShell(sub, fl, pos, shellSecs(a))
			},
		},
		{
			Name: "goui_disk_received",
			Description: "List the results received over the disk path on THIS machine, or name the file of a finished one. " +
				"list shows job, id, progress, rows and size. get returns only the local file path (gzip) of a finished transfer, never its content: " +
				"open it with your own file tools, filtering as you read, and do not copy it to a synced folder (OneDrive, Dropbox, Google Drive). drop deletes a received result.",
			InputSchema: schema(map[string]any{
				"action": map[string]any{"type": "string", "enum": []string{"list", "get", "drop"}},
				"id":     desc(pStr, "Job number or transfer id (get, drop)."),
			}, "action"),
			run: func(a args) (any, error) {
				var argv []string
				switch act := a.str("action"); act {
				case "list":
					argv = []string{"disk", "ls"}
				case "get", "drop":
					if a.str("id") == "" {
						return nil, fmt.Errorf("%s needs id", act)
					}
					argv = []string{"disk", act, a.str("id")}
				default:
					return nil, fmt.Errorf("unknown action %q", act)
				}
				out, err := runGoui(60, argv...)
				if err != nil {
					return nil, err
				}
				return map[string]any{"output": out}, nil
			},
		},
	}
}
