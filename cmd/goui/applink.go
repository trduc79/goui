//go:build windows

package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"goui/internal/applink"
)

// cmdAppLink prints the native/web link table or plans one capability.
func cmdAppLink(args []string) error { return runAppLink(args, os.Stdout) }

func runAppLink(args []string, w io.Writer) error {
	fs := newFlagSet("applink")
	app := fs.String("app", "", "only this app (slack, teams, outlook, powerbi, ...)")
	capability := fs.String("capability", "", "plan this capability (read, open, search, act, send, ...)")
	maxMode := fs.String("mode", "", "maximum input mode allowed: background, brief or foreground")
	prefer := fs.String("prefer", "", "preferred backend: native or web")
	fallback := fs.Bool("fallback", false, "keep the other backend as a fallback")
	unavailable := fs.String("unavailable", "", "comma-separated backends that cannot be reached now (native,web)")
	asJSON := fs.Bool("json", false, "print JSON")
	asMarkdown := fs.Bool("markdown", false, "print the link table as Markdown (no -capability)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if *asJSON && *asMarkdown {
		return fmt.Errorf("choose -json or -markdown, not both")
	}

	reg := applink.Default()
	if *capability == "" {
		if *maxMode != "" || *prefer != "" || *fallback || *unavailable != "" {
			return fmt.Errorf("-mode, -prefer, -fallback and -unavailable need -capability")
		}
		m := reg.Matrix()
		if *app != "" {
			var err error
			if m, err = m.Filter(*app); err != nil {
				return err
			}
		}
		switch {
		case *asJSON:
			return printJSONTo(w, m)
		case *asMarkdown:
			fmt.Fprint(w, m.Markdown())
		default:
			fmt.Fprint(w, m.Text())
		}
		return nil
	}
	if *asMarkdown {
		return fmt.Errorf("-markdown describes the link table; use -json for a plan")
	}

	mode, err := applink.ParseMode(*maxMode)
	if err != nil {
		return err
	}
	pref, err := applink.ParseBackend(*prefer)
	if err != nil {
		return err
	}
	var off []applink.Backend
	for _, part := range strings.Split(*unavailable, ",") {
		if strings.TrimSpace(part) == "" {
			continue
		}
		b, err := applink.ParseBackend(part)
		if err != nil {
			return err
		}
		off = append(off, b)
	}
	plan, err := reg.Plan(applink.Request{
		App:           *app,
		Capability:    *capability,
		Prefer:        pref,
		MaxMode:       mode,
		AllowFallback: *fallback,
		Unavailable:   off,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSONTo(w, plan)
	}
	fmt.Fprint(w, plan.Text())
	return nil
}
