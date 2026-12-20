//go:build windows

package main

import (
	"fmt"
	"sort"
	"strings"

	"goui/internal/plugin"
)

// cmdPlugins lists the plugins the helper can run: where each manifest came from,
// which commands it allows, which capabilities are opt-in, and (with -check)
// whether the program and its hub can be found on this machine.
func cmdPlugins(args []string) error {
	fs := newFlagSet("plugins")
	asJSON := fs.Bool("json", false, "print the manifests as JSON")
	name := fs.String("name", "", "only this plugin")
	check := fs.Bool("check", false, "also look for each program and hub on this machine")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	reg, problems := plugin.Load(plugin.DefaultDirs()...)
	for _, p := range problems {
		fmt.Printf("problem: %s\n", p)
	}
	names := reg.Names()
	if *name != "" {
		if _, err := reg.Get(*name); err != nil {
			return err
		}
		names = []string{*name}
	}
	if *asJSON {
		out := map[string]*plugin.Manifest{}
		for _, n := range names {
			out[n], _ = reg.Get(n)
		}
		return printJSON(out)
	}
	for _, n := range names {
		m, _ := reg.Get(n)
		fmt.Printf("%s  (%s)\n  %s\n", m.Name, reg.Sources[n], m.Description)
		var cmds []string
		for _, c := range m.Commands {
			s := c.Name
			if len(c.Subs) > 0 && !c.Positional {
				s += " {" + strings.Join(c.Subs, "|") + "}"
			}
			cmds = append(cmds, s)
		}
		fmt.Printf("  commands: %s\n", strings.Join(cmds, ", "))
		var caps []string
		for c := range m.Capabilities {
			caps = append(caps, c)
		}
		sort.Strings(caps)
		for _, c := range caps {
			cp := m.Capabilities[c]
			fmt.Printf("  opt-in %s:%s  %s\n", m.Name, c, cp.Description)
			if cp.Risk != "" {
				fmt.Printf("      risk: %s\n", cp.Risk)
			}
		}
		if *check {
			exe, err := m.FindExe("")
			if err != nil {
				fmt.Printf("  program: not found here (%v)\n", err)
			} else {
				fmt.Printf("  program: %s\n", exe)
				if m.Hub != nil {
					if port, ok := m.Alive(); ok {
						fmt.Printf("  hub: running on port %d\n", port)
					} else {
						fmt.Printf("  hub: not running (the helper starts it with: %s %s)\n", exe, strings.Join(m.Hub.Start, " "))
					}
				}
			}
		}
		fmt.Println()
	}
	return nil
}
