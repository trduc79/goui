package applink

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"goui/internal/inputmode"
)

// Request asks which backend to use for one capability of one app.
type Request struct {
	App        string `json:"app"`
	Capability string `json:"capability"`
	// Prefer tries this backend first. It does not override MaxMode.
	Prefer Backend `json:"prefer,omitempty"`
	// MaxMode allows only entries at most this intrusive
	// (background < brief < foreground). Empty means no limit.
	MaxMode inputmode.Mode `json:"max_mode,omitempty"`
	// AllowFallback keeps every candidate instead of only one.
	AllowFallback bool `json:"allow_fallback,omitempty"`
	// FallbackOnError also retries on another backend after a mutating
	// capability failed. Off by default: a retry could repeat a side effect.
	FallbackOnError bool `json:"fallback_on_error,omitempty"`
	// Unavailable lists backends that cannot be reached right now (Edge not
	// running, no remote session, app not started).
	Unavailable []Backend `json:"unavailable,omitempty"`
}

// Candidate is one backend that can run the request.
type Candidate struct {
	Backend  Backend        `json:"backend"`
	Mode     inputmode.Mode `json:"mode"`
	Mutating bool           `json:"mutating,omitempty"`
	Notes    string         `json:"notes,omitempty"`
}

// Skip says why a backend was not a candidate.
type Skip struct {
	Backend Backend `json:"backend"`
	Reason  string  `json:"reason"`
}

// Plan is the ordered answer to a Request.
type Plan struct {
	App        string      `json:"app"`
	Capability string      `json:"capability"`
	Candidates []Candidate `json:"candidates"`
	Skipped    []Skip      `json:"skipped,omitempty"`
}

// modeRank orders modes from least to most intrusive.
func modeRank(m inputmode.Mode) int {
	switch m {
	case inputmode.Background:
		return 0
	case inputmode.Brief:
		return 1
	case inputmode.Foreground:
		return 2
	}
	return 3
}

// ParseMode reads a mode name ("" means no limit).
func ParseMode(s string) (inputmode.Mode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "":
		return "", nil
	case string(inputmode.Background):
		return inputmode.Background, nil
	case string(inputmode.Brief):
		return inputmode.Brief, nil
	case string(inputmode.Foreground):
		return inputmode.Foreground, nil
	}
	return "", fmt.Errorf("unknown mode %q (background, brief, foreground)", s)
}

// ParseBackend reads a backend name ("" means no preference).
func ParseBackend(s string) (Backend, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "":
		return "", nil
	case string(Native):
		return Native, nil
	case string(Web):
		return Web, nil
	}
	return "", fmt.Errorf("unknown backend %q (native, web)", s)
}

// Plan resolves the app, filters the support entries by availability and by
// MaxMode, orders them and decides whether to keep a fallback.
func (r *Registry) Plan(req Request) (Plan, error) {
	if normalizeName(req.App) == "" {
		return Plan{}, fmt.Errorf("app is required (e.g. slack, teams, outlook)")
	}
	app, ok := r.App(req.App)
	if !ok {
		var names []string
		for _, a := range r.Apps() {
			names = append(names, a.Name)
		}
		return Plan{}, fmt.Errorf("unknown app %q (apps: %s)", req.App, strings.Join(names, ", "))
	}
	capability := normalizeName(req.Capability)
	if capability == "" {
		return Plan{}, fmt.Errorf("capability is required (e.g. read, open, search, act)")
	}
	if req.Prefer != "" && !req.Prefer.Valid() {
		return Plan{}, fmt.Errorf("unknown backend %q (native, web)", req.Prefer)
	}
	if req.MaxMode != "" && !validMode(req.MaxMode) {
		return Plan{}, fmt.Errorf("unknown mode %q (background, brief, foreground)", req.MaxMode)
	}
	unavailable := map[Backend]bool{}
	for _, b := range req.Unavailable {
		if !b.Valid() {
			return Plan{}, fmt.Errorf("unknown backend %q (native, web)", b)
		}
		unavailable[b] = true
	}

	p := Plan{App: app.Name, Capability: capability}
	supported := map[Backend]bool{}
	for _, s := range r.Supports(app.Name) {
		if normalizeName(s.Capability) != capability {
			continue
		}
		supported[s.Backend] = true
		switch {
		case unavailable[s.Backend]:
			p.Skipped = append(p.Skipped, Skip{Backend: s.Backend, Reason: "unavailable"})
		case req.MaxMode != "" && modeRank(s.Mode) > modeRank(req.MaxMode):
			p.Skipped = append(p.Skipped, Skip{Backend: s.Backend, Reason: "needs " + string(s.Mode)})
		default:
			p.Candidates = append(p.Candidates, Candidate{
				Backend: s.Backend, Mode: s.Mode, Mutating: s.Mutating, Notes: s.Notes,
			})
		}
	}
	for _, b := range backendOrder {
		if supported[b] {
			continue
		}
		reason := "does not support " + capability
		switch {
		case b == Native && app.Native == "":
			reason = "no native variant"
		case b == Web && app.Web == "":
			reason = "no web variant"
		}
		p.Skipped = append(p.Skipped, Skip{Backend: b, Reason: reason})
	}
	if len(p.Candidates) == 0 {
		return p, fmt.Errorf("no backend for %s %s: %s", app.Name, capability, skipSummary(p.Skipped))
	}

	sort.SliceStable(p.Candidates, func(i, j int) bool {
		a, b := p.Candidates[i], p.Candidates[j]
		if req.Prefer != "" {
			if a.Backend == req.Prefer && b.Backend != req.Prefer {
				return true
			}
			if b.Backend == req.Prefer && a.Backend != req.Prefer {
				return false
			}
		}
		if modeRank(a.Mode) != modeRank(b.Mode) {
			return modeRank(a.Mode) < modeRank(b.Mode)
		}
		return backendRank(a.Backend) < backendRank(b.Backend)
	})

	if !req.AllowFallback {
		if req.Prefer != "" && p.Candidates[0].Backend != req.Prefer {
			// The preferred backend was supported but filtered out (mode or
			// availability): do not silently use the other one.
			return p, fmt.Errorf("preferred backend %s is not available for %s %s: %s",
				req.Prefer, app.Name, capability, skipSummary(p.Skipped))
		}
		p.Candidates = p.Candidates[:1]
	}
	return p, nil
}

