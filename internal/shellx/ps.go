package shellx

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"goui/internal/shellreq"
)

// psPrelude runs before every script: errors stop the script, no progress bars or
// other streams in the output, UTF-8 out, and the call's parameters as $P (they
// come in the GOUI_P environment variable, never as script text).
const psPrelude = "$ErrorActionPreference='Stop';$ProgressPreference='SilentlyContinue';" +
	"$InformationPreference='SilentlyContinue';$WarningPreference='SilentlyContinue'\r\n" +
	"[Console]::OutputEncoding=New-Object System.Text.UTF8Encoding $false;$OutputEncoding=[Console]::OutputEncoding\r\n" +
	"$P=if($env:GOUI_P){$env:GOUI_P|ConvertFrom-Json}else{$null}\r\n"

// buildPS wraps the script for the output mode: formatted text, CSV or JSON.
func buildPS(script, as string, clm bool) string {
	var b strings.Builder
	b.WriteString(psPrelude)
	if clm {
		b.WriteString("$ExecutionContext.SessionState.LanguageMode='ConstrainedLanguage'\r\n")
	}
	switch as {
	case shellreq.AsTable:
		b.WriteString("@(& {\r\n" + script + "\r\n}) | ConvertTo-Csv -NoTypeInformation\r\n")
	case shellreq.AsJSON:
		b.WriteString("ConvertTo-Json -InputObject @(& {\r\n" + script + "\r\n}) -Compress -Depth 4\r\n")
	default:
		b.WriteString("& {\r\n" + script + "\r\n} | Out-String -Width 240\r\n")
	}
	return b.String()
}

// findPS locates the PowerShell to run: the explicit path (or GOUI_PS_EXE),
// pwsh 7 when asked for, else Windows PowerShell 5.1 (which ships with Windows).
func findPS(explicit string, pwsh bool) (string, error) {
	if explicit == "" {
		explicit = strings.TrimSpace(os.Getenv("GOUI_PS_EXE"))
	}
	if explicit != "" {
		if !isFile(explicit) {
			return "", fmt.Errorf("PowerShell %q is not a file (set -shell-exe or GOUI_PS_EXE)", explicit)
		}
		return explicit, nil
	}
	names := []string{"powershell.exe", "powershell"}
	if pwsh {
		names = []string{"pwsh.exe", "pwsh"}
	}
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			return p, nil
		}
	}
	if root := os.Getenv("SystemRoot"); root != "" && !pwsh {
		p := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		if isFile(p) {
			return p, nil
		}
	}
	if pwsh {
		return "", errors.New("pwsh (PowerShell 7) was not found on PATH")
	}
	return "", errors.New("powershell.exe was not found")
}

var psPolicyRe = regexp.MustCompile(`(?i)running scripts is disabled|is not digitally signed|PSSecurityException|AuthorizationManager check failed`)

// PS runs one PowerShell script as the helper's user.
func (s *Service) PS(ctx context.Context, arg string) ([]byte, error) {
	t0 := time.Now()
	ent := auditEntry{Op: "ps", Family: "ps", Verb: "script", ArgsSHA: argSHA(ctx, arg)}
	rep, err := s.ps(ctx, arg, &ent, t0, nil)
	ent.MS = time.Since(t0).Milliseconds()
	if err != nil {
		ent.Err = shorten(err.Error(), 200)
	}
	s.audit.write(ent)
	return rep, err
}

// PSStream runs one PowerShell script with stdin lines available on its
// standard input (read them in the script with [Console]::In.ReadLine()). It is
// the streaming form of PS: the script decides when to read.
func (s *Service) PSStream(ctx context.Context, arg string, stdin <-chan string) ([]byte, error) {
	t0 := time.Now()
	ent := auditEntry{Op: "ps", Family: "ps", Verb: "script-stdin", ArgsSHA: argSHA(ctx, arg)}
	pr, pw := io.Pipe()
	defer pr.Close()
	var inMu sync.Mutex
	hasher := sha256.New()
	lines := 0
	stop := make(chan struct{})
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		defer pw.Close()
		for {
			select {
			case line, ok := <-stdin:
				if !ok {
					return
				}
				if _, err := io.WriteString(pw, line+"\r\n"); err != nil {
					return
				}
				inMu.Lock()
				lines++
				_, _ = hasher.Write([]byte(line + "\r\n"))
				inMu.Unlock()
			case <-ctx.Done():
				return
			case <-stop:
				return
			}
		}
	}()
	rep, err := s.ps(ctx, arg, &ent, t0, pr)
	// Stop the writer and let it finish so the audit counts every line. pr.Close
	// unblocks a pending write and stop unblocks a pending read, so this ends.
	close(stop)
	_ = pr.Close()
	<-writerDone
	inMu.Lock()
	ent.StdinLines = lines
	if lines > 0 {
		ent.StdinSHA = hex.EncodeToString(hasher.Sum(nil))
	}
	inMu.Unlock()
	ent.MS = time.Since(t0).Milliseconds()
	if err != nil {
		ent.Err = shorten(err.Error(), 200)
	}
	s.audit.write(ent)
	return rep, err
}

