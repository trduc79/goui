// Package applink links the native desktop variant and the web variant (Edge
// through edgeai) of the same application. For every logical app it records
// which backend supports which capability and in which input mode, so callers
// can fall back from one variant to the other or pick the one that can run in
// the background.
//
// The two variants are linked only by the same app name and the same
// capability string: "slack read" and "edgeai slack read" are the same purpose.
// Anything app-specific stays a separate capability.
package applink

import (
	"fmt"
	"sort"
	"strings"

	"goui/internal/inputmode"
)

// Backend is one way to reach an app.
type Backend string

const (
	// Native is the desktop application driven through UI Automation and
	// posted Win32 input.
	Native Backend = "native"
	// Web is the web version in Microsoft Edge, driven through edgeai
	// (Chrome DevTools Protocol).
	Web Backend = "web"
)

// backendOrder gives a deterministic tie-break (native first).
var backendOrder = []Backend{Native, Web}

// Valid reports whether b is a known backend.
func (b Backend) Valid() bool { return b == Native || b == Web }

// Capabilities shared by the variants of an app. They are plain strings so an
// app can add its own; these constants keep the common names spelled once.
const (
	CapStatus     = "status"
	CapList       = "list"
	CapOpen       = "open"
	CapRead       = "read"
	CapSearch     = "search"
	CapThreads    = "threads"
	CapSnapshot   = "snapshot"
	CapAct        = "act"
	CapSend       = "send"
	CapWrite      = "write"
	CapConnect    = "connect"
	CapModel      = "model"
	CapBreakLease = "break-lease"
)

// App is one logical application and the variants it has.
type App struct {
	// Name is the logical name used by both variants, e.g. "slack".
	Name string `json:"name"`
	// Aliases are other accepted names, e.g. "mail" for "outlook".
	Aliases []string `json:"aliases,omitempty"`
	// Native describes the desktop variant ("" when there is none).
	Native string `json:"native,omitempty"`
	// Web describes the Edge/edgeai variant ("" when there is none).
	Web string `json:"web,omitempty"`
}

// Support says that one backend implements one capability of one app.
type Support struct {
	App        string         `json:"app"`
	Backend    Backend        `json:"backend"`
	Capability string         `json:"capability"`
	Mode       inputmode.Mode `json:"mode"`
	// Mutating marks a capability whose retry on another backend could repeat
	// a side effect (send, write, break a lease).
	Mutating bool   `json:"mutating,omitempty"`
	Notes    string `json:"notes,omitempty"`
}

// Registry is a validated app link table.
type Registry struct {
	apps     []App
	supports []Support
}

// Matrix is the flat, JSON-friendly form of a registry (or a filtered part).
type Matrix struct {
	Apps     []App     `json:"apps"`
	Supports []Support `json:"supports"`
}

func sup(app string, backend Backend, capability string, mode inputmode.Mode, notes string) Support {
	return Support{App: app, Backend: backend, Capability: capability, Mode: mode, Notes: notes}
}

func mutating(app string, backend Backend, capability string, mode inputmode.Mode, notes string) Support {
	return Support{App: app, Backend: backend, Capability: capability, Mode: mode, Mutating: true, Notes: notes}
}

// defaultApps is the link table: one entry per logical app, with the variants
// that exist. An empty variant field means that variant is not available.
var defaultApps = []App{
	{Name: "slack", Native: "Slack Desktop (slack.exe)", Web: "Slack on the web (edgeai slack)"},
	{Name: "teams", Native: "Microsoft Teams desktop (WebView2)", Web: "Teams on the web (edgeai teams)"},
	{Name: "outlook", Aliases: []string{"mail"}, Web: "Outlook on the web (edgeai mail)"},
	{Name: "powerbi", Web: "Power BI in Microsoft Edge (edgeai powerbi)"},
	{Name: "excel", Aliases: []string{"xlsx"}, Native: "Microsoft Excel desktop (excel.exe)", Web: "Excel on the web (edgeai)"},
	{Name: "word", Aliases: []string{"docx"}, Native: "Microsoft Word desktop (winword.exe)", Web: "Word on the web (edgeai)"},
	{Name: "onenote", Native: "OneNote desktop"},
	{Name: "storageexplorer", Aliases: []string{"ase"}, Native: "Azure Storage Explorer"},
}

