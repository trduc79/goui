package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain keeps the tests' remote commands out of the user's audit log: the
// hub records every command it runs (remoteAudit).
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "goui-audit-test")
	if err == nil {
		os.Setenv("GOUI_AUDIT_FILE", filepath.Join(dir, "audit.jsonl"))
	}
	code := m.Run()
	if err == nil {
		os.RemoveAll(dir)
	}
	os.Exit(code)
}