func (s *Service) ps(ctx context.Context, arg string, ent *auditEntry, t0 time.Time, stdin io.ReadCloser) ([]byte, error) {
	if !s.cfg.Has("ps") {
		return nil, errors.New("the ps family is off: start the helper with -shell ps")
	}
	if ttl := s.cfg.PSTTL; ttl > 0 && time.Since(s.start) > ttl {
		return nil, fmt.Errorf("the ps family switched itself off %v after the helper started (-shell-ps-ttl); restart the helper to turn it on again", ttl)
	}
	var req shellreq.PSReq
	if err := strictDecode(arg, &req); err != nil {
		return nil, fmt.Errorf("ps request: %w", err)
	}
	if req.Hash != "" {
		if req.Script != "" {
			return nil, errors.New("ps: give the script or its hash, not both")
		}
		script, ok := s.scripts.get(req.Hash)
		if !ok {
			return nil, fmt.Errorf("%s %s", shellreq.NeedScript, req.Hash)
		}
		req.Script = script
		if ent.Verb == "script-stdin" {
			ent.Verb = "script-stdin#"
		} else {
			ent.Verb = "script#"
		}
	}
	if strings.TrimSpace(req.Script) == "" {
		return nil, errors.New("ps: the script is empty")
	}
	if len(req.Script) > shellreq.MaxScript {
		return nil, fmt.Errorf("ps: the script is longer than %d bytes", shellreq.MaxScript)
	}
	as := req.As
	switch as {
	case "":
		as = shellreq.AsText
	case shellreq.AsText, shellreq.AsTable, shellreq.AsJSON:
	default:
		return nil, fmt.Errorf("ps: -as must be text, table or json, not %q", as)
	}
	if req.To != "" && req.To != shellreq.ToDisk {
		return nil, fmt.Errorf("ps: -to must be %q, not %q", shellreq.ToDisk, shorten(req.To, 12))
	}
	ent.ScriptSHA = sha(req.Script)
	if req.Keep && s.cfg.ScriptCache > 0 {
		s.scripts.put(shellreq.ScriptHash(req.Script), req.Script, s.cfg.ScriptCache)
	}
	if s.cfg.Audit == "full" {
		ent.Script = req.Script
		for k, v := range req.Params {
			ent.Args = append(ent.Args, k+"="+v)
		}
		sort.Strings(ent.Args)
	}
	env := []string{}
	if len(req.Params) > 0 {
		for k := range req.Params {
			if !ctxKeyRe.MatchString(k) {
				return nil, fmt.Errorf("ps: parameter name %q: use lower-case letters, digits and _", k)
			}
		}
		pj, _ := json.Marshal(req.Params)
		if len(pj) > 30_000 {
			return nil, errors.New("ps: the parameters are larger than 30000 bytes; put the data in the script's output of another call instead")
		}
		env = append(env, "GOUI_P="+string(pj))
	}
	exe, err := findPS(s.cfg.PSExe, s.cfg.UsePwsh)
	if err != nil {
		return nil, err
	}
	// A table or text result for the disk path is streamed as it is printed; the
	// JSON form is captured first (it is one document, not lines).
	if req.To != "" && as != shellreq.AsJSON {
		return s.psToDisk(ctx, req, as, exe, env, ent, t0)
	}
	content := buildPS(req.Script, as, s.cfg.PSCLM)
	res, err := s.runPS(ctx, exe, content, env, stdin)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("ps did not finish: %w", ctx.Err())
		}
		return nil, fmt.Errorf("ps: %w", err)
	}
	if res.Exit != 0 && len(res.Stdout) == 0 && psPolicyRe.MatchString(res.Stderr) && stdin == nil {
		// Group policy can refuse script files even with -ExecutionPolicy Bypass. A
		// command passed on the command line is not a script file.
		if enc := encodeCommand(content); len(enc) <= 30_000 {
			res, err = runProc(ctx, procSpec{
				Exe: exe, Env: env, Scrub: scrubEnv, Dir: s.tmpDir(), MaxStdout: s.cfg.CaptureMax, MaxStderr: 8 << 10, Stdin: stdin,
				Args: []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-OutputFormat", "Text", "-EncodedCommand", enc},
			})
			if err != nil {
				return nil, fmt.Errorf("ps: %w", err)
			}
		}
	}
	if res.Exit != 0 {
		return nil, fmt.Errorf("ps failed (exit %d): %s", res.Exit, psErrorText(res))
	}
	cfg := s.shape(req.Opts, s.cfg.Redact)
	var out any
	switch as {
	case shellreq.AsText:
		out = buildTextReply(string(res.Stdout), cfg)
		if res.Truncated {
			tr := out.(textReply)
			tr.More = true
			out = tr
		}
	default:
		if res.Truncated {
			return nil, fmt.Errorf("ps printed more than %d MB; select fewer columns or rows in the script", s.cfg.CaptureMax>>20)
		}
		var t *Table
		if as == shellreq.AsTable {
			t, err = tableFromCSV(res.Stdout)
		} else {
			t, err = tableFromJSON(res.Stdout)
		}
		if err != nil {
			return nil, fmt.Errorf("ps: %v", err)
		}
		if req.To != "" {
			return s.exportTable(ctx, t, "ps", "", req.Opts, s.diskRedact(s.cfg.Redact), ent, t0)
		}
		out, err = buildTableReply(t, cfg)
		if err != nil {
			return nil, err
		}
	}
	switch o := out.(type) {
	case tableReply:
		o.MS = time.Since(t0).Milliseconds()
		ent.Rows = o.N
		out = o
	case textReply:
		o.MS = time.Since(t0).Milliseconds()
		ent.Rows = o.N
		out = o
	}
	s.ctx.save()
	b, err := marshalNoEscape(out)
	ent.Bytes = len(b)
	return b, err
}

