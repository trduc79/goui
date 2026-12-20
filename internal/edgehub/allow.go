package edgehub

import (
	"fmt"
	"strings"
)

// topCommands are the edgeai commands the helper will run. Not here: eval,
// screenshot, close, stop, serve, portal, mcp, profile-open and anything else
// that runs code, ends the hub, or copies a profile.
var topCommands = map[string]bool{
	"status": true, "tabs": true, "select": true, "open": true, "goto": true, "back": true,
	"snapshot": true, "text": true, "query": true, "click": true, "type": true,
	"press": true, "scroll": true, "wait": true, "dialog": true,
	"bookmarks": true, "profiles": true, "session": true,
	"teams": true, "slack": true, "mail": true, "powerbi": true,
}

// subCommands limits the second word of the commands that have one. A command not
// listed here takes no subcommand check. Mail changes (markread, markunread,
// flag, unflag, mkfolder, move) and Power BI refresh are deliberately absent.
var subCommands = map[string][]string{
	"teams":     {"open", "chats", "read", "search", "find"},
	"slack":     {"open", "channels", "read", "search", "find"},
	"mail":      {"open", "folders", "list", "read", "search"},
	"powerbi":   {"bookmarks", "open", "pages", "read", "slicers", "slicer", "drill", "fields", "model", "measures", "measure", "lineage", "cache"},
	"bookmarks": {"open"},
}

// blockedLong and blockedShort are flags that make a change without a preview,
// run code, pick another endpoint or profile folder, or bypass the hub.
var blockedLong = map[string]bool{
	"yes": true, "allow-eval": true, "file": true, "no-session": true,
	"endpoint": true, "user-data-dir": true, "force-restart": true,
}

const blockedShort = "yEFOed"

// Check validates the arguments of one edgeai command with eval off.
func Check(args []string) error { return CheckEval(args, false) }

// CheckEval validates the arguments of one edgeai command. The command must come
// first and be allowlisted. With allowEval the `eval` command (JavaScript in the
// page) is also allowed; `--file` stays blocked, so a script is always the
// expression given in the arguments.
func CheckEval(args []string, allowEval bool) error {
	if len(args) == 0 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("edge: the command must come first")
	}
	if !topCommands[args[0]] && !(allowEval && args[0] == "eval") {
		return fmt.Errorf("edge command %q is not available remotely", args[0])
	}
	if subs, ok := subCommands[args[0]]; ok && len(args) > 1 && !strings.HasPrefix(args[1], "-") {
		allowed := false
		for _, s := range subs {
			if s == args[1] {
				allowed = true
			}
		}
		// powerbi cache clear and refresh actions are not allowed; "bookmarks"
		// takes a search word, so only "open" is checked loosely there.
		if !allowed && args[0] != "bookmarks" {
			return fmt.Errorf("edge %s %s is not available remotely", args[0], args[1])
		}
	}
	if args[0] == "powerbi" && len(args) > 2 && args[1] == "cache" && args[2] == "clear" {
		return fmt.Errorf("edge powerbi cache clear is not available remotely")
	}
	for _, a := range args[1:] {
		if !strings.HasPrefix(a, "-") || len(a) < 2 {
			continue
		}
		if a[1] >= '0' && a[1] <= '9' {
			continue // a negative number, not a flag
		}
		if strings.HasPrefix(a, "--") {
			name := strings.TrimPrefix(a, "--")
			if i := strings.IndexByte(name, '='); i >= 0 {
				name = name[:i]
			}
			if blockedLong[name] {
				return fmt.Errorf("edge flag --%s is not available remotely", name)
			}
			continue
		}
		letters := a[1:]
		if i := strings.IndexByte(letters, '='); i >= 0 {
			letters = letters[:i]
		}
		if strings.ContainsAny(letters, blockedShort) {
			return fmt.Errorf("edge flag %s is not available remotely", a)
		}
	}
	return nil
}