// Text renders a plan as a plain outline for the terminal.
func (p Plan) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\n", p.App, p.Capability)
	for i, c := range p.Candidates {
		flag := ""
		if c.Mutating {
			flag = " (mutating)"
		}
		line := fmt.Sprintf("  %d. %-6s %-11s%s", i+1, c.Backend, c.Mode, flag)
		b.WriteString(strings.TrimRight(line, " "))
		b.WriteString("\n")
		if c.Notes != "" {
			fmt.Fprintf(&b, "     %s\n", c.Notes)
		}
	}
	for _, s := range p.Skipped {
		fmt.Fprintf(&b, "  skipped %-6s %s\n", s.Backend, s.Reason)
	}
	return b.String()
}

func skipSummary(skipped []Skip) string {
	var parts []string
	for _, s := range skipped {
		parts = append(parts, string(s.Backend)+" "+s.Reason)
	}
	if len(parts) == 0 {
		return "no variant supports it"
	}
	return strings.Join(parts, "; ")
}

// Executor runs one candidate. It may be nil for a backend that is not wired.
type Executor func(ctx context.Context, c Candidate) (any, error)

// Attempt records one backend the runner tried or skipped.
type Attempt struct {
	Backend Backend        `json:"backend"`
	Mode    inputmode.Mode `json:"mode,omitempty"`
	Error   string         `json:"error,omitempty"`
	Skipped string         `json:"skipped,omitempty"`
}

// RunResult reports what the runner did.
type RunResult struct {
	App        string         `json:"app"`
	Capability string         `json:"capability"`
	Backend    Backend        `json:"backend,omitempty"`
	Mode       inputmode.Mode `json:"mode,omitempty"`
	Value      any            `json:"value,omitempty"`
	Attempts   []Attempt      `json:"attempts,omitempty"`
}

// Run plans req and executes the candidates in order. It falls back after an
// error only for a non-mutating capability, unless FallbackOnError is set. A
// backend without an executor is skipped. A canceled context always stops.
// Fallback needs a second candidate, so set AllowFallback (or a preference
// that leaves several) when the runner should try the other backend.
func (r *Registry) Run(ctx context.Context, req Request, execs map[Backend]Executor) (RunResult, error) {
	plan, err := r.Plan(req)
	if err != nil {
		return RunResult{}, err
	}
	res := RunResult{App: plan.App, Capability: plan.Capability}
	var failures []string
	for _, c := range plan.Candidates {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		exec, ok := execs[c.Backend]
		if !ok || exec == nil {
			res.Attempts = append(res.Attempts, Attempt{Backend: c.Backend, Mode: c.Mode, Skipped: "no executor"})
			continue
		}
		value, err := exec(ctx, c)
		if err == nil {
			res.Backend, res.Mode, res.Value = c.Backend, c.Mode, value
			res.Attempts = append(res.Attempts, Attempt{Backend: c.Backend, Mode: c.Mode})
			return res, nil
		}
		res.Attempts = append(res.Attempts, Attempt{Backend: c.Backend, Mode: c.Mode, Error: err.Error()})
		failures = append(failures, fmt.Sprintf("%s: %v", c.Backend, err))
		if c.Mutating && !req.FallbackOnError {
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if len(failures) == 0 {
		return res, fmt.Errorf("no executor available for %s %s", plan.App, plan.Capability)
	}
	return res, fmt.Errorf("all backends failed for %s %s: %s", plan.App, plan.Capability, strings.Join(failures, "; "))
}
