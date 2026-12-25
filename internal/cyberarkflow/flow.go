package cyberarkflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"goui/internal/automation"
	"goui/internal/remotedesktop"
)

const maxAttempts = 2

type Options struct {
	Account  string
	VM       string
	Endpoint string
	Tab      string
	Exe      string
	Confirm  bool
}

type Attempt struct {
	Download string                       `json:"download,omitempty"`
	Open     *remotedesktop.RDPFileResult `json:"open,omitempty"`
	Edge     json.RawMessage              `json:"edgeai,omitempty"`
}

type Result struct {
	Preview   bool                         `json:"preview,omitempty"`
	Account   string                       `json:"account"`
	VM        string                       `json:"vm"`
	Existing  *remotedesktop.CloseVMResult `json:"existing,omitempty"`
	Attempts  []Attempt                    `json:"attempts,omitempty"`
	Connected bool                         `json:"connected,omitempty"`
	Message   string                       `json:"message,omitempty"`
}

type EdgeRun struct {
	Download struct {
		Download struct {
			Path  string `json:"path"`
			Name  string `json:"name"`
			Saved bool   `json:"saved"`
		} `json:"download"`
	} `json:"download"`
	Connect struct {
		VM   string `json:"vm"`
		Next string `json:"next"`
	} `json:"connect"`
	Fallback string `json:"fallback,omitempty"`
	Next     string `json:"next,omitempty"`
}

func executable(explicit string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		return explicit, nil
	}
	if configured := strings.TrimSpace(os.Getenv("GOUI_EDGEAI_EXE")); configured != "" {
		return configured, nil
	}
	path, err := exec.LookPath("edgeai.exe")
	if err == nil {
		return path, nil
	}
	path, err = exec.LookPath("edgeai")
	if err == nil {
		return path, nil
	}
	return "", errors.New("edgeai executable not found; set GOUI_EDGEAI_EXE")
}

func edgeaiArgs(opts Options, preview bool) []string {
	args := []string{}
	if strings.TrimSpace(opts.Endpoint) != "" {
		args = append(args, "--no-session", "--endpoint", opts.Endpoint)
	}
	if strings.TrimSpace(opts.Tab) != "" {
		args = append(args, "--tab", opts.Tab)
	}
	args = append(args, "--json")
	if preview {
		return append(args, "cyberark", "connect", opts.Account, "--vm", opts.VM)
	}
	pattern := "^" + regexp.QuoteMeta(opts.VM) + `, PSM Address\.`
	return append(args,
		"--download-timeout", "2m",
		"--extension", ".rdp",
		"--pattern", pattern,
		"cyberark", "run", opts.Account, "--vm", opts.VM, "--yes",
	)
}

func runEdgeAI(ctx context.Context, opts Options, preview bool) (EdgeRun, json.RawMessage, error) {
	exe, err := executable(opts.Exe)
	if err != nil {
		return EdgeRun{}, nil, err
	}
	cmd := exec.CommandContext(ctx, exe, edgeaiArgs(opts, preview)...)
	if dir := workingDir(exe); dir != "" {
		cmd.Dir = dir
	}
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			message := strings.TrimSpace(string(exit.Stderr))
			if message != "" {
				return EdgeRun{}, nil, fmt.Errorf("edgeai failed: %s", message)
			}
		}
		return EdgeRun{}, nil, fmt.Errorf("edgeai failed: %w", err)
	}
	raw := json.RawMessage(append([]byte(nil), out...))
	return parseEdgeRun(raw)
}

func workingDir(exe string) string {
	if dir := strings.TrimSpace(os.Getenv("GOUI_EDGEAI_DIR")); dir != "" {
		return dir
	}
	abs, err := filepath.Abs(exe)
	if err != nil {
		return ""
	}
	dir := filepath.Dir(abs)
	if strings.EqualFold(filepath.Base(dir), ".tools") {
		return filepath.Dir(dir)
	}
	return ""
}

func parseEdgeRun(raw json.RawMessage) (EdgeRun, json.RawMessage, error) {
	var result EdgeRun
	if err := json.Unmarshal(raw, &result); err != nil {
		return EdgeRun{}, raw, fmt.Errorf("decode edgeai result: %w", err)
	}
	if result.Download.Download.Path == "" {
		var generic any
		if err := json.Unmarshal(raw, &generic); err == nil {
			result.Download.Download.Path,
				result.Download.Download.Name,
				result.Download.Download.Saved = findRDP(generic)
		}
	}
	if result.Download.Download.Path == "" &&
		result.Download.Download.Saved &&
		strings.EqualFold(filepath.Ext(result.Download.Download.Name), ".rdp") {
		result.Download.Download.Path = filepath.Join("~", "Downloads", result.Download.Download.Name)
	}
	return result, raw, nil
}

