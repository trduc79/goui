package shellx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// procSpec describes one child process.
type procSpec struct {
	Exe  string
	Args []string
	// RawCmdLine (Windows only) replaces the command line built from Args. It is
	// for cmd.exe, whose quoting rules differ from the usual ones.
	RawCmdLine string
	Env        []string // added to the helper's environment
	// Scrub lists variable name prefixes (case-insensitive) that the child does not
	// inherit: the link key and the SQL settings stay out of scripts and az.
	Scrub []string
	Dir   string
	// Stdin, when set, is the child's standard input.
	Stdin     io.Reader
	MaxStdout int // bytes kept; the rest is read and thrown away
	MaxStderr int // the last bytes are kept
}

type procResult struct {
	Stdout    []byte
	Truncated bool   // stdout was cut at MaxStdout
	Stderr    string // the tail of stderr
	Exit      int
}

// capWriter keeps at most max bytes (the head, or with tail set the last bytes)
// and reports every write as complete, so the child never blocks on a full pipe.
type capWriter struct {
	buf       bytes.Buffer
	max       int
	tail      bool
	truncated bool
}

func (w *capWriter) Write(p []byte) (int, error) {
	n := len(p)
	if w.max <= 0 {
		return n, nil
	}
	if w.tail {
		w.buf.Write(p)
		if w.buf.Len() > w.max {
			b := w.buf.Bytes()
			keep := append([]byte(nil), b[len(b)-w.max:]...)
			w.buf.Reset()
			w.buf.Write(keep)
			w.truncated = true
		}
		return n, nil
	}
	room := w.max - w.buf.Len()
	if room < len(p) {
		w.truncated = true
		if room > 0 {
			w.buf.Write(p[:room])
		}
		return n, nil
	}
	w.buf.Write(p)
	return n, nil
}

// childEnv is the helper's environment without the scrubbed variables.
func childEnv(scrub []string) []string {
	env := os.Environ()
	if len(scrub) == 0 {
		return env
	}
	out := make([]string, 0, len(env))
next:
	for _, kv := range env {
		name := strings.ToUpper(kv)
		if i := strings.IndexByte(name, '='); i > 0 {
			name = name[:i]
		}
		for _, p := range scrub {
			if strings.HasPrefix(name, strings.ToUpper(p)) {
				continue next
			}
		}
		out = append(out, kv)
	}
	return out
}

// scrubEnv is what no child of the helper inherits: the pre-shared link key and
// the SQL settings (including passwords). The SQL runner adds back only what its
// own call needs.
var scrubEnv = []string{"GOUI_SQL_", "GOUI_LINK_KEY"}

// runProc runs the child to the end, or until ctx is done. When ctx ends, the
// child and everything it started are killed (on Windows through a Job Object,
// so az's Python or a script's children cannot outlive the call). A non-zero
// exit is not an error: it is in the result.
func runProc(ctx context.Context, s procSpec) (procResult, error) {
	if err := ctx.Err(); err != nil {
		return procResult{}, err
	}
	cmd := exec.Command(s.Exe, s.Args...)
	cmd.Dir = s.Dir
	cmd.Env = append(childEnv(s.Scrub), s.Env...)
	var out, errw capWriter
	out.max = s.MaxStdout
	errw.max, errw.tail = s.MaxStderr, true
	cmd.Stdout, cmd.Stderr = &out, &errw
	if s.Stdin != nil {
		// Own the stdin copy: with an arbitrary reader, cmd.Wait waits for
		// os/exec's copy goroutine, which cannot be unblocked when the child
		// exits. Closing the reader after Wait releases ours.
		if closer, ok := s.Stdin.(io.Closer); ok {
			defer closer.Close()
		}
		childIn, err := cmd.StdinPipe()
		if err != nil {
			return procResult{}, err
		}
		go func() {
			defer childIn.Close()
			_, _ = io.Copy(childIn, s.Stdin)
		}()
	}
	cmd.WaitDelay = 3 * time.Second
	prepare(cmd, s)

	job := newJob()
	defer job.close()
	if err := cmd.Start(); err != nil {
		return procResult{}, fmt.Errorf("start %s: %w", exeName(s.Exe), err)
	}
	job.assign(cmd.Process)

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var werr error
	select {
	case werr = <-done:
	case <-ctx.Done():
		job.kill()
		_ = cmd.Process.Kill()
		<-done
		return procResult{}, ctx.Err()
	}
	res := procResult{Stdout: out.buf.Bytes(), Truncated: out.truncated, Stderr: errw.buf.String()}
	if cmd.ProcessState != nil {
		res.Exit = cmd.ProcessState.ExitCode()
	}
	var ee *exec.ExitError
	if werr != nil && !errors.As(werr, &ee) && !errors.Is(werr, exec.ErrWaitDelay) {
		return res, werr
	}
	return res, nil
}

func exeName(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '\\' || p[i] == '/' {
			return p[i+1:]
		}
	}
	return p
}

// runProcStream runs the child like runProc, but hands its standard output to
// consume as a stream instead of keeping it: the result can be larger than memory.
// If consume returns an error the child is killed. stdout is not kept in the
// result; stderr's tail is.
func runProcStream(ctx context.Context, s procSpec, consume func(io.Reader) error) (procResult, error) {
	if err := ctx.Err(); err != nil {
		return procResult{}, err
	}
	cmd := exec.Command(s.Exe, s.Args...)
	cmd.Dir = s.Dir
	cmd.Env = append(childEnv(s.Scrub), s.Env...)
	var errw capWriter
	errw.max, errw.tail = s.MaxStderr, true
	cmd.Stderr = &errw
	if s.Stdin != nil {
		if closer, ok := s.Stdin.(io.Closer); ok {
			defer closer.Close()
		}
		childIn, err := cmd.StdinPipe()
		if err != nil {
			return procResult{}, err
		}
		go func() {
			defer childIn.Close()
			_, _ = io.Copy(childIn, s.Stdin)
		}()
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return procResult{}, err
	}
	cmd.WaitDelay = 3 * time.Second
	prepare(cmd, s)

	job := newJob()
	defer job.close()
	if err := cmd.Start(); err != nil {
		return procResult{}, fmt.Errorf("start %s: %w", exeName(s.Exe), err)
	}
	job.assign(cmd.Process)

	cdone := make(chan error, 1)
	go func() { cdone <- consume(out) }()
	var cerr error
	select {
	case cerr = <-cdone:
	case <-ctx.Done():
		job.kill()
		_ = cmd.Process.Kill()
		<-cdone
		_ = cmd.Wait()
		return procResult{}, ctx.Err()
	}
	if cerr != nil {
		job.kill()
		_ = cmd.Process.Kill()
	}
	werr := cmd.Wait()
	res := procResult{Stderr: errw.buf.String()}
	if cmd.ProcessState != nil {
		res.Exit = cmd.ProcessState.ExitCode()
	}
	if cerr != nil {
		return res, cerr
	}
	var ee *exec.ExitError
	if werr != nil && !errors.As(werr, &ee) && !errors.Is(werr, exec.ErrWaitDelay) {
		return res, werr
	}
	return res, nil
}
