package plugin

import (
	"fmt"
	"sort"
	"strings"
)

func isFlag(t string) bool {
	return len(t) > 1 && t[0] == '-' && !(t[1] >= '0' && t[1] <= '9')
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Check says whether the helper may run args (the program's arguments, command
// first) given the enabled capabilities. Nothing the host sends is trusted: the
// command must come first, match a rule of the manifest or of an enabled
// capability, and pass the flag rules.
func (m *Manifest) Check(args []string, caps map[string]bool) error {
	if len(args) == 0 || args[0] == "" || isFlag(args[0]) {
		return fmt.Errorf("%s: the command must come first", m.Name)
	}
	rules := append([]Command(nil), m.Commands...)
	var names []string
	for c := range m.Capabilities {
		names = append(names, c)
	}
	sort.Strings(names)
	for _, c := range names {
		if caps[c] {
			rules = append(rules, m.Capabilities[c].Commands...)
		}
	}
	var first error
	for _, r := range rules {
		if r.Name != args[0] {
			continue
		}
		err := m.checkRule(r, args)
		if err == nil {
			return nil
		}
		if first == nil {
			first = err
		}
	}
	// Not allowed: say which opt-in would make it so.
	for _, c := range names {
		if caps[c] {
			continue
		}
		for _, r := range m.Capabilities[c].Commands {
			if r.Name == args[0] && m.checkRule(r, args) == nil {
				return fmt.Errorf("%s %s needs the %q capability (start the helper with -plugin-allow %s:%s)", m.Name, args[0], c, m.Name, c)
			}
		}
	}
	if first != nil {
		return first
	}
	return fmt.Errorf("%s command %q is not available remotely", m.Name, args[0])
}

func (m *Manifest) checkRule(r Command, args []string) error {
	second, third := "", ""
	if len(args) > 1 && !isFlag(args[1]) {
		second = args[1]
		if len(args) > 2 && !isFlag(args[2]) {
			third = args[2]
		}
	}
	if r.NeedsWord && second == "" {
		return fmt.Errorf("%s %s needs a name", m.Name, args[0])
	}
	if contains(r.Except, second) {
		return fmt.Errorf("%s %s %s is not available remotely", m.Name, args[0], second)
	}
	if r.RequireSub && !contains(r.Subs, second) {
		return fmt.Errorf("%s %s needs one of: %s", m.Name, args[0], strings.Join(r.Subs, ", "))
	}
	if len(r.Subs) > 0 && second != "" && !r.Positional && !contains(r.Subs, second) {
		return fmt.Errorf("%s %s %s is not available remotely", m.Name, args[0], second)
	}
	if second != "" && third != "" && contains(r.Deny, second+" "+third) {
		return fmt.Errorf("%s %s %s %s is not available remotely", m.Name, args[0], second, third)
	}
	if r.OnlyFlags != nil {
		for i := 1; i < len(args); i++ {
			a := args[i]
			if !isFlag(a) {
				continue
			}
			if !strings.HasPrefix(a, "--") {
				return fmt.Errorf("%s %s: flag %s is not available remotely", m.Name, args[0], a)
			}
			name, _, hasValue := strings.Cut(strings.TrimPrefix(a, "--"), "=")
			takes, ok := r.OnlyFlags[name]
			if !ok {
				return fmt.Errorf("%s %s: flag --%s is not available remotely", m.Name, args[0], name)
			}
			if takes && !hasValue {
				i++ // its value is the next word
			}
		}
		return nil
	}
	for _, a := range args[1:] {
		if !isFlag(a) {
			continue
		}
		if r.NoFlags {
			return fmt.Errorf("%s %s takes no flags here (got %s)", m.Name, args[0], a)
		}
		if strings.HasPrefix(a, "--") {
			name, _, _ := strings.Cut(strings.TrimPrefix(a, "--"), "=")
			if contains(m.BlockedFlags, name) {
				return fmt.Errorf("%s flag --%s is not available remotely", m.Name, name)
			}
			continue
		}
		letters, _, _ := strings.Cut(a[1:], "=")
		if m.BlockedShort != "" && strings.ContainsAny(letters, m.BlockedShort) {
			return fmt.Errorf("%s flag %s is not available remotely", m.Name, a)
		}
	}
	return nil
}
