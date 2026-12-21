package shellx

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// The audit log is one JSON line per shell call, written on the remote, for the
// people who must be able to say what the helper ran. It never holds results.
// Arguments are hashed (a reviewer with the original request can check the
// hash); with -shell-audit full the az arguments and the script text are
// written too, which can contain whatever the caller typed.

const auditMaxBytes = 10 << 20

type auditEntry struct {
	T         string   `json:"t"`
	Op        string   `json:"op"`
	Family    string   `json:"family"`
	Verb      string   `json:"verb,omitempty"`
	Via       string   `json:"via,omitempty"` // rest when the ADF fast path answered
	ArgsSHA   string   `json:"args_sha256,omitempty"`
	ScriptSHA string   `json:"script_sha256,omitempty"`
	Args      []string `json:"args,omitempty"`   // full mode only
	Script    string   `json:"script,omitempty"` // full mode only
	// Streamed stdin is only summarized: a count and a hash of the lines.
	StdinLines int    `json:"stdin_lines,omitempty"`
	StdinSHA   string `json:"stdin_sha256,omitempty"`
	Exit       int    `json:"exit"`
	MS         int64  `json:"ms"`
	Rows       int    `json:"rows,omitempty"`
	Bytes      int    `json:"bytes_out,omitempty"`
	Detail     string `json:"detail,omitempty"` // what a write did: "rerun <run> -> <new run>"
	Err        string `json:"err,omitempty"`
}

type auditLog struct {
	mu   sync.Mutex
	path string
	mode string // off, hash, full
}

func sha(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func (a *auditLog) write(e auditEntry) {
	if a == nil || a.mode == "off" || a.path == "" {
		return
	}
	e.T = time.Now().UTC().Format("2006-01-02T15:04:05Z")
	if e.Err != "" && e.Exit == 0 {
		e.Exit = 1
	}
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(a.path), 0o700); err != nil {
		return
	}
	if st, err := os.Stat(a.path); err == nil && st.Size() > auditMaxBytes {
		_ = os.Remove(a.path + ".1")
		_ = os.Rename(a.path, a.path+".1")
	}
	f, err := os.OpenFile(a.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

// Event writes a free-form audit line (the disk path uses it: disk.export,
// disk.done...). The fields are what the caller chose to record, never row data.
func (s *Service) Event(event string, fields map[string]any) {
	if s.audit == nil || s.audit.mode == "off" || s.audit.path == "" {
		return
	}
	m := map[string]any{"t": time.Now().UTC().Format("2006-01-02T15:04:05Z"), "op": event, "family": "disk"}
	for k, v := range fields {
		m[k] = v
	}
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	a := s.audit
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(a.path), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(a.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}
