// Package edgehub lets the helper drive Microsoft Edge through an edgeai
// installation inside the same session: it finds the edgeai orchestrator ("hub"),
// starts it when it is not running, and runs allowlisted edgeai commands through
// it. The link key and the orchestrator token are never read or logged here:
// the edgeai executable reads its own token from its state folder.
package edgehub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// MaxOutput caps what one command may send back over the screen link.
const MaxOutput = 64 << 10

// EnvExe names the environment variable that points at edgeai.exe.
const EnvExe = "GOUI_EDGEAI"

// StateDir is edgeai's shared folder (~/.edgeai, or EDGEAI_STATE_DIR).
func StateDir() string {
	if d := os.Getenv("EDGEAI_STATE_DIR"); d != "" {
		return d
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".edgeai")
	}
	return filepath.Join(os.TempDir(), "edgeai")
}

// Alive reports whether an edgeai orchestrator is listening: it reads the port
// the master published and connects to it on loopback. It does not read the token.
func Alive() (port int, ok bool) {
	b, err := os.ReadFile(filepath.Join(StateDir(), "orchestrator.json"))
	if err != nil {
		return 0, false
	}
	var st struct {
		Port int `json:"port"`
	}
	if json.Unmarshal(b, &st) != nil || st.Port <= 0 || st.Port > 65535 {
		return 0, false
	}
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(st.Port)), time.Second)
	if err != nil {
		return st.Port, false
	}
	c.Close()
	return st.Port, true
}

// FindExe locates edgeai.exe: the explicit path, GOUI_EDGEAI, PATH, next to the
// running executable, then the usual install folders.
func FindExe(explicit string) (string, error) {
	var tried []string
	try := func(p string) string {
		if p == "" {
			return ""
		}
		tried = append(tried, p)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
		return ""
	}
	if p := try(explicit); p != "" {
		return p, nil
	}
	if p := try(os.Getenv(EnvExe)); p != "" {
		return p, nil
	}
	if p, err := exec.LookPath("edgeai"); err == nil {
		return p, nil
	}
	var dirs []string
	if self, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(self))
	}
	dirs = append(dirs, StateDir())
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		dirs = append(dirs, filepath.Join(la, "edgeai"))
	}
	for _, d := range dirs {
		for _, n := range []string{"edgeai.exe", filepath.Join("bin", "edgeai.exe")} {
			if p := try(filepath.Join(d, n)); p != "" {
				return p, nil
			}
		}
	}
	return "", fmt.Errorf("edgeai not found (set %s or pass -edgeai; looked in PATH and %d places)", EnvExe, len(tried))
}

// Ensure makes sure the orchestrator is up: when it already answers it is used
// as it is; otherwise `edgeai serve` starts the group and Ensure waits for it.
// It reports whether it had to start it.
func Ensure(ctx context.Context, exe string) (started bool, err error) {
	if _, ok := Alive(); ok {
		return false, nil
	}
	sctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(sctx, exe, "serve")
	hide(cmd)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return false, fmt.Errorf("start edgeai hub: %w: %s", err, firstLine(out.String()))
	}
	for i := 0; i < 20; i++ {
		if _, ok := Alive(); ok {
			return true, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return false, errors.New("edgeai hub did not come up after serve")
}

// Run runs one allowlisted edgeai command through the hub (starting it first when
// needed) and returns its output, cut to MaxOutput.
func Run(ctx context.Context, exe string, args []string, autoStart, allowEval bool) ([]byte, error) {
	if err := CheckEval(args, allowEval); err != nil {
		return nil, err
	}
	if autoStart {
		if _, err := Ensure(ctx, exe); err != nil {
			return nil, err
		}
	} else if _, ok := Alive(); !ok {
		return nil, errors.New("edgeai hub is not running (start it with: edgeai serve)")
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	hide(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	out := stdout.Bytes()
	if len(out) > MaxOutput {
		out = append(out[:MaxOutput:MaxOutput], []byte("\n[truncated]")...)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("edge %s did not finish: %w", args[0], ctx.Err())
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return nil, fmt.Errorf("edge %s: %v: %s", args[0], err, firstLine(msg))
	}
	return out, nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}
