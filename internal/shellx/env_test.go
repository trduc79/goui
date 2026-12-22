package shellx

import (
	"os"
	"path/filepath"
	"testing"

	"goui/internal/dotenv"
)

// TestMain loads the repository .env (if any) the way the goui binary does at
// runtime, so settings such as GOUI_PS_EXE apply to plain `go test` runs and
// the ps tests use the configured PowerShell instead of a broken default.
func TestMain(m *testing.M) {
	if b, err := os.ReadFile(filepath.Join("..", "..", ".env")); err == nil {
		dotenv.Apply(dotenv.Parse(string(b)))
	}
	os.Exit(m.Run())
}