func findRDP(value any) (path, name string, saved bool) {
	switch current := value.(type) {
	case map[string]any:
		fileName, _ := current["name"].(string)
		isSaved, _ := current["saved"].(bool)
		if isSaved && strings.EqualFold(filepath.Ext(fileName), ".rdp") {
			name, saved = fileName, true
		}
		candidate, _ := current["path"].(string)
		if strings.EqualFold(filepath.Ext(candidate), ".rdp") {
			return candidate, fileName, isSaved
		}
		for _, child := range current {
			childPath, childName, childSaved := findRDP(child)
			if childName != "" {
				name, saved = childName, childSaved
			}
			if childPath != "" {
				return childPath, childName, childSaved
			}
		}
	case []any:
		for _, child := range current {
			childPath, childName, childSaved := findRDP(child)
			if childName != "" {
				name, saved = childName, childSaved
			}
			if childPath != "" {
				return childPath, childName, childSaved
			}
		}
	}
	return "", name, saved
}

func normalized(opts Options) (Options, error) {
	opts.Account = strings.TrimSpace(opts.Account)
	opts.VM = strings.TrimSpace(opts.VM)
	if opts.Account == "" {
		return opts, errors.New("CyberArk account alias is required")
	}
	if opts.VM == "" {
		return opts, errors.New("VM name is required")
	}
	if len(opts.Account) > 24 || !regexp.MustCompile(`^[a-z][a-z0-9_]{0,23}$`).MatchString(opts.Account) {
		return opts, errors.New("CyberArk account alias must be lowercase letters, digits and underscore (start with a letter)")
	}
	return opts, nil
}

// Run owns the complete CyberArk-to-mstsc connection. Preview performs no
// destructive action. Confirm closes the same-VM session first, then obtains
// and opens a fresh RDP. One expired token is retried with another fresh RDP.
func Run(ctx context.Context, engine *automation.Engine, opts Options) (Result, error) {
	opts, err := normalized(opts)
	if err != nil {
		return Result{}, err
	}
	result := Result{Preview: !opts.Confirm, Account: opts.Account, VM: opts.VM}
	existing, err := remotedesktop.CloseVM(opts.VM, false)
	if err != nil {
		return result, err
	}
	result.Existing = &existing
	preview, raw, err := runEdgeAI(ctx, opts, true)
	if err != nil {
		return result, err
	}
	if preview.Fallback != "" {
		return result, errors.New(preview.Next)
	}
	result.Attempts = append(result.Attempts, Attempt{Edge: raw})
	if !opts.Confirm {
		result.Message = "preview only: no session was closed and no RDP was downloaded"
		return result, nil
	}
	closed, err := remotedesktop.CloseVM(opts.VM, true)
	if err != nil {
		return result, err
	}
	result.Existing = &closed
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		edge, raw, err := runEdgeAI(ctx, opts, false)
		if err != nil {
			return result, err
		}
		if edge.Fallback != "" || edge.Download.Download.Path == "" {
			message := edge.Next
			if message == "" {
				message = edge.Connect.Next
			}
			return result, errors.New(message)
		}
		download := edge.Download.Download.Path
		opened, err := remotedesktop.OpenRDPFile(download, true, func(hwnd uintptr) error {
			_, err := engine.Key(context.Background(), hwnd, nil, "Enter", true)
			return err
		})
		attemptResult := Attempt{Download: download, Edge: raw}
		attemptResult.Open = &opened
		result.Attempts = append(result.Attempts, attemptResult)
		if err != nil {
			return result, err
		}
		if opened.Expired && attempt < maxAttempts {
			if _, err := remotedesktop.CloseVM(opts.VM, true); err != nil {
				return result, err
			}
			continue
		}
		result.Connected = opened.Connected
		if opened.Expired {
			result.Message = "fresh CyberArk RDP tokens expired twice; retry later"
			return result, nil
		}
		if result.Connected {
			result.Message = "CyberArk RDP connected to " + opts.VM
			return result, nil
		}
		return result, fmt.Errorf("CyberArk RDP did not connect: %s", opened.Message)
	}
	return result, errors.New("CyberArk connection attempts exhausted")
}
