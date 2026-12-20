package shellx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"goui/internal/shellreq"
)

// azTool is how to start the Azure CLI.
//
// The usual Windows install has az.cmd in <CLI2>\wbin, which starts
// <CLI2>\python.exe -IBm azure.cli. Going through az.cmd means going through
// cmd.exe, whose quoting breaks JMESPath queries (quotes, "|"), so the helper
// starts that Python itself with an argument list. Only an install without that
// layout falls back to cmd.exe, with a stricter set of allowed characters.
type azTool struct {
	exe    string
	pre    []string // arguments before the az ones: -IBm azure.cli
	viaCmd bool     // exe is a .cmd/.bat: start it through cmd.exe
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// locateAz finds the Azure CLI: the explicit path, else az.cmd / az on PATH.
func locateAz(explicit string) (azTool, error) {
	var cands []string
	if explicit != "" {
		if !isFile(explicit) {
			return azTool{}, fmt.Errorf("-az-exe %q is not a file", explicit)
		}
		cands = []string{explicit}
	} else {
		for _, n := range []string{"az.cmd", "az"} {
			if p, err := exec.LookPath(n); err == nil {
				cands = append(cands, p)
			}
		}
	}
	for _, p := range cands {
		if py := filepath.Join(filepath.Dir(p), "..", "python.exe"); isFile(py) {
			return azTool{exe: filepath.Clean(py), pre: []string{"-IBm", "azure.cli"}}, nil
		}
		ext := strings.ToLower(filepath.Ext(p))
		return azTool{exe: p, viaCmd: ext == ".cmd" || ext == ".bat"}, nil
	}
	return azTool{}, errors.New("the Azure CLI (az) was not found on PATH (install it, or start the helper with -az-exe <path to az.cmd>)")
}

var cmdUnsafeRe = regexp.MustCompile("[&|<>^%\"`!\\x00-\\x1f]")

// winQuote quotes one argument for a Windows command line (the rules of the C
// runtime): only arguments with white space or quotes are quoted.
func winQuote(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\n\v\"") {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	slashes := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\':
			slashes++
			continue
		case '"':
			b.WriteString(strings.Repeat(`\`, slashes*2+1))
		default:
			b.WriteString(strings.Repeat(`\`, slashes))
		}
		slashes = 0
		b.WriteByte(c)
	}
	b.WriteString(strings.Repeat(`\`, slashes*2))
	b.WriteByte('"')
	return b.String()
}

// spec builds the process to run for the given az arguments.
func (t azTool) spec(args []string) (procSpec, error) {
	s := procSpec{Env: azEnv(), Scrub: scrubEnv, MaxStderr: 8 << 10}
	if !t.viaCmd {
		s.Exe = t.exe
		s.Args = append(append([]string(nil), t.pre...), args...)
		return s, nil
	}
	if runtime.GOOS != "windows" {
		return procSpec{}, errors.New("a .cmd az install only runs on Windows")
	}
	for _, a := range args {
		if cmdUnsafeRe.MatchString(a) {
			return procSpec{}, fmt.Errorf("this az install starts through cmd.exe, which cannot carry the characters & | < > ^ %% \" ` ! in %q; use the standard install or -az-exe", shorten(a, 40))
		}
	}
	parts := []string{winQuote(t.exe)}
	for _, a := range args {
		parts = append(parts, winQuote(a))
	}
	comspec := os.Getenv("ComSpec")
	if comspec == "" {
		comspec = `C:\Windows\System32\cmd.exe`
	}
	s.Exe = comspec
	s.RawCmdLine = winQuote(comspec) + ` /d /s /c "` + strings.Join(parts, " ") + `"`
	return s, nil
}

// azEnv is added to the helper's environment for every az call: no telemetry, no
// colour, and no "install this extension?" question that nobody can answer.
func azEnv() []string {
	return []string{
		"AZURE_CORE_COLLECT_TELEMETRY=false",
		"AZURE_CORE_ONLY_SHOW_ERRORS=true",
		"AZURE_CORE_NO_COLOR=true",
		"AZURE_EXTENSION_USE_DYNAMIC_INSTALL=no",
		"PYTHONIOENCODING=utf-8",
	}
}

func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// azRunner starts az with the final argument list. Tests replace it.
type azRunner func(ctx context.Context, args []string) (procResult, error)

type azLocator struct {
	once sync.Once
	tool azTool
	err  error
}

func (s *Service) defaultAzRunner() azRunner {
	return func(ctx context.Context, args []string) (procResult, error) {
		s.azLoc.once.Do(func() { s.azLoc.tool, s.azLoc.err = locateAz(s.cfg.AzExe) })
		if s.azLoc.err != nil {
			return procResult{}, s.azLoc.err
		}
		spec, err := s.azLoc.tool.spec(args)
		if err != nil {
			return procResult{}, err
		}
		spec.MaxStdout = s.cfg.CaptureMax
		return runProc(ctx, spec)
	}
}

// Az runs one allowlisted, read-only az command and returns the reply document.
func (s *Service) Az(ctx context.Context, arg string) ([]byte, error) {
	t0 := time.Now()
	ent := auditEntry{Op: "az", Family: "az", ArgsSHA: argSHA(ctx, arg)}
	rep, err := s.az(ctx, arg, &ent, t0)
	ent.MS = time.Since(t0).Milliseconds()
	if err != nil {
		ent.Err = shorten(err.Error(), 200)
		s.audit.write(ent)
		return nil, err
	}
	s.audit.write(ent)
	return rep, nil
}

func (s *Service) az(ctx context.Context, arg string, ent *auditEntry, t0 time.Time) ([]byte, error) {
	if !s.cfg.Has("az") {
		return nil, errors.New("the az family is off: start the helper with -shell az")
	}
	var req shellreq.AzReq
	if err := strictDecode(arg, &req); err != nil {
		return nil, fmt.Errorf("az request: %w", err)
	}
	tokens := append([]string(nil), req.Args...)
	if req.Query != "" {
		if len(req.Query) > shellreq.MaxQuery {
			return nil, fmt.Errorf("az: the query is longer than %d bytes", shellreq.MaxQuery)
		}
		for _, t := range tokens {
			if t == "--query" || strings.HasPrefix(t, "--query=") {
				return nil, errors.New("az: give the query once (the query field or --query, not both)")
			}
		}
		tokens = append(tokens, "--query", req.Query)
	}
	if s.cfg.Audit == "full" {
		ent.Args = tokens
	}
	stdout, err := s.azRaw(ctx, tokens, ent)
	if err != nil {
		return nil, err
	}
	t, err := tableFromJSON(stdout)
	if err != nil {
		return nil, fmt.Errorf("az %s: %v", ent.Verb, err)
	}
	if req.To != "" {
		return s.exportTable(ctx, t, "az", ent.Verb, req.Opts, false, ent, t0)
	}
	cfg := s.shape(req.Opts, false)
	out, err := buildTableReply(t, cfg)
	if err != nil {
		return nil, err
	}
	out.MS = time.Since(t0).Milliseconds()
	ent.Rows, ent.Exit = out.N, 0
	s.ctx.save()
	b, err := marshalNoEscape(out)
	ent.Bytes = len(b)
	return b, err
}

func hasFlag(argv []string, flag string) bool {
	for _, a := range argv {
		if a == flag || strings.HasPrefix(a, flag+"=") {
			return true
		}
	}
	return false
}

// azTakesSubscription says whether --subscription is valid for the command.
func azTakesSubscription(argv []string) bool {
	p := strings.Join(azPath(argv), " ")
	return p != "version" && p != "account list"
}

var (
	azLoginRe = regexp.MustCompile(`(?i)az login|AADSTS|please run 'az login'|not logged in|interactive authentication is needed`)
	azExtRe   = regexp.MustCompile(`(?i)'datafactory' is misspelled or not recognized|extension.*datafactory`)
)

// azError turns a failed az run into a short, secret-free message.
func azError(verb string, res procResult) error {
	text := res.Stderr
	if strings.TrimSpace(text) == "" {
		text = string(res.Stdout)
	}
	switch {
	case azLoginRe.MatchString(text):
		return errors.New("az is not logged in on the remote (run az login there)")
	case azExtRe.MatchString(text):
		return errors.New("az does not know the datafactory commands: run `az extension add --name datafactory` on the remote")
	}
	return fmt.Errorf("az %s failed (exit %d): %s", verb, res.Exit, lastLines(text, 3))
}

// lastLines returns the last n non-empty lines, each cut to 200 characters, with
// anything that looks like a credential removed.
func lastLines(s string, n int) string {
	var keep []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r", ""), "\n") {
		l = strings.TrimSpace(l)
		if l != "" && !secretLineRe.MatchString(l) {
			keep = append(keep, shorten(l, 200))
		}
	}
	if len(keep) > n {
		keep = keep[len(keep)-n:]
	}
	if len(keep) == 0 {
		return "(no message)"
	}
	return strings.Join(keep, " | ")
}

