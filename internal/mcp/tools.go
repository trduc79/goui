package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"goui/internal/automation"
	"goui/internal/cyberarkflow"
	"goui/internal/edge"
	"goui/internal/excel"
	"goui/internal/inputmode"
	"goui/internal/onenote"
	"goui/internal/remotedesktop"
	"goui/internal/slack"
	"goui/internal/storageexplorer"
	"goui/internal/teams"
	"goui/internal/windowsapp"
	"goui/internal/word"
)

func tools(e *automation.Engine) []tool {
	ts := []tool{
		{
			Name:        "goui_slack_open_thread_window",
			Description: "Open a Slack thread permalink in the default browser/new window without changing or taking focus from the Slack Desktop main window.",
			InputSchema: schema(map[string]any{
				"hwnd":    desc(pAnyID, "Optional Slack window handle."),
				"channel": desc(pStr, "Optional Slack channel ID."),
				"root_ts": desc(pStr, "Optional thread root timestamp."),
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := slack.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.OpenThreadInNewWindow(a.str("channel"), a.str("root_ts"))
			},
		},
		{
			Name:        "goui_slack_open_message_window",
			Description: "Open an individual Slack message permalink in the default browser/new window without changing the Slack Desktop main window.",
			InputSchema: schema(map[string]any{
				"hwnd":       desc(pAnyID, "Optional Slack window handle."),
				"channel":    desc(pStr, "Optional Slack channel ID."),
				"message_ts": desc(pStr, "Message timestamp."),
			}, "message_ts"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := slack.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.OpenMessageInNewWindow(a.str("channel"), a.str("message_ts"))
			},
		},
		{
			Name:        "goui_slack_status",
			Description: "Get the current Slack Desktop UIA view, workspace, channel, thread, search state, and window metadata.",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional Slack window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := slack.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Status()
			},
		},
		{
			Name:        "goui_slack_channels",
			Description: "List Slack sidebar channels, DMs, links, workspaces, sections, unread and selected state via UIA.",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional Slack window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := slack.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Channels()
			},
		},
		{
			Name:        "goui_slack_open_channel",
			Description: "Open a Slack channel or DM by name or ID using a background UIA Invoke pattern.",
			InputSchema: schema(map[string]any{
				"hwnd":    desc(pAnyID, "Optional Slack window handle."),
				"channel": desc(pStr, "Channel name or ID."),
			}, "channel"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := slack.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.OpenChannel(a.str("channel"))
			},
		},
		{
			Name:        "goui_slack_read_channel",
			Description: "Read the currently open Slack channel or select a channel by name/ID first.",
			InputSchema: schema(map[string]any{
				"hwnd":    desc(pAnyID, "Optional Slack window handle."),
				"channel": desc(pStr, "Optional channel name or ID."),
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := slack.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.ReadChannel(a.str("channel"))
			},
		},
		{
			Name:        "goui_slack_threads",
			Description: "List Slack Threads view activity using UIA.",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional Slack window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := slack.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Threads()
			},
		},
		{
			Name:        "goui_slack_open_thread",
			Description: "Open a Slack thread from a Threads list root timestamp or by invoking the open thread reply-count action.",
			InputSchema: schema(map[string]any{
				"hwnd":    desc(pAnyID, "Optional Slack window handle."),
				"root_ts": desc(pStr, "Optional thread root timestamp."),
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := slack.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.OpenThread(a.str("root_ts"))
			},
		},
		{
			Name:        "goui_slack_read_thread",
			Description: "Read the currently open Slack thread pane.",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional Slack window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := slack.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.ReadThread()
			},
		},
		{
			Name:        "goui_slack_scroll_thread",
			Description: "Scroll the open Slack thread by repeatedly applying UIA ScrollIntoView.",
			InputSchema: schema(map[string]any{
				"hwnd":      desc(pAnyID, "Optional Slack window handle."),
				"direction": desc(pStr, "up or down."),
				"steps":     desc(pInt, "Number of scroll iterations (default 1)."),
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := slack.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				dir := a.str("direction")
				if dir == "" {
					dir = "up"
				}
				steps := int(a.num("steps", 1))
				return c.ScrollThread(dir, steps)
			},
		},
		{
			Name:        "goui_slack_search",
			Description: "Open Slack search, set a query, invoke a suggestion, and return structured search results.",
			InputSchema: schema(map[string]any{
				"hwnd":    desc(pAnyID, "Optional Slack window handle."),
				"query":   desc(pStr, "Search query."),
				"channel": desc(pStr, "Optional in:<channel> filter."),
			}, "query"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := slack.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Search(a.str("query"), a.str("channel"))
			},
		},
		{
			Name:        "goui_slack_open_search_result",
			Description: "Open a 1-based search result listitem by UIA Invoke.",
			InputSchema: schema(map[string]any{
				"hwnd":  desc(pAnyID, "Optional Slack window handle."),
				"index": desc(pInt, "1-based search result index."),
			}, "index"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := slack.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.OpenSearchResult(int(a.num("index", 1)))
			},
		},
		{
			Name:        "goui_slack_clear_search",
			Description: "Clear Slack search results and try Back in history as fallback to restore the workspace.",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional Slack window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := slack.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.ClearSearch()
			},
		},
		{
			Name:        "goui_teams_status",
			Description: "Get the current Microsoft Teams UIA view: app, conversation name/thread, compose box presence, search text and window metadata.",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional Microsoft Teams window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := teams.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Status()
			},
		},
		{
			Name:        "goui_teams_chats",
			Description: "List Microsoft Teams left-rail chats, group/meeting chats, teams, channels and communities with unread, pinned, presence and selected state via UIA.",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional Microsoft Teams window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := teams.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Chats()
			},
		},
		{
			Name:        "goui_teams_list_teams",
			Description: "List all teams in Microsoft Teams, or only teams owned by the signed-in user, with privacy, member/channel counts and ownership.",
			InputSchema: schema(map[string]any{
				"hwnd":       desc(pAnyID, "Optional Microsoft Teams window handle."),
				"filter":     desc(pStr, "Directory filter: all or owned (default all)."),
				"input_mode": desc(pStr, "Navigation mode: background (default, no focus change), auto (foreground fallback), or foreground."),
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := teams.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				c.TeamMode = a.str("input_mode")
				return c.Teams(a.str("filter"))
			},
		},
		{
			Name:        "goui_teams_read_team",
			Description: "Open a team from the Teams and channels directory, read one channel, and restore the previous Teams view.",
			InputSchema: schema(map[string]any{
				"hwnd":       desc(pAnyID, "Optional Microsoft Teams window handle."),
				"team":       desc(pStr, "Team name."),
				"channel":    desc(pStr, "Channel name; required when the team has multiple channels."),
				"limit":      desc(pInt, "Maximum visible messages to return (default 50, 0 = all)."),
				"input_mode": desc(pStr, "Navigation mode: background (default, no focus change), auto (foreground fallback), or foreground."),
			}, "team"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := teams.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				c.TeamMode = a.str("input_mode")
				return c.ReadTeam(a.str("team"), a.str("channel"), int(a.num("limit", 50)))
			},
		},
		{
			Name:        "goui_teams_find_team",
			Description: "Find text in loaded channel history for a team, or one selected channel, and report skipped channels explicitly.",
			InputSchema: schema(map[string]any{
				"hwnd":       desc(pAnyID, "Optional Microsoft Teams window handle."),
				"team":       desc(pStr, "Team name."),
				"channel":    desc(pStr, "Optional channel name."),
				"text":       desc(pStr, "Text to find."),
				"limit":      desc(pInt, "Maximum visible messages examined per channel (default 50, 0 = all)."),
				"input_mode": desc(pStr, "Navigation mode: background (default, no focus change), auto (foreground fallback), or foreground."),
			}, "team", "text"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := teams.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				c.TeamMode = a.str("input_mode")
				return c.FindTeam(a.str("team"), a.str("channel"), a.str("text"), int(a.num("limit", 50)))
			},
		},
		{
			Name:        "goui_teams_write_team",
			Description: "Preview or post a message to a writable channel in a team the signed-in user owns. Without confirm=true it changes nothing; ask the user before confirming.",
			InputSchema: schema(map[string]any{
				"hwnd":       desc(pAnyID, "Optional Microsoft Teams window handle."),
				"team":       desc(pStr, "Owned team name."),
				"channel":    desc(pStr, "Channel name."),
				"text":       desc(pStr, "Message to post."),
				"confirm":    desc(pBool, "Post the message (default false = preview only)."),
				"input_mode": desc(pStr, "Navigation mode: background (default, no focus change), auto (foreground fallback), or foreground."),
			}, "team", "channel", "text"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := teams.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				c.TeamMode = a.str("input_mode")
				return c.WriteTeam(a.str("team"), a.str("channel"), a.str("text"), a.boolean("confirm"))
			},
		},
		{
			Name:        "goui_teams_email_team",
			Description: "Resolve an owned team's email address. Without confirm=true it only previews; with confirm=true it opens a draft in the configured mail client but never sends automatically.",
			InputSchema: schema(map[string]any{
				"hwnd":       desc(pAnyID, "Optional Microsoft Teams window handle."),
				"team":       desc(pStr, "Owned team name."),
				"subject":    desc(pStr, "Email subject."),
				"body":       desc(pStr, "Email body."),
				"confirm":    desc(pBool, "Open the email draft (default false = preview only)."),
				"input_mode": desc(pStr, "Navigation mode: background (default, no focus change), auto (foreground fallback), or foreground."),
			}, "team"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := teams.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				c.TeamMode = a.str("input_mode")
				return c.EmailTeam(a.str("team"), a.str("subject"), a.str("body"), a.boolean("confirm"))
			},
		},
		{
			Name:        "goui_teams_create_team",
			Description: "Preview or create a private team from scratch. Without confirm=true it changes nothing; ask the user before confirming.",
			InputSchema: schema(map[string]any{
				"hwnd":          desc(pAnyID, "Optional Microsoft Teams window handle."),
				"name":          desc(pStr, "New team name."),
				"description":   desc(pStr, "Optional team description."),
				"first_channel": desc(pStr, "Required name of the team's first channel."),
				"privacy":       desc(pStr, "Team privacy; current supported value is private."),
				"confirm":       desc(pBool, "Create the team (default false = preview only)."),
				"input_mode":    desc(pStr, "Navigation mode: background (default, no focus change), auto (foreground fallback), or foreground."),
			}, "name", "first_channel"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := teams.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				c.TeamMode = a.str("input_mode")
				return c.CreateTeam(a.str("name"), a.str("description"), a.str("first_channel"), a.str("privacy"), a.boolean("confirm"))
			},
		},
		{
			Name:        "goui_teams_open_chat",
			Description: "Open a Microsoft Teams chat, team or channel by name or left-rail row ID using a background UIA SelectionItem pattern, read its messages, then restore the previously open conversation.",
			InputSchema: schema(map[string]any{
				"hwnd":  desc(pAnyID, "Optional Microsoft Teams window handle."),
				"chat":  desc(pStr, "Chat, team or channel name (or left-rail row automation ID)."),
				"limit": desc(pInt, "Maximum messages to return, most recent first kept (default 50, 0 = all)."),
			}, "chat"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := teams.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.OpenChat(a.str("chat"), int(a.num("limit", 50)))
			},
		},
		{
			Name:        "goui_teams_read_chat",
			Description: "Read messages from the currently open Microsoft Teams conversation, or open a chat/team/channel by name first and read it.",
			InputSchema: schema(map[string]any{
				"hwnd":  desc(pAnyID, "Optional Microsoft Teams window handle."),
				"chat":  desc(pStr, "Optional chat, team or channel name or row ID."),
				"limit": desc(pInt, "Maximum messages to return (default 50, 0 = all)."),
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := teams.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.ReadChat(a.str("chat"), int(a.num("limit", 50)))
			},
		},
		{
			Name:        "goui_teams_scroll_messages",
			Description: "Scroll the open Microsoft Teams conversation up or down with UIA ScrollIntoView on the message at the viewport edge, then return the visible structured messages.",
			InputSchema: schema(map[string]any{
				"hwnd":      desc(pAnyID, "Optional Microsoft Teams window handle."),
				"direction": desc(pStr, "up or down (default up)."),
				"steps":     desc(pInt, "Number of scroll iterations (default 1)."),
				"limit":     desc(pInt, "Maximum messages to return (default 50, 0 = all)."),
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := teams.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				dir := a.str("direction")
				if dir == "" {
					dir = "up"
				}
				return c.ScrollMessages(dir, int(a.num("steps", 1)), int(a.num("limit", 50)))
			},
		},
		{
			Name:        "goui_teams_search",
			Description: "Search Microsoft Teams and return visible entries from a results tab. Search mode controls whether input stays in the background or briefly uses the foreground.",
			InputSchema: schema(map[string]any{
				"hwnd":        desc(pAnyID, "Optional Microsoft Teams window handle."),
				"query":       desc(pStr, "Search query."),
				"tab":         desc(pStr, "Results tab: People, Messages, Files or Communities (default Messages)."),
				"limit":       desc(pInt, "Maximum visible results to return (default 50, 0 = all)."),
				"search_mode": desc(pStr, "Input mode: auto, background or foreground (default auto)."),
			}, "query"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := teams.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				c.SearchMode = a.str("search_mode")
				return c.Search(a.str("query"), a.str("tab"), int(a.num("limit", 50)))
			},
		},
		{
			Name:        "goui_teams_clear_search",
			Description: "Clear Microsoft Teams search text and close the results page when possible.",
			InputSchema: schema(map[string]any{
				"hwnd":        desc(pAnyID, "Optional Microsoft Teams window handle."),
				"search_mode": desc(pStr, "Input mode: auto, background or foreground (default auto)."),
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := teams.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				c.SearchMode = a.str("search_mode")
				return c.ClearSearch()
			},
		},
		{
			Name:        "goui_teams_snapshot",
			Description: "Read-only: write Microsoft Teams' UI Automation tree (names, types, positions) to a JSON file and return only a summary. Use this inside a remote session where Teams is only pixels locally. The file can contain chat text: do not echo it.",
			InputSchema: schema(map[string]any{
				"hwnd": desc(pAnyID, "Optional Microsoft Teams window handle."),
				"out":  desc(pStr, "Optional output file. Default is %LOCALAPPDATA%\\goui\\teams-snapshot.json."),
				"max":  desc(pNum, "Maximum elements to write (default 3000)."),
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				snap, err := teams.TakeSnapshot(uintptr(hwnd), int(a.num("max", float64(teams.DefaultSnapshotMax))))
				if err != nil {
					return nil, err
				}
				path := a.str("out")
				if path == "" {
					path = teams.DefaultSnapshotPath()
				}
				if err := teams.SaveSnapshot(path, snap); err != nil {
					return nil, err
				}
				return map[string]any{
					"path":          path,
					"element_count": snap.ElementCount,
					"written":       len(snap.Elements),
					"truncated":     snap.Truncated,
					"window":        snap.Title,
				}, nil
			},
		},
		{
			Name:        "goui_windowsapp_status",
			Description: "Get the Windows App (Windows 365 / Azure Virtual Desktop / remote desktop) window state: selected page, listed devices and any verification prompt currently shown.",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional Windows App window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := windowsapp.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Status()
			},
		},
		{
			Name:        "goui_windowsapp_devices",
			Description: "List devices/resource cards in the Windows App (AVD, Cloud PC, remote desktop) with workspace, favorite and connectable state.",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional Windows App window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := windowsapp.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				devices, err := c.Devices()
				if devices == nil {
					devices = []windowsapp.Device{}
				}
				return devices, err
			},
		},
		{
			Name:        "goui_windowsapp_open",
			Description: "Open the Windows App: start it when it is not running, restore it from the system tray, and return its status. Does not start a remote connection.",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional Windows App window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := windowsapp.Open(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Status()
			},
		},
		{
			Name: "goui_windowsapp_connect",
			Description: "Open a device by name (or card ID) in the Windows App and start the remote connection through the device menu's Connect action. " +
				"If the app asks for verification (credentials, certificate, trust), the prompt is returned UNANSWERED in prompt; ask the user to verify and answer it in the app, then check again.",
			InputSchema: schema(map[string]any{
				"hwnd":   desc(pAnyID, "Optional Windows App window handle."),
				"device": desc(pStr, "Device name (e.g. \"Example Workspace\") or AVD-card ID."),
			}, "device"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := windowsapp.Open(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Connect(a.str("device"))
			},
		},
		{
			Name:        "goui_remotedesktop_status",
			Description: "Get the Remote Desktop Connection (mstsc.exe) state. It reports unlocked, locked (first from the helper over the redirected disk queue, then from a local screenshot classifier), or expired (from the mstsc session-ended dialog). Local captures are discarded in goui and are never returned.",
			InputSchema: schema(map[string]any{
				"hwnd":       desc(pAnyID, "Optional Remote Desktop Connection window handle."),
				"probe_lock": map[string]any{"type": "boolean", "description": "For ambiguous screens, post one right-click, compare a local in-memory patch, and post Escape. The capture is never returned."},
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				argv := []string{"remotedesktop", "status"}
				if hwnd != 0 {
					argv = append(argv, "-hwnd", strconv.FormatUint(uint64(hwnd), 10))
				}
				if a.boolean("probe_lock") {
					argv = append(argv, "-probe-lock")
				}
				out, err := runGoui(15, argv...)
				if err != nil {
					return nil, err
				}
				var status any
				if err := json.Unmarshal([]byte(out), &status); err != nil {
					return nil, err
				}
				return status, nil
			},
		},
		{
			Name:        "goui_input_modes",
			Description: "List, for every supported app (teams, slack, onenote, excel, word, storageexplorer, windowsapp, remotedesktop, act, edge, the remote host), which commands stay in the background, which only activate the app briefly (UI Automation on a Chromium window; the previous window is restored) and which need the app in the foreground with real input. Each entry says whether it was measured on a live app or read from the code. Read-only; takes no action.",
			InputSchema: schema(map[string]any{"app": desc(pStr, "Optional app name filter, e.g. teams.")}),
			run: func(a args) (any, error) {
				entries := inputmode.ForApp(a.str("app"))
				if len(entries) == 0 {
					return nil, fmt.Errorf("no app matches %q (apps: %v)", a.str("app"), inputmode.Apps())
				}
				return map[string]any{"modes": entries}, nil
			},
		},
		{
			Name:        "goui_remotedesktop_recent",
			Description: "List the computers in the Remote Desktop Connection Computer box history (most recent first in the dropdown).",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional Remote Desktop Connection window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := remotedesktop.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				recent, err := c.RecentComputers()
				if recent == nil {
					recent = []string{}
				}
				return recent, err
			},
		},
		{
			Name:        "goui_remotedesktop_open",
			Description: "Open Remote Desktop Connection: start mstsc.exe when it is not running, restore its dialog from the tray, and return its status. Does not start a remote connection.",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional Remote Desktop Connection window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := remotedesktop.Open(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Status()
			},
		},
		{
			Name: "goui_remotedesktop_connect",
			Description: "Type a computer name or IP into the Remote Desktop Connection Computer box and press Connect to start the remote session. " +
				"If the app asks for credentials or a certificate decision, the dialog is returned UNANSWERED in prompt; ask the user to answer it in the app, then check again with goui_remotedesktop_status.",
			InputSchema: schema(map[string]any{
				"hwnd":     desc(pAnyID, "Optional Remote Desktop Connection window handle."),
				"computer": desc(pStr, "Computer name or IP address to connect to, e.g. \"desk.example.com\"."),
			}, "computer"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := remotedesktop.Open(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Connect(a.str("computer"))
			},
		},
		{
			Name:        "goui_remotedesktop_open_rdp",
			Description: "Open a verified downloaded .rdp file in mstsc. Without confirm only validates the file and previews. With confirm=true it opens the file, checks every checkbox in the Connect confirmation, clicks Connect, checks the occasional RDP certificate warning checkbox and clicks Yes, and returns any unrelated credential or blocking prompt.",
			InputSchema: schema(map[string]any{
				"file":    desc(pStr, "RDP file path or EdgeAI handoff path such as ~\\Downloads\\session.rdp."),
				"confirm": desc(pBool, "true = open the RDP file, check every confirmation checkbox, and click Connect."),
			}, "file"),
			run: func(a args) (any, error) {
				return remotedesktop.OpenRDPFile(a.str("file"), a.boolean("confirm"), func(hwnd uintptr) error {
					_, err := e.Key(context.Background(), hwnd, nil, "Enter", true)
					return err
				})
			},
		},
		{
			Name:        "goui_cyberark_connect",
			Description: "PREFERRED CyberArk MCP entry point: run the stable end-to-end CyberArk connection flow for one account and VM. Always use this tool instead of composing EdgeAI CyberArk page actions, download approval, or remotedesktop tools. Preview reports the CyberArk target and existing matching RDP sessions without changing anything. With confirm=true it closes the matching VM session (including its confirmation), downloads and keeps a fresh RDP through EdgeAI, opens it, checks WebAuthn/Drives/Clipboard/Printers, connects, acknowledges the PAM warning, and retries once if the token expires.",
			InputSchema: schema(map[string]any{
				"account":  desc(pStr, "Configured public-safe CyberArk alias, e.g. svc_example."),
				"vm":       desc(pStr, "Exact VM name prefix used both by CyberArk and mstsc session titles, e.g. VM-EXAMPLE01."),
				"endpoint": desc(pStr, "Optional EdgeAI browser endpoint; omit to use the selected orchestrator/profile."),
				"tab":      desc(pStr, "Optional CyberArk tab ID."),
				"edgeai":   desc(pStr, "Optional EdgeAI executable; otherwise GOUI_EDGEAI_EXE or PATH is used."),
				"confirm":  desc(pBool, "true = close the matching session and perform the complete download/open/connect flow."),
			}, "account", "vm"),
			run: func(a args) (any, error) {
				return cyberarkflow.Run(context.Background(), e, cyberarkflow.Options{
					Account:  a.str("account"),
					VM:       a.str("vm"),
					Endpoint: a.str("endpoint"),
					Tab:      a.str("tab"),
					Exe:      a.str("edgeai"),
					Confirm:  a.boolean("confirm"),
				})
			},
		},
		{
			Name:        "goui_remotedesktop_close_vm",
			Description: "Find mstsc session windows whose title starts with a VM name. Without confirm only previews exact matches. With confirm=true it closes only those matching sessions and waits until they are gone, so CyberArk can safely download a fresh RDP for the same VM.",
			InputSchema: schema(map[string]any{
				"vm":      desc(pStr, "VM name prefix, e.g. vm-example02."),
				"confirm": desc(pBool, "true = close matching Remote Desktop sessions."),
			}, "vm"),
			run: func(a args) (any, error) {
				return remotedesktop.CloseVM(a.str("vm"), a.boolean("confirm"))
			},
		},
		{
			Name:        "goui_storageexplorer_status",
			Description: "Get the Azure Storage Explorer state: selected resource-tree node, active tab, blob path/count, and the Properties panel entries.",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional Azure Storage Explorer window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := storageexplorer.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Status()
			},
		},
		{
			Name:        "goui_storageexplorer_nodes",
			Description: "List the Azure Storage Explorer resource tree (accounts, containers, subscriptions) with depth, detail, selection and offscreen state.",
			InputSchema: schema(mergeProps(map[string]any{"hwnd": desc(pAnyID, "Optional Azure Storage Explorer window handle.")}, map[string]any{
				"limit": desc(pInt, "Maximum nodes to return (default 500, 0 = all)."),
			})),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := storageexplorer.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				nodes, err := c.Nodes()
				if err != nil {
					return nil, err
				}
				if limit := int(a.num("limit", 500)); limit > 0 && len(nodes) > limit {
					nodes = nodes[:limit]
				}
				return nodes, nil
			},
		},
		{
			Name:        "goui_storageexplorer_select_node",
			Description: "Select a resource-tree node by name or id with the UIA SelectionItem pattern, read its Properties panel, then restore the previously selected node.",
			InputSchema: schema(map[string]any{
				"hwnd": desc(pAnyID, "Optional Azure Storage Explorer window handle."),
				"node": desc(pStr, "Tree node name or id (e.g. a storage account or container)."),
			}, "node"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := storageexplorer.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.SelectNode(a.str("node"))
			},
		},
		{
			Name:        "goui_storageexplorer_properties",
			Description: "Read the Properties panel (label/value pairs) for the current Azure Storage Explorer selection.",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional Azure Storage Explorer window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := storageexplorer.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Properties()
			},
		},
		{
			Name:        "goui_storageexplorer_blobs",
			Description: "List the rows of the active Blob Explorer grid (name, kind, last modified, access tier) with an optional case-insensitive name filter.",
			InputSchema: schema(map[string]any{
				"hwnd":   desc(pAnyID, "Optional Azure Storage Explorer window handle."),
				"filter": desc(pStr, "Optional blob name substring."),
				"limit":  desc(pInt, "Maximum rows to return (default 500, 0 = all)."),
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := storageexplorer.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Blobs(a.str("filter"), int(a.num("limit", 500)))
			},
		},
		{
			Name:        "goui_storageexplorer_open_container",
			Description: "Open an account/container node in the Azure Storage Explorer resource tree and report the tab serving it (reused when the container was already open), blob path and row count.",
			InputSchema: schema(map[string]any{
				"hwnd": desc(pAnyID, "Optional Azure Storage Explorer window handle."),
				"node": desc(pStr, "Tree node name or id."),
			}, "node"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := storageexplorer.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.OpenContainer(a.str("node"))
			},
		},
		{
			Name:        "goui_storageexplorer_filter_blobs",
			Description: "Set the Blob Explorer prefix filter (case-sensitive; empty clears it) and return the matching grid rows.",
			InputSchema: schema(map[string]any{
				"hwnd":   desc(pAnyID, "Optional Azure Storage Explorer window handle."),
				"prefix": desc(pStr, "Prefix filter; empty clears."),
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := storageexplorer.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.SetFilter(a.str("prefix"))
			},
		},
		{
			Name:        "goui_storageexplorer_sort_blobs",
			Description: "Sort the Blob Explorer grid by the Last Modified column (descending by default) by invoking the column header until the row order matches.",
			InputSchema: schema(map[string]any{
				"hwnd":  desc(pAnyID, "Optional Azure Storage Explorer window handle."),
				"order": desc(pStr, "desc (default) or asc."),
				"limit": desc(pInt, "Maximum rows to return (default 500, 0 = all)."),
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := storageexplorer.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				descending := a.str("order") != "asc"
				return c.SortBlobs(descending, int(a.num("limit", 500)))
			},
		},
		{
			Name: "goui_storageexplorer_break_lease",
			Description: "Break the lease of a blob in Azure Storage Explorer. Without confirm=true it only reports whether Break Lease is available and dismisses the menu; " +
				"with confirm=true it invokes Break Lease and answers the app's confirmation dialog. Ask the user before confirming.",
			InputSchema: schema(map[string]any{
				"hwnd":    desc(pAnyID, "Optional Azure Storage Explorer window handle."),
				"blob":    desc(pStr, "Blob name."),
				"confirm": desc(pBool, "Actually break the lease (default false = check availability only)."),
			}, "blob"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := storageexplorer.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.BreakLease(a.str("blob"), a.boolean("confirm"))
			},
		},
		{
			Name:        "goui_storageexplorer_navigate",
			Description: "Type a path into the Blob Explorer address bar and wait until it opens. The path may be a suffix of the breadcrumb (e.g. a container/subdirectory).",
			InputSchema: schema(map[string]any{
				"hwnd": desc(pAnyID, "Optional Azure Storage Explorer window handle."),
				"path": desc(pStr, "Blob Explorer path (suffix of container/…/directory)."),
			}, "path"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := storageexplorer.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				p, err := c.Navigate(a.str("path"))
				if err != nil {
					return nil, err
				}
				return map[string]any{"path": p}, nil
			},
		},
		{
			Name: "goui_storageexplorer_tree",
			Description: "Recursively list all folders/files under a Blob Explorer path with metadata (kind, last modified, access tier, full path). " +
				"The original path is restored afterwards. Depth-first walk; directories are opened by invoking their grid row.",
			InputSchema: schema(map[string]any{
				"hwnd":  desc(pAnyID, "Optional Azure Storage Explorer window handle."),
				"path":  desc(pStr, "Path suffix to start from (empty = current directory)."),
				"depth": desc(pInt, "Maximum directory depth (-1 = all, default)."),
				"limit": desc(pInt, "Maximum items (default 500, 0 = all)."),
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := storageexplorer.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Tree(a.str("path"), int(a.num("depth", -1)), int(a.num("limit", 500)))
			},
		},
		{
			Name:        "goui_slack_windows",
			Description: "List every Slack Desktop top-level window (main, other workspaces, popped-out conversations) with hwnd, title, visibility and foreground state, best candidate first. Pass a hwnd to the other slack tools to run parallel jobs on separate windows.",
			InputSchema: schema(nil),
			run: func(a args) (any, error) {
				return slack.Windows(), nil
			},
		},
		{
			Name:        "goui_teams_windows",
			Description: "List every Microsoft Teams top-level window (main, other accounts, popped-out chats) with hwnd, title, visibility and foreground state, best candidate first. Pass a hwnd to the other teams tools to run parallel jobs on separate windows.",
			InputSchema: schema(nil),
			run: func(a args) (any, error) {
				return teams.Windows(), nil
			},
		},
		{
			Name:        "goui_edge_windows",
			Description: "List every visible local Microsoft Edge browser window (undocked DevTools excluded) with hwnd, title, class, exe, pid, visible, minimized and foreground state, best candidate first. Each hwnd is a separate target for the generic window/control tools (goui_window_info, goui_click, goui_key, ...) so parallel tasks can each own a window; nothing is restored. Local-only: edgeai (goui_remote_edge) targets a profile/tab over CDP instead and does not take an hwnd.",
			InputSchema: schema(nil),
			run: func(a args) (any, error) {
				return edge.Windows(), nil
			},
		},
		{
			Name:        "goui_edge_status",
			Description: "Get the native Edge window status: active tab, omnibox URL, page title and any open dialog (text, fields, buttons; credential/certificate prompts are flagged and never answered).",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional Edge window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := edge.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Status()
			},
		},
		{
			Name:        "goui_edge_tabs",
			Description: "List the native Edge tab strip (1-based position, name, selected state); the position addresses goui_edge_activate_tab's index.",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional Edge window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := edge.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Tabs()
			},
		},
		{
			Name:        "goui_edge_navigate",
			Description: "Put a URL or search text in Edge's address bar and press Enter, then verify the omnibox or page title changed. Uses background posted input only.",
			InputSchema: schema(map[string]any{
				"hwnd": desc(pAnyID, "Optional Edge window handle."),
				"url":  desc(pStr, "URL or search text."),
			}, "url"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := edge.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Navigate(a.str("url"))
			},
		},
		{
			Name:        "goui_edge_activate_tab",
			Description: "Select an Edge tab by name or 1-based index with the UIA SelectionItem pattern.",
			InputSchema: schema(map[string]any{
				"hwnd":  desc(pAnyID, "Optional Edge window handle."),
				"tab":   desc(pStr, "Tab name."),
				"index": desc(pInt, "1-based tab index (overrides tab)."),
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := edge.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.ActivateTab(a.str("tab"), int(a.num("index", 0)))
			},
		},
		{
			Name: "goui_edge_answer_dialog",
			Description: "Fill fields by name and press a button in an open Edge dialog. " +
				"Credential/certificate prompts are refused, never answered, and returned for the user. Field values are typed into the app but never logged.",
			InputSchema: schema(map[string]any{
				"hwnd":   desc(pAnyID, "Optional Edge window handle."),
				"fields": map[string]any{"type": "object", "additionalProperties": pStr, "description": "Field name (exact or unique substring) -> value."},
				"button": desc(pStr, "Button name to press."),
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := edge.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				values := map[string]string{}
				if m, ok := a["fields"].(map[string]any); ok {
					for k, v := range m {
						if str, ok := v.(string); ok {
							values[k] = str
						}
					}
				}
				return c.AnswerDialog(values, a.str("button"))
			},
		},
		{
			Name:        "goui_edge_downloads",
			Description: "List items and actions currently visible in Edge's native Downloads flyout.",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional main Edge or Downloads window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := edge.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Downloads()
			},
		},
		{
			Name: "goui_edge_keep_download",
			Description: "Open Edge's native Downloads flyout and click Keep for one warning-blocked download. " +
				"This overrides Edge's download warning, so the exact file should be inspected and confirm=true is required.",
			InputSchema: schema(map[string]any{
				"hwnd":       desc(pAnyID, "Optional main Edge or Downloads window handle."),
				"file":       desc(pStr, "File name or unique substring. All supplied selector fields must match."),
				"extensions": map[string]any{"type": "array", "items": pStr, "description": "Allowed file extensions, for example [\".rdp\"]. Overrides GOUI_EDGE_DOWNLOAD_EXTENSIONS when supplied."},
				"patterns":   map[string]any{"type": "array", "items": pStr, "description": "Allowed case-insensitive filename regexes. Entries are OR; overrides GOUI_EDGE_DOWNLOAD_PATTERNS when supplied."},
				"confirm":    desc(pBool, "Approve the download warning override; must be true to click Keep."),
			}),
			run: func(a args) (any, error) {
				confirmed, _ := a["confirm"].(bool)
				if !confirmed {
					return map[string]any{
						"action":  "needs_confirmation",
						"file":    a.str("file"),
						"message": "inspect the download first; call again with confirm=true to click Keep",
					}, nil
				}
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := edge.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.KeepDownloadMatching(edge.DownloadMatch{
					File:       a.str("file"),
					Extensions: a.strs("extensions"),
					Patterns:   a.strs("patterns"),
				})
			},
		},
		{
			Name:        "goui_onenote_status",
			Description: "Open OneNote if needed and return its window, active tab, [W] writability status, tabs, and navigation items.",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional OneNote window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := onenote.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Status()
			},
		},
		{
			Name:        "goui_onenote_open",
			Description: "Navigate OneNote by selecting or invoking a notebook, section, page, or tab by name.",
			InputSchema: schema(map[string]any{
				"hwnd": desc(pAnyID, "Optional OneNote window handle."),
				"name": desc(pStr, "Notebook, section, page, or tab name."),
				"id":   desc(pStr, "Optional stable navigation candidate ID returned by an ambiguous open."),
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := onenote.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Open(a.str("name"), a.str("id"))
			},
		},
		{
			Name:        "goui_onenote_read",
			Description: "Read the currently open OneNote page through UI Automation.",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional OneNote window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := onenote.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Read()
			},
		},
		{
			Name:        "goui_onenote_write",
			Description: "Write to a OneNote page only when it is the active tab whose name contains [W]. Optionally navigate to a named tab first.",
			InputSchema: schema(map[string]any{
				"hwnd":      desc(pAnyID, "Optional OneNote window handle."),
				"target":    desc(pStr, "Optional page or tab name to open before writing."),
				"target_id": desc(pStr, "Optional navigation candidate ID for an ambiguous target."),
				"text":      desc(pStr, "Text to write."),
				"append":    desc(pBool, "Append to existing page text instead of replacing it."),
			}, "text"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := onenote.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Write(a.str("target"), a.str("text"), a.boolean("append"), a.str("target_id"))
			},
		},
		{
			Name:        "goui_excel_status",
			Description: "Return the Excel workbook, sheet tabs, active sheet, selected cell, formula bar and how many cells the accessibility tree exposes. Read-only; never starts Excel (open a workbook first).",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional Microsoft Excel window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := excel.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Status()
			},
		},
		{
			Name:        "goui_excel_sheets",
			Description: "List the worksheet tabs of the open Excel workbook, with which one is active.",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional Microsoft Excel window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := excel.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Sheets()
			},
		},
		{
			Name:        "goui_excel_open",
			Description: "Select a worksheet tab by name and wait until it is active. Uses UI Automation selection; it does not edit the workbook.",
			InputSchema: schema(map[string]any{
				"hwnd":  desc(pAnyID, "Optional Microsoft Excel window handle."),
				"sheet": desc(pStr, "Worksheet name (exact first, then substring)."),
			}, "sheet"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := excel.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Open(a.str("sheet"))
			},
		},
		{
			Name: "goui_excel_read",
			Description: "Read the visible cells of an Excel sheet through UI Automation, optionally selecting the sheet first and restricting to a range. " +
				"Returns address, row, column and value per cell; read-only.",
			InputSchema: schema(map[string]any{
				"hwnd":  desc(pAnyID, "Optional Microsoft Excel window handle."),
				"sheet": desc(pStr, "Optional worksheet to open before reading."),
				"range": desc(pStr, "Optional cell range, e.g. A1:C10."),
				"limit": desc(pInt, "Maximum cells (default 200, cap 5000)."),
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := excel.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Read(a.str("sheet"), a.str("range"), int(a.num("limit", 200)))
			},
		},
		{
			Name:        "goui_excel_select",
			Description: "Move the Excel selection to a cell (A1 form) through UI Automation and wait until it is selected. Does not type or edit.",
			InputSchema: schema(map[string]any{
				"hwnd": desc(pAnyID, "Optional Microsoft Excel window handle."),
				"cell": desc(pStr, "Cell address, e.g. B7."),
			}, "cell"),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := excel.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Select(a.str("cell"))
			},
		},
		{
			Name:        "goui_excel_snapshot",
			Description: "Return the raw Excel UI Automation tree (element type, name, automation id, value) for when a caller needs to see the structure behind the parsed cells.",
			InputSchema: schema(map[string]any{
				"hwnd": desc(pAnyID, "Optional Microsoft Excel window handle."),
				"max":  desc(pInt, "Maximum nodes (default all)."),
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := excel.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Snapshot(int(a.num("max", 0)))
			},
		},
		{
			Name:        "goui_word_status",
			Description: "Return the open Word document, its word count and whether it is read-only. Read-only; never starts Word (open a document first).",
			InputSchema: schema(map[string]any{"hwnd": desc(pAnyID, "Optional Microsoft Word window handle.")}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := word.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Status()
			},
		},
		{
			Name:        "goui_word_read",
			Description: "Read the open Word document's text through UI Automation TextPattern, with paragraphs and word count. Read-only; never edits the document.",
			InputSchema: schema(map[string]any{
				"hwnd": desc(pAnyID, "Optional Microsoft Word window handle."),
				"max":  desc(pInt, "Maximum characters (default 100000, cap 1000000)."),
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := word.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Read(int(a.num("max", 0)))
			},
		},
		{
			Name:        "goui_word_snapshot",
			Description: "Return the raw Word UI Automation tree (element type, name, class, automation id) for when a caller needs to see the structure behind the document.",
			InputSchema: schema(map[string]any{
				"hwnd": desc(pAnyID, "Optional Microsoft Word window handle."),
				"max":  desc(pInt, "Maximum nodes (default all)."),
			}),
			run: func(a args) (any, error) {
				hwnd, _, err := hwndArg(a, "hwnd")
				if err != nil {
					return nil, err
				}
				c, err := word.New(uintptr(hwnd))
				if err != nil {
					return nil, err
				}
				defer c.Close()
				return c.Snapshot(int(a.num("max", 0)))
			},
		},
		{
			Name: "goui_windows",
			Description: "List top-level windows in Z order with hwnd, title, class, pid, exe, rect, visible/minimized/maximized/foreground/topmost flags. " +
				"Use this first to find the application window; then pass its hwnd to other tools.",
			InputSchema: schema(map[string]any{
				"all": desc(pBool, "Include hidden and untitled windows (default false: visible titled windows only)."),
			}),
			run: func(a args) (any, error) {
				wins := e.AllWindows(a.boolean("all"))
				if wins == nil {
					wins = []automation.Window{}
				}
				return wins, nil
			},
		},
		{
			Name: "goui_find_window",
			Description: "Find all windows matching selectors (title substring/wildcard, exact_title, class, exe, pid, hwnd). Returns a list of matching windows, foreground first. " +
				"Criteria are combined with AND. Use goui_windows to discover, or pass hwnd directly when already known.",
			InputSchema: schema(windowProps()),
			run: func(a args) (any, error) {
				q, err := windowQuery(a)
				if err != nil {
					return nil, err
				}
				wins := e.FindWindows(q)
				if wins == nil {
					wins = []automation.Window{}
				}
				return map[string]any{"query": q.String(), "count": len(wins), "windows": wins}, nil
			},
		},
		{
			Name:        "goui_window_info",
			Description: "Get current details (title, class, exe, pid, rect, state flags) of one window matching the selector, usually hwnd.",
			InputSchema: schema(windowProps()),
			run: func(a args) (any, error) {
				w, err := resolveWindow(e, a)
				if err != nil {
					return nil, err
				}
				return w, nil
			},
		},
		{
			Name: "goui_controls",
			Description: "List child controls of a window: hwnd, text, class, type, id, rect, visible, enabled, depth, parent. " +
				"Use control_hwnd directly for goui_click/goui_type/goui_key, or filter with control_text/control_class/control_type/control_id to find a button, edit box, etc. " +
				"Win32 controls are enumerated (standard dialogs, WinForms, many desktop apps); for apps that draw their own UI use goui_screenshot.",
			InputSchema: schema(mergeProps(windowProps(), controlProps(), map[string]any{
				"all":   desc(pBool, "Include hidden controls (default false)."),
				"limit": desc(pNum, "Maximum controls to return (default 500, 0 = no limit)."),
			})),
			run: func(a args) (any, error) {
				win, err := resolveWindow(e, a)
				if err != nil {
					return nil, err
				}
				cq, err := controlQuery(a)
				if err != nil {
					return nil, err
				}
				q := automation.ControlQuery{}
				if cq != nil {
					q = *cq
				}
				all := a.boolean("all") || q.IncludeHidden
				cs, err := e.Controls(win.HWND, q, all)
				if err != nil {
					return nil, err
				}
				total := len(cs)
				limit := int(a.num("limit", 500))
				truncated := false
				if limit > 0 && len(cs) > limit {
					cs = cs[:limit]
					truncated = true
				}
				if cs == nil {
					cs = []automation.Control{}
				}
				return map[string]any{
					"window": win, "total": total, "returned": len(cs),
					"truncated": truncated, "controls": cs,
				}, nil
			},
		},
		{
			Name: "goui_screenshot",
			Description: "Capture a screenshot and return it as a PNG image plus JSON metadata (width, height, source, rect). " +
				"With a window selector (hwnd/title/exe/...) it captures that window (PrintWindow, including occluded areas where supported); " +
				"without one it captures the whole virtual desktop, or the screen rectangle x,y,width,height if all four are given. " +
				"Optionally save to save_path on disk. Use screenshots to see the current state of apps that do not expose Win32 controls.",
			InputSchema: schema(mergeProps(windowProps(), map[string]any{
				"x":         desc(pNum, "Screen rectangle left (requires y, width and height)."),
				"y":         desc(pNum, "Screen rectangle top."),
				"width":     desc(pNum, "Screen rectangle width."),
				"height":    desc(pNum, "Screen rectangle height."),
				"save_path": desc(pStr, "Optional file path to also save the PNG."),
			})),
			run: func(a args) (any, error) {
				win, hasWin, err := maybeWindow(e, a)
				if err != nil {
					return nil, err
				}
				var hwnd uintptr
				var rect *automation.Rect
				if hasWin {
					hwnd = win.HWND
				} else {
					anyRect := a.has("x") || a.has("y") || a.has("width") || a.has("height")
					if anyRect {
						x, okx, err := int32PtrArg(a, "x")
						if err != nil {
							return nil, err
						}
						y, oky, err := int32PtrArg(a, "y")
						if err != nil {
							return nil, err
						}
						w, okw, err := int32PtrArg(a, "width")
						if err != nil {
							return nil, err
						}
						h, okh, err := int32PtrArg(a, "height")
						if err != nil {
							return nil, err
						}
						if !okx || !oky || !okw || !okh {
							return nil, errors.New("screen rectangle requires all of x, y, width and height")
						}
						if *w <= 0 || *h <= 0 {
							return nil, errors.New("width and height must be positive")
						}
						rect = &automation.Rect{Left: *x, Top: *y, Right: *x + *w, Bottom: *y + *h}
					}
				}
				res, err := e.Screenshot(hwnd, rect, a.str("save_path"))
				if err != nil {
					return nil, err
				}
				return ImageResult{Text: jsonText(res), PNG: res.PNG}, nil
			},
		},
		{
			Name: "goui_click",
			Description: "Click a control, a window, or screen coordinates. " +
				"Targets: control_hwnd/control_text/... clicks the control's center; x/y clicks screen coordinates (both required); with only a window it clicks the window client center. " +
				"Background by default (foreground=false): standard buttons use BM_CLICK, other targets get posted mouse messages (no focus needed). " +
				"foreground=true activates the target window through the serialized foreground queue and uses real SendInput at the screen point. " +
				"Note: for background coordinate clicks, x/y are still screen coordinates and are converted to client coordinates of the target window.",
			InputSchema: schema(mergeProps(windowProps(), controlProps(), map[string]any{
				"x":          desc(pNum, "Screen x coordinate (requires y)."),
				"y":          desc(pNum, "Screen y coordinate (requires x)."),
				"button":     desc(pStr, "left (default), right or middle."),
				"double":     desc(pBool, "Double click."),
				"foreground": desc(pBool, "Use the foreground queue and real SendInput."),
			})),
			run: func(a args) (any, error) {
				win, cq, err := resolveActionWindow(e, a)
				if err != nil {
					return nil, err
				}
				x, _, err := int32PtrArg(a, "x")
				if err != nil {
					return nil, err
				}
				y, _, err := int32PtrArg(a, "y")
				if err != nil {
					return nil, err
				}
				if (x == nil) != (y == nil) {
					return nil, errors.New("x and y must be provided together")
				}
				return e.Click(context.Background(), win.HWND, cq, automation.ClickOptions{
					Button:     a.str("button"),
					Double:     a.boolean("double"),
					Foreground: a.boolean("foreground"),
					X:          x, Y: y,
				})
			},
		},
		{
			Name: "goui_type",
			Description: "Enter text without touching the foreground by default (foreground=false): with a control selector it replaces the control's text using WM_SETTEXT (append=true appends, submit=true triggers the default/OK button in the background). " +
				"With only a window it targets that window's single visible edit control; if there is none or several, pass a control selector (call goui_controls with control_type=edit). " +
				"foreground=true activates the window through the foreground queue, clicks the control if given, selects existing content unless append=true, types with SendInput, and presses Enter if submit=true. " +
				"Use goui_set_text for an explicit control WM_SETTEXT.",
			InputSchema: schema(mergeProps(windowProps(), controlProps(), map[string]any{
				"text":       desc(pStr, "Text to enter."),
				"append":     desc(pBool, "Append instead of replacing existing text."),
				"submit":     desc(pBool, "Press Enter / trigger default button afterwards."),
				"foreground": desc(pBool, "Force foreground SendInput typing through the queue."),
			}), "text"),
			run: func(a args) (any, error) {
				if !a.has("text") {
					return nil, errors.New("text is required")
				}
				cq, err := controlQuery(a)
				if err != nil {
					return nil, err
				}
				win, ok, err := maybeWindow(e, a)
				if err != nil {
					return nil, err
				}
				var hwnd uintptr
				if ok {
					hwnd = win.HWND
				} else if cq != nil && cq.HWND != 0 {
					w, err := e.WindowForControl(cq.HWND)
					if err != nil {
						return nil, err
					}
					hwnd = w.HWND
				} else if cq != nil {
					return nil, errors.New("a target window is required to resolve a control selector")
				}
				return e.TypeText(context.Background(), hwnd, cq, a.str("text"), automation.TypeOptions{
					Append: a.boolean("append"), Submit: a.boolean("submit"), Foreground: a.boolean("foreground"),
				})
			},
		},
		{
			Name: "goui_key",
			Description: "Send a key chord such as Enter, Escape, Tab, Control+A, Alt+F4, Shift+F5. " +
				"With a window and foreground=false (default) it posts WM_KEYDOWN/WM_KEYUP to the control (if selected) or window in the background, with no focus change. " +
				"foreground=true activates the window through the foreground queue and sends the chord with SendInput (with a control selector it first clicks the control to focus it); " +
				"if no window is given, foreground=true sends to the current foreground window, while foreground=false requires a window.",
			InputSchema: schema(mergeProps(windowProps(), controlProps(), map[string]any{
				"key":        desc(pStr, `Key chord, e.g. "Enter", "Control+A", "Alt+F4".`),
				"chord":      desc(pStr, "Alias for key."),
				"foreground": desc(pBool, "Use foreground SendInput through the queue."),
				"confirm":    desc(pBool, "Allow a chord that closes the window (Alt+F4)."),
			})),
			run: func(a args) (any, error) {
				chord := a.str("key")
				if chord == "" {
					chord = a.str("chord")
				}
				if chord == "" {
					return nil, errors.New("key (or chord) is required")
				}
				if closesWindow(chord) && !a.boolean("confirm") {
					return nil, fmt.Errorf("%s closes the window: pass confirm=true only if that is really wanted", chord)
				}
				win, cq, err := resolveActionWindow(e, a)
				if err != nil {
					// No window target: only send to the current foreground with explicit foreground=true.
					noWindow := !a.has("window") && !a.has("hwnd") && !a.has("title") && !a.has("class") && !a.has("exe") && !a.has("pid")
					if noWindow && cq == nil {
						if !a.boolean("foreground") {
							return nil, errors.New("a target window is required for background keys; provide hwnd/window/title or set foreground=true to send to the current foreground window")
						}
						return e.Key(context.Background(), 0, nil, chord, true)
					}
					return nil, err
				}
				return e.Key(context.Background(), win.HWND, cq, chord, a.boolean("foreground"))
			},
		},
		{
			Name:        "goui_set_text",
			Description: "Set a control's text in the background with WM_SETTEXT (no foreground needed). Requires a window selector and a control selector (prefer control_hwnd). Returns the resulting text read back from the control.",
			InputSchema: schema(mergeProps(windowProps(), controlProps(), map[string]any{"text": desc(pStr, "New text.")}), "text"),
			run: func(a args) (any, error) {
				if !a.has("text") {
					return nil, errors.New("text is required")
				}
				win, cq, err := resolveActionWindow(e, a)
				if err != nil {
					return nil, err
				}
				if cq == nil {
					return nil, errors.New("a control selector is required (control_hwnd, control_text, control_class, control_type or control_id)")
				}
				return e.SetText(win.HWND, *cq, a.str("text"))
			},
		},
		{
			Name:        "goui_activate",
			Description: "Bring a window to the foreground through the serialized foreground queue (waits until it is actually foreground). Use goui_pin if focus keeps getting stolen.",
			InputSchema: schema(windowProps()),
			run: func(a args) (any, error) {
				win, err := resolveWindow(e, a)
				if err != nil {
					return nil, err
				}
				return e.WindowState(context.Background(), win.HWND, "activate")
			},
		},
		{
			Name:        "goui_window_state",
			Description: "Change a window's state: show, hide, maximize, minimize, restore, activate (foreground queue) or close (posts WM_CLOSE; ask before closing unsaved work).",
			InputSchema: schema(mergeProps(windowProps(), map[string]any{
				"action": desc(pStr, "show | hide | maximize | minimize | restore | activate | close"),
			}), "action"),
			run: func(a args) (any, error) {
				action := a.str("action")
				if action == "" {
					return nil, errors.New("action is required")
				}
				win, err := resolveWindow(e, a)
				if err != nil {
					return nil, err
				}
				return e.WindowState(context.Background(), win.HWND, action)
			},
		},
		{
			Name:        "goui_move_window",
			Description: "Move or resize a window. Omitted fields keep their current values.",
			InputSchema: schema(mergeProps(windowProps(), map[string]any{
				"x": desc(pNum, "New left position (screen pixels)."), "y": desc(pNum, "New top position."),
				"width": desc(pNum, "New width."), "height": desc(pNum, "New height."),
			})),
			run: func(a args) (any, error) {
				win, err := resolveWindow(e, a)
				if err != nil {
					return nil, err
				}
				x, _, err := int32PtrArg(a, "x")
				if err != nil {
					return nil, err
				}
				y, _, err := int32PtrArg(a, "y")
				if err != nil {
					return nil, err
				}
				w, _, err := int32PtrArg(a, "width")
				if err != nil {
					return nil, err
				}
				h, _, err := int32PtrArg(a, "height")
				if err != nil {
					return nil, err
				}
				return e.MoveWindow(win.HWND, x, y, w, h)
			},
		},
		{
			Name: "goui_scroll",
			Description: "Scroll the mouse wheel. delta is in notches (positive = up, negative = down; default -3). " +
				"With a window and foreground=false (default) it posts WM_MOUSEWHEEL to the window in the background (no focus change; a window is required). " +
				"foreground=true moves the cursor to x/y (or the window center / current cursor) and uses SendInput in the foreground queue.",
			InputSchema: schema(mergeProps(windowProps(), map[string]any{
				"delta":      desc(pNum, "Wheel notches (default -3)."),
				"x":          desc(pNum, "Screen x (requires y)."),
				"y":          desc(pNum, "Screen y (requires x)."),
				"foreground": desc(pBool, "Use foreground SendInput through the queue."),
			})),
			run: func(a args) (any, error) {
				win, ok, err := maybeWindow(e, a)
				if err != nil {
					return nil, err
				}
				var hwnd uintptr
				if ok {
					hwnd = win.HWND
				}
				x, _, err := int32PtrArg(a, "x")
				if err != nil {
					return nil, err
				}
				y, _, err := int32PtrArg(a, "y")
				if err != nil {
					return nil, err
				}
				if (x == nil) != (y == nil) {
					return nil, errors.New("x and y must be provided together")
				}
				return e.Scroll(context.Background(), hwnd, automation.ScrollOptions{
					Delta: int32(a.num("delta", -3)), Foreground: a.boolean("foreground"), X: x, Y: y,
				})
			},
		},
		{
			Name:        "goui_wait_window",
			Description: "Wait until a window matching the selector exists (polls every 100 ms), returning it. Use after launching an app or triggering a dialog.",
			InputSchema: schema(mergeProps(windowProps(), map[string]any{
				"timeout_ms": desc(pNum, "Timeout in milliseconds (default 30000)."),
			})),
			run: func(a args) (any, error) {
				q, err := windowQuery(a)
				if err != nil {
					return nil, err
				}
				if q.Empty() {
					return nil, errors.New("a window query is required (title, exe, class, pid, hwnd or window)")
				}
				timeout := time.Duration(a.num("timeout_ms", 30000)) * time.Millisecond
				return e.WaitWindow(context.Background(), q, timeout)
			},
		},
		{
			Name: "goui_pin",
			Description: "Pin a window in the foreground: makes it topmost and re-activates it (every 75 ms) whenever another window/process steals focus. " +
				"Dialogs belonging to the same process are allowed to stay in front. While a window is pinned, foreground actions on windows from other processes are refused until goui_unpin; " +
				"background actions still work normally. Pinning a new window replaces the previous pin. Pins automatically expire after five minutes by default.",
			InputSchema: schema(mergeProps(windowProps(), map[string]any{
				"timeout_ms": desc(pNum, "Auto-unpin timeout in milliseconds (default 300000; 0 keeps it pinned until goui_unpin)."),
			})),
			run: func(a args) (any, error) {
				win, err := resolveWindow(e, a)
				if err != nil {
					return nil, err
				}
				timeoutMS := a.num("timeout_ms", float64(automation.DefaultPinTimeout/time.Millisecond))
				if timeoutMS < 0 {
					return nil, errors.New("timeout_ms must be non-negative")
				}
				timeout := time.Duration(timeoutMS) * time.Millisecond
				return e.Pins.PinFor(win.HWND, timeout)
			},
		},
		{
			Name:        "goui_unpin",
			Description: "Remove the foreground pin and restore the window's previous topmost state.",
			InputSchema: schema(nil),
			run: func(a args) (any, error) {
				info, ok := e.Pins.Current()
				if err := e.Pins.Unpin(); err != nil {
					return nil, err
				}
				return map[string]any{"unpinned": ok, "pin": info}, nil
			},
		},
		{
			Name:        "goui_status",
			Description: "Show the foreground queue (active/queued actions, totals), the current pin, and the current foreground window.",
			InputSchema: schema(nil),
			run: func(a args) (any, error) {
				out := map[string]any{"queue": e.FG.Status()}
				if info, ok := e.Pins.Current(); ok {
					out["pinned"] = info
				} else {
					out["pinned"] = nil
				}
				if fg, err := e.ForegroundWindow(); err == nil {
					out["foreground"] = fg
				} else {
					out["foreground"] = nil
				}
				return out, nil
			},
		},
	}
	ts = append(ts, appLinkTool())
	ts = append(ts, remoteEdgeTool())
	ts = append(ts, remoteShellTools()...)
	ts = append(ts, radarTools()...)
	ts = append(ts, remoteDiskTools()...)
	ts = append(ts, remoteUpdateTool())
	ts = append(ts, remoteKeepAliveTool())
	return ts
}
