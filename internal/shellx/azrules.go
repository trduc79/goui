package shellx

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"goui/internal/shellreq"
)

// The helper runs only the Azure CLI commands listed here, and only for reading.
// The host checks the same list first so a refusal costs no link time, but the
// helper never trusts that: it checks again.
//
// A command is its leading words ("datafactory pipeline-run show"); everything
// after the first flag is arguments. The list is positive (anything not named is
// refused) and there is a deny list on top of it, for words that mean secrets or
// write access even if a future edit of the list names them by mistake.

// azAllow maps a command group (the words before the verb) to its read-only verbs.
var azAllow = map[string]string{
	"":                                "version",
	"account":                         "show list",
	"group":                           "list show",
	"resource":                        "list show",
	"datafactory":                     "list show",
	"datafactory pipeline":            "list show",
	"datafactory pipeline-run":        "show query-by-factory",
	"datafactory activity-run":        "query-by-pipeline-run",
	"datafactory trigger":             "list show query-by-factory",
	"datafactory trigger-run":         "query-by-factory",
	"datafactory dataset":             "list show",
	"datafactory linked-service":      "list show",
	"datafactory integration-runtime": "list show get-status get-monitoring-data",
	"datafactory data-flow":           "list show",
	"monitor activity-log":            "list",
	"sql server":                      "list show",
	"sql db":                          "list show",
	"storage account":                 "list show",
	"storage blob":                    "show list",
	"storage blob lease":              "break",
}

// azDenyGroups are never allowed, whatever else is listed.
var azDenyGroups = map[string]bool{
	"rest": true, "login": true, "logout": true, "configure": true, "extension": true,
	"upgrade": true, "keyvault": true, "ad": true, "role": true, "ssh": true, "cloud": true,
	"config": true, "feedback": true, "interactive": true, "init": true, "cache": true,
}

// azDenyWords refuse a command word or flag name that contains the word between
// hyphens: get-access-token, list-keys, regenerate-key, --secret-name...
var azDenyWords = []string{
	"key", "keys", "secret", "secrets", "token", "tokens", "credential", "credentials",
	"password", "passwords", "sas", "connection-string", "regenerate", "certificate",
}

var azWriteVerbs = map[string]bool{
	"create": true, "update": true, "delete": true, "start": true, "stop": true, "cancel": true,
	"create-run": true, "rerun": true, "set": true, "add": true, "remove": true, "import": true,
	"export": true, "deploy": true, "restart": true, "upgrade": true, "move": true, "tag": true,
	"lock": true, "assign": true, "invoke": true, "run": true,
}

// azBannedFlags are refused: the helper owns the output format, and the others
// can print request details or act without asking.
var azBannedFlags = map[string]bool{
	"-o": true, "--output": true, "--debug": true, "--verbose": true, "--help": true, "-h": true,
	"--only-show-errors": true, "--yes": true, "-y": true, "--no-wait": true,
}

// azFlagExceptions are flags whose name contains a denied word but which carry no
// secret: a paging cursor of a list call.
var azFlagExceptions = map[string]bool{"--continuation-token": true}

var flagRe = regexp.MustCompile(`^--?[A-Za-z][A-Za-z0-9-]*$`)

// AzAllowList returns the allowed commands, one per line, for `goui remote az -list`.
func AzAllowList() []string {
	var out []string
	for group, verbs := range azAllow {
		for _, v := range strings.Fields(verbs) {
			out = append(out, strings.TrimSpace("az "+group+" "+v))
		}
	}
	sort.Strings(out)
	return out
}

// azPath returns the leading command words of an az argument list.
func azPath(tokens []string) []string {
	n := 0
	for n < len(tokens) && !strings.HasPrefix(tokens[n], "-") {
		n++
	}
	return tokens[:n]
}

func deniedWord(w string) string {
	padded := "-" + strings.ToLower(w) + "-"
	for _, d := range azDenyWords {
		if strings.Contains(padded, "-"+d+"-") {
			return d
		}
	}
	return ""
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// CheckAz reports why an az argument list (the words after "az") may not run, or
// nil. It is pure: no context values are resolved yet, so "@rg" is just a word.
func CheckAz(tokens []string) error {
	if len(tokens) == 0 {
		return fmt.Errorf("az: no command given")
	}
	if len(tokens) > shellreq.MaxTokens {
		return fmt.Errorf("az: more than %d arguments", shellreq.MaxTokens)
	}
	path := azPath(tokens)
	if len(path) == 0 {
		return fmt.Errorf("az: the command comes first (for example: datafactory pipeline list)")
	}
	if len(path) > 4 {
		return fmt.Errorf("az: %q is not a command on the allowlist", strings.Join(path, " "))
	}
	if azDenyGroups[path[0]] {
		return fmt.Errorf("az %s is never allowed through the helper", path[0])
	}
	for _, w := range path {
		if d := deniedWord(w); d != "" {
			return fmt.Errorf("az %s: %q commands are never allowed (secrets, keys and tokens stay on the remote)", strings.Join(path, " "), d)
		}
	}
	group, verb := strings.Join(path[:len(path)-1], " "), path[len(path)-1]
	allowed := false
	for _, v := range strings.Fields(azAllow[group]) {
		if v == verb {
			allowed = true
		}
	}
	if !allowed {
		if azWriteVerbs[verb] {
			return fmt.Errorf("az %s: write commands are not allowed (the helper only reads)", strings.Join(path, " "))
		}
		return fmt.Errorf("az %s is not on the allowlist (goui remote az -list shows what is)", strings.Join(path, " "))
	}
	for i := len(path); i < len(tokens); i++ {
		tok := tokens[i]
		if hasControl(tok) {
			return fmt.Errorf("az: argument %d has a control character", i+1)
		}
		if len(tok) > shellreq.MaxValue {
			return fmt.Errorf("az: argument %d is longer than %d bytes", i+1, shellreq.MaxValue)
		}
		name, val, hasVal := strings.Cut(tok, "=")
		if flagRe.MatchString(name) {
			if azBannedFlags[name] {
				return fmt.Errorf("az: flag %s is not allowed", name)
			}
			if d := deniedWord(strings.TrimLeft(name, "-")); d != "" && !azFlagExceptions[name] {
				return fmt.Errorf("az: flag %s is not allowed (%q)", name, d)
			}
			if name == "--query" && hasVal && len(val) > shellreq.MaxQuery {
				return fmt.Errorf("az: --query is longer than %d bytes", shellreq.MaxQuery)
			}
			continue
		}
		if i > 0 && tokens[i-1] == "--query" && len(tok) > shellreq.MaxQuery {
			return fmt.Errorf("az: --query is longer than %d bytes", shellreq.MaxQuery)
		}
	}
	return nil
}

// checkAzResolved is the check after context values and ids are substituted: the
// values must still be plain (a context value cannot smuggle in a control
// character, an "@file" argument, or a flag).
func checkAzResolved(orig, resolved []string) error {
	for i, tok := range resolved {
		if hasControl(tok) {
			return fmt.Errorf("az: argument %d has a control character", i+1)
		}
		if tok != orig[i] && flagRe.MatchString(strings.SplitN(tok, "=", 2)[0]) && !flagRe.MatchString(strings.SplitN(orig[i], "=", 2)[0]) {
			return fmt.Errorf("az: a context value cannot be a flag (argument %d)", i+1)
		}
		if strings.HasPrefix(tok, "@") && !(i > 0 && resolved[i-1] == "--query") && !strings.HasPrefix(tok, "--query=") {
			return fmt.Errorf("az: argument %d starts with @", i+1)
		}
	}
	return nil
}