var secretLineRe = regexp.MustCompile(`(?i)bearer |password=|accesstoken|access_token|sig=|client_secret|authorization:`)

// azRaw runs one az command through every check (allowlist, context values,
// subscription) and returns what it printed. The az operation and the recipes
// both go through it, so a recipe can never reach a command the allowlist refuses.
func (s *Service) azRaw(ctx context.Context, tokens []string, ent *auditEntry) ([]byte, error) {
	if !s.cfg.Has("az") {
		return nil, errors.New("the az family is off: start the helper with -shell az")
	}
	if err := CheckAz(tokens); err != nil {
		return nil, err
	}
	verb := strings.Join(azPath(tokens), " ")
	if ent.Verb == "" {
		ent.Verb = verb
	}
	resolved, err := s.ctx.Resolve(tokens)
	if err != nil {
		return nil, err
	}
	if err := checkAzResolved(tokens, resolved); err != nil {
		return nil, err
	}
	argv := append([]string(nil), resolved...)
	if sub, ok := s.ctx.Get("sub"); ok && !hasFlag(argv, "--subscription") && azTakesSubscription(argv) {
		argv = append(argv, "--subscription", sub)
	}
	argv = append(argv, "-o", "json", "--only-show-errors")

	res, err := s.runAz(ctx, argv)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("az %s did not finish: %w", verb, ctx.Err())
		}
		return nil, fmt.Errorf("az: %w", err)
	}
	if res.Exit != 0 {
		return nil, azError(verb, res)
	}
	if res.Truncated {
		return nil, fmt.Errorf("az %s printed more than %d MB; narrow it with --query or a filter", verb, s.cfg.CaptureMax>>20)
	}
	return res.Stdout, nil
}