// defaultSupports is what each variant can do. Modes follow
// docs/input-modes.md; keep the two in step when a command changes.
var defaultSupports = []Support{
	// Slack.
	sup("slack", Native, CapStatus, inputmode.Background, "UIA read of the Slack view"),
	sup("slack", Native, CapList, inputmode.Brief, "sidebar channels through UIA; Slack activates briefly"),
	sup("slack", Native, CapOpen, inputmode.Brief, "UIA Invoke on a sidebar row"),
	sup("slack", Native, CapRead, inputmode.Brief, "UIA read of the open channel"),
	sup("slack", Native, CapSearch, inputmode.Brief, "UIA SetValue/Invoke in the search UI"),
	sup("slack", Native, CapThreads, inputmode.Background, "Threads view read"),
	sup("slack", Native, CapSnapshot, inputmode.Background, "raw UIA tree (appsnap)"),
	mutating("slack", Native, CapAct, inputmode.Brief, "UIA patterns; posted Win32 input where possible"),
	sup("slack", Web, CapList, inputmode.Background, "edgeai slack channels"),
	sup("slack", Web, CapOpen, inputmode.Brief, "edgeai slack open brings the tab forward"),
	sup("slack", Web, CapRead, inputmode.Background, "edgeai slack read over CDP"),
	sup("slack", Web, CapSearch, inputmode.Background, "edgeai slack search/find over CDP"),
	mutating("slack", Web, CapAct, inputmode.Background, "edgeai click/type/press/scroll over CDP"),
	mutating("slack", Web, CapSend, inputmode.Background, "click/type in the composer over CDP; the caller must confirm"),

	// Teams.
	sup("teams", Native, CapStatus, inputmode.Background, "UIA read of the Teams view"),
	sup("teams", Native, CapList, inputmode.Background, "left-rail chats, teams and channels read"),
	sup("teams", Native, CapOpen, inputmode.Brief, "UIA selection activates Teams for about 0.4 s; the previous window and conversation are put back"),
	sup("teams", Native, CapRead, inputmode.Background, "UIA read of the open conversation"),
	sup("teams", Native, CapSearch, inputmode.Background, "posted click/characters/Enter by default (auto mode)"),
	sup("teams", Native, CapSnapshot, inputmode.Background, "raw UIA tree (appsnap)"),
	mutating("teams", Native, CapAct, inputmode.Brief, "UIA patterns; posted input to the web view"),
	sup("teams", Web, CapList, inputmode.Background, "edgeai teams chats"),
	sup("teams", Web, CapOpen, inputmode.Brief, "edgeai teams open brings the tab forward"),
	sup("teams", Web, CapRead, inputmode.Background, "edgeai teams read over CDP"),
	sup("teams", Web, CapSearch, inputmode.Background, "edgeai teams search/find over CDP"),
	mutating("teams", Web, CapAct, inputmode.Background, "edgeai click/type/press/scroll over CDP"),
	mutating("teams", Web, CapSend, inputmode.Background, "click/type in the compose box over CDP; the caller must confirm"),

	// Outlook (web only in this repository; the edge plugin calls it "mail").
	sup("outlook", Web, CapList, inputmode.Background, "edgeai mail folders/list"),
	sup("outlook", Web, CapOpen, inputmode.Brief, "edgeai mail open brings the tab forward"),
	sup("outlook", Web, CapRead, inputmode.Background, "edgeai mail read over CDP"),
	sup("outlook", Web, CapSearch, inputmode.Background, "edgeai mail search over CDP"),
	mutating("outlook", Web, CapAct, inputmode.Background, "edgeai click/type/press/scroll over CDP"),
	mutating("outlook", Web, CapSend, inputmode.Background, "click/type in the compose window over CDP; the caller must confirm"),

	// Power BI (web only).
	sup("powerbi", Web, CapOpen, inputmode.Brief, "edgeai powerbi open brings the tab forward"),
	sup("powerbi", Web, CapRead, inputmode.Background, "edgeai powerbi pages/read over CDP"),
	sup("powerbi", Web, CapModel, inputmode.Background, "edgeai powerbi model/measures/lineage"),
	mutating("powerbi", Web, CapAct, inputmode.Background, "edgeai click/type/press/scroll over CDP"),

	// Excel: the desktop app through UIA, the web app through Edge.
	sup("excel", Native, CapStatus, inputmode.Background, "UIA read of workbook, sheets, selection and formula bar"),
	sup("excel", Native, CapList, inputmode.Background, "worksheet tabs through UIA"),
	sup("excel", Native, CapOpen, inputmode.Brief, "UIA SelectionItem on a sheet tab; the window may activate briefly"),
	sup("excel", Native, CapRead, inputmode.Background, "grid cells and formula bar through UIA"),
	sup("excel", Native, CapSnapshot, inputmode.Background, "raw UIA tree (appsnap)"),
	sup("excel", Native, CapAct, inputmode.Brief, "UIA SelectionItem on a cell; the window may activate briefly"),
	sup("excel", Web, CapOpen, inputmode.Brief, "edge open brings the Excel tab forward"),
	sup("excel", Web, CapRead, inputmode.Background, "edgeai text/snapshot over CDP"),
	sup("excel", Web, CapAct, inputmode.Background, "edgeai click/type/press/scroll over CDP"),
	mutating("excel", Web, CapWrite, inputmode.Background, "typing into a cell over CDP; the caller must confirm"),

	// Word: the desktop app through UIA, the web app through Edge.
	sup("word", Native, CapStatus, inputmode.Background, "UIA read of the document name and status bar word count"),
	sup("word", Native, CapRead, inputmode.Background, "document text through the UIA TextPattern"),
	sup("word", Native, CapSnapshot, inputmode.Background, "raw UIA tree (appsnap)"),
	sup("word", Web, CapOpen, inputmode.Brief, "edge open brings the Word tab forward"),
	sup("word", Web, CapRead, inputmode.Background, "edgeai text/snapshot over CDP"),
	sup("word", Web, CapAct, inputmode.Background, "edgeai click/type/press/scroll over CDP"),
	mutating("word", Web, CapWrite, inputmode.Background, "typing into the document over CDP; the caller must confirm"),

	// OneNote (native only).
	sup("onenote", Native, CapStatus, inputmode.Background, "UIA read"),
	sup("onenote", Native, CapOpen, inputmode.Background, "UIA selection"),
	sup("onenote", Native, CapRead, inputmode.Background, "UIA read"),
	mutating("onenote", Native, CapWrite, inputmode.Background, "SetValue into the page; needs a [W] tab and caller confirmation"),
	mutating("onenote", Native, CapAct, inputmode.Brief, "UIA patterns; posted input where possible"),

	// Azure Storage Explorer (native only).
	sup("storageexplorer", Native, CapStatus, inputmode.Background, "UIA read"),
	sup("storageexplorer", Native, CapList, inputmode.Background, "resource tree and blob grid"),
	sup("storageexplorer", Native, CapOpen, inputmode.Background, "open-container reuses or opens a tab"),
	mutating("storageexplorer", Native, CapAct, inputmode.Background, "navigate/filter/sort through posted input"),
	mutating("storageexplorer", Native, CapBreakLease, inputmode.Background, "needs confirm=true after the user agrees"),
}