// runPS writes the script to a private temp file and runs it with -File.
func (s *Service) runPS(ctx context.Context, exe, content string, env []string, stdin io.ReadCloser) (procResult, error) {
	dir := s.tmpDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return procResult{}, err
	}
	f, err := os.CreateTemp(dir, "ps-*.ps1")
	if err != nil {
		return procResult{}, err
	}
	path := f.Name()
	defer os.Remove(path)
	// A BOM, because Windows PowerShell 5.1 reads a file without one as ANSI.
	_, werr := f.WriteString("\ufeff" + content)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return procResult{}, werr
	}
	return runProc(ctx, procSpec{
		Exe: exe, Env: env, Scrub: scrubEnv, Dir: dir, MaxStdout: s.cfg.CaptureMax, MaxStderr: 8 << 10, Stdin: stdin,
		Args: []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-OutputFormat", "Text", "-File", path},
	})
}

func (s *Service) tmpDir() string { return filepath.Join(s.cfg.Dir, "tmp") }

// encodeCommand is the form -EncodedCommand wants: UTF-16LE, base64.
func encodeCommand(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, 0, len(u)*2)
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return base64.StdEncoding.EncodeToString(b)
}

// psErrorText is the first lines of what PowerShell reported, without the
// position lines ("At ...:3 char:1") that only matter next to the script.
func psErrorText(res procResult) string {
	text := cleanText(res.Stderr)
	// PowerShell prints the message first (wrapped at the console width), then a
	// position block that starts with "At <file>:<line>" and "+" lines.
	var msg []string
	for _, l := range strings.Split(text, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "At ") || strings.HasPrefix(t, "+") {
			break
		}
		if t != "" && !secretLineRe.MatchString(t) {
			msg = append(msg, t)
		}
	}
	if len(msg) == 0 {
		return lastLines(text, 3)
	}
	return shorten(strings.Join(msg, " "), 400)
}
