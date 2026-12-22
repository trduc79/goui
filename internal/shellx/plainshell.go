package shellx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"goui/internal/shellreq"
)

// The cmd family runs one command line with a classic command shell, for a
// session where PowerShell is missing or blocked. It is as risky as the ps
// family (whoever holds the link key can run anything the remote user can), so
// it has the same safeguards: it is off unless the helper runs with -shell cmd,
// it prints a warning at start, it switches itself off after a time limit
// (-shell-cmd-ttl), every call is in the audit log by hash only, and the output
// is masked and budgeted like every other reply.
//
// It is written around a plainShell so that another shell (Git Bash, see
// docs/plan-gitbash-shell.md) is a new value of that type plus its own opcode,
// not a second copy of this code.

// plainShell says how to start one kind of command shell.
type plainShell struct {
	family string // "cmd": the -shell family name, the audit family and the op name in errors
	// find returns the shell program, or why there is none here.
	find func(cfg Config) (string, error)
	// spec builds the process that runs command with exe.
	spec func(exe, command string) procSpec
	// ttl is how long after the helper started the family stays on (0: always).
	ttl func(cfg Config) time.Duration
}

// shellCmd is cmd.exe.
var shellCmd = plainShell{
	family: "cmd",
	find:   func(Config) (string, error) { return findCmd() },
	spec: func(exe, command string) procSpec {
		// /d skips AutoRun, /s makes the outer quotes the only ones cmd strips, so the
		// command reaches cmd exactly as given. chcp 65001 makes console programs print
		// UTF-8 instead of the OEM code page.
		return procSpec{
			Exe:        exe,
			RawCmdLine: winQuote(exe) + ` /d /s /c "chcp 65001>nul & ` + command + `"`,
		}
	},
	ttl: func(cfg Config) time.Duration { return cfg.CmdTTL },
}

// findCmd locates cmd.exe: %ComSpec% when it is a file, else System32\cmd.exe.
func findCmd() (string, error) {
	if p := strings.TrimSpace(os.Getenv("ComSpec")); p != "" && isFile(p) {
		return p, nil
	}
	if root := os.Getenv("SystemRoot"); root != "" {
		if p := root + `\System32\cmd.exe`; isFile(p) {
			return p, nil
		}
	}
	return "", errors.New("cmd.exe was not found")
}

// Cmd runs one command line with cmd.exe as the helper's user.
func (s *Service) Cmd(ctx context.Context, arg string) ([]byte, error) {
	return s.runPlain(ctx, shellCmd, arg)
}

func (s *Service) runPlain(ctx context.Context, sh plainShell, arg string) ([]byte, error) {
	t0 := time.Now()
	ent := auditEntry{Op: sh.family, Family: sh.family, Verb: "command", ArgsSHA: argSHA(ctx, arg)}
	rep, err := s.plain(ctx, sh, arg, &ent, t0)
	ent.MS = time.Since(t0).Milliseconds()
	if err != nil {
		ent.Err = shorten(err.Error(), 200)
	}
	s.audit.write(ent)
	return rep, err
}

func (s *Service) plain(ctx context.Context, sh plainShell, arg string, ent *auditEntry, t0 time.Time) ([]byte, error) {
	if !s.cfg.Has(sh.family) {
		return nil, fmt.Errorf("the %s family is off: start the helper with -shell %s", sh.family, sh.family)
	}
	if ttl := sh.ttl(s.cfg); ttl > 0 && time.Since(s.start) > ttl {
		return nil, fmt.Errorf("the %s family switched itself off %v after the helper started (-shell-%s-ttl); restart the helper to turn it on again", sh.family, ttl, sh.family)
	}
	var req shellreq.CmdReq
	if err := strictDecode(arg, &req); err != nil {
		return nil, fmt.Errorf("%s request: %w", sh.family, err)
	}
	if strings.TrimSpace(req.Command) == "" {
		return nil, fmt.Errorf("%s: the command is empty", sh.family)
	}
	if len(req.Command) > shellreq.MaxScript {
		return nil, fmt.Errorf("%s: the command is longer than %d bytes", sh.family, shellreq.MaxScript)
	}
	if strings.ContainsAny(req.Command, "\x00\r\n") {
		// A new line ends a cmd command line, so anything after it would silently
		// not run; refuse instead of running half of what was asked.
		return nil, fmt.Errorf("%s: the command must be one line (no line breaks); join commands with &", sh.family)
	}
	ent.ScriptSHA = sha(req.Command)
	if s.cfg.Audit == "full" {
		ent.Script = req.Command
	}
	exe, err := sh.find(s.cfg)
	if err != nil {
		return nil, err
	}
	dir := s.tmpDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	spec := sh.spec(exe, req.Command)
	spec.Scrub, spec.Dir = scrubEnv, dir
	spec.MaxStdout, spec.MaxStderr = s.cfg.CaptureMax, 8<<10
	res, err := runProc(ctx, spec)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%s did not finish: %w", sh.family, ctx.Err())
		}
		return nil, fmt.Errorf("%s: %w", sh.family, err)
	}
	if res.Exit != 0 {
		return nil, fmt.Errorf("%s failed (exit %d): %s", sh.family, res.Exit, psErrorText(res))
	}
	text := string(res.Stdout)
	if e := strings.TrimSpace(res.Stderr); e != "" {
		text += "\n[stderr]\n" + e
	}
	out := buildTextReply(text, s.shape(req.Opts, s.cfg.Redact))
	if res.Truncated {
		out.More = true
	}
	out.MS = time.Since(t0).Milliseconds()
	ent.Rows = out.N
	b, err := marshalNoEscape(out)
	ent.Bytes = len(b)
	return b, err
}