// Default returns the built-in link table. It panics only if the static data
// is inconsistent, which a test catches first.
func Default() *Registry {
	r, err := New(defaultApps, defaultSupports)
	if err != nil {
		panic("applink: invalid default registry: " + err.Error())
	}
	return r
}

// New validates apps and supports and returns a registry.
func New(apps []App, supports []Support) (*Registry, error) {
	r := &Registry{
		apps:     append([]App(nil), apps...),
		supports: append([]Support(nil), supports...),
	}
	if err := r.validate(); err != nil {
		return nil, err
	}
	// Store canonical names so lookups and the matrix agree even when the
	// input table used an alias.
	for i := range r.supports {
		if a, ok := r.App(r.supports[i].App); ok {
			r.supports[i].App = a.Name
		}
		r.supports[i].Capability = normalizeName(r.supports[i].Capability)
	}
	return r, nil
}

func normalizeName(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func (r *Registry) validate() error {
	names := map[string]string{} // name or alias -> canonical app
	declared := map[string]App{}
	for _, a := range r.apps {
		name := normalizeName(a.Name)
		if name == "" {
			return fmt.Errorf("app with an empty name")
		}
		if a.Native == "" && a.Web == "" {
			return fmt.Errorf("app %q has neither a native nor a web variant", name)
		}
		for _, n := range append([]string{name}, a.Aliases...) {
			n = normalizeName(n)
			if n == "" {
				return fmt.Errorf("app %q has an empty alias", name)
			}
			if prev, ok := names[n]; ok {
				return fmt.Errorf("app name or alias %q is used by both %q and %q", n, prev, name)
			}
			names[n] = name
		}
		declared[name] = a
	}

	seen := map[string]bool{}
	hasSupport := map[string]bool{}
	for _, s := range r.supports {
		app := normalizeName(s.App)
		canonical, ok := names[app]
		if !ok {
			return fmt.Errorf("support entry for unknown app %q", s.App)
		}
		if !s.Backend.Valid() {
			return fmt.Errorf("%s %s: unknown backend %q (native, web)", canonical, s.Capability, s.Backend)
		}
		capability := normalizeName(s.Capability)
		if capability == "" {
			return fmt.Errorf("%s %s: capability is empty", canonical, s.Backend)
		}
		if !validMode(s.Mode) {
			return fmt.Errorf("%s %s %s: unknown mode %q (background, brief, foreground)", canonical, s.Backend, capability, s.Mode)
		}
		a := declared[canonical]
		if s.Backend == Native && a.Native == "" {
			return fmt.Errorf("%s %s %s: no native variant is declared", canonical, s.Backend, capability)
		}
		if s.Backend == Web && a.Web == "" {
			return fmt.Errorf("%s %s %s: no web variant is declared", canonical, s.Backend, capability)
		}
		key := canonical + "\x00" + string(s.Backend) + "\x00" + capability
		if seen[key] {
			return fmt.Errorf("duplicate support entry: %s %s %s", canonical, s.Backend, capability)
		}
		seen[key] = true
		hasSupport[canonical] = true
	}
	for _, a := range r.apps {
		name := normalizeName(a.Name)
		if !hasSupport[name] {
			return fmt.Errorf("app %q has no capability entries", name)
		}
	}
	return nil
}

func validMode(m inputmode.Mode) bool {
	switch m {
	case inputmode.Background, inputmode.Brief, inputmode.Foreground:
		return true
	}
	return false
}

// Apps returns the apps sorted by name.
func (r *Registry) Apps() []App {
	out := append([]App(nil), r.apps...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// App resolves a name or alias (case-insensitive).
func (r *Registry) App(name string) (App, bool) {
	n := normalizeName(name)
	for _, a := range r.apps {
		if normalizeName(a.Name) == n {
			return a, true
		}
		for _, alias := range a.Aliases {
			if normalizeName(alias) == n {
				return a, true
			}
		}
	}
	return App{}, false
}

// Supports returns the support entries of an app (resolved through its
// aliases), ordered by backend then capability.
func (r *Registry) Supports(app string) []Support {
	a, ok := r.App(app)
	if !ok {
		return nil
	}
	var out []Support
	for _, s := range r.supports {
		if normalizeName(s.App) == normalizeName(a.Name) {
			out = append(out, s)
		}
	}
	sortSupports(out)
	return out
}

// Support looks up one capability of one backend of an app.
func (r *Registry) Support(app string, backend Backend, capability string) (Support, bool) {
	capability = normalizeName(capability)
	for _, s := range r.Supports(app) {
		if s.Backend == backend && normalizeName(s.Capability) == capability {
			return s, true
		}
	}
	return Support{}, false
}

// Entries returns every support entry, ordered by app, backend, capability.
func (r *Registry) Entries() []Support {
	out := append([]Support(nil), r.supports...)
	sortSupports(out)
	return out
}

func sortSupports(s []Support) {
	sort.SliceStable(s, func(i, j int) bool {
		if s[i].App != s[j].App {
			return s[i].App < s[j].App
		}
		if s[i].Backend != s[j].Backend {
			return backendRank(s[i].Backend) < backendRank(s[j].Backend)
		}
		return s[i].Capability < s[j].Capability
	})
}

func backendRank(b Backend) int {
	for i, x := range backendOrder {
		if x == b {
			return i
		}
	}
	return len(backendOrder)
}

// Matrix returns the whole registry as a flat structure.
func (r *Registry) Matrix() Matrix {
	return Matrix{Apps: r.Apps(), Supports: r.Entries()}
}

// Filter narrows a matrix to one app (name or alias).
func (m Matrix) Filter(app string) (Matrix, error) {
	n := normalizeName(app)
	var found *App
	for i := range m.Apps {
		a := m.Apps[i]
		match := normalizeName(a.Name) == n
		for _, alias := range a.Aliases {
			if normalizeName(alias) == n {
				match = true
			}
		}
		if match {
			found = &m.Apps[i]
			break
		}
	}
	if found == nil {
		var names []string
		for _, a := range m.Apps {
			names = append(names, a.Name)
		}
		return Matrix{}, fmt.Errorf("unknown app %q (apps: %s)", app, strings.Join(names, ", "))
	}
	out := Matrix{Apps: []App{*found}}
	for _, s := range m.Supports {
		if normalizeName(s.App) == normalizeName(found.Name) {
			out.Supports = append(out.Supports, s)
		}
	}
	return out, nil
}

// Text renders the matrix as a plain outline for the terminal.
func (m Matrix) Text() string {
	var b strings.Builder
	for _, a := range m.Apps {
		fmt.Fprintf(&b, "%s\n", a.Name)
		if a.Native != "" {
			fmt.Fprintf(&b, "  native  %s\n", a.Native)
		}
		if a.Web != "" {
			fmt.Fprintf(&b, "  web     %s\n", a.Web)
		}
		for _, s := range m.Supports {
			if normalizeName(s.App) != normalizeName(a.Name) {
				continue
			}
			flag := ""
			if s.Mutating {
				flag = " (mutating)"
			}
			line := fmt.Sprintf("  %-6s  %-14s %-11s%s", s.Backend, s.Capability, s.Mode, flag)
			b.WriteString(strings.TrimRight(line, " "))
			b.WriteString("\n")
			if s.Notes != "" {
				fmt.Fprintf(&b, "          %s\n", s.Notes)
			}
		}
	}
	return b.String()
}

// Markdown renders the matrix as a Markdown table.
func (m Matrix) Markdown() string {
	var b strings.Builder
	b.WriteString("| App | Backend | Variant | Capability | Mode | Mutating | Notes |\n|---|---|---|---|---|---|---|\n")
	variants := map[string]map[Backend]string{}
	for _, a := range m.Apps {
		variants[normalizeName(a.Name)] = map[Backend]string{Native: a.Native, Web: a.Web}
	}
	for _, s := range m.Supports {
		mut := ""
		if s.Mutating {
			mut = "yes"
		}
		variant := variants[normalizeName(s.App)][s.Backend]
		fmt.Fprintf(&b, "| %s | %s | %s | %s | **%s** | %s | %s |\n",
			s.App, s.Backend, escapeCell(variant), s.Capability, s.Mode, mut, escapeCell(s.Notes))
	}
	return b.String()
}

func escapeCell(s string) string { return strings.ReplaceAll(s, "|", "/") }
