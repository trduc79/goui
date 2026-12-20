// Package dotenv loads a .env file that sits next to the goui executable into
// the process environment, so GOUI_LINK_KEY does not have to be set by hand. It
// never overrides a variable that is already set, only accepts GOUI_ and EDGEAI_
// names, and never reports a value.
package dotenv

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

// allowed says which names a .env file may set.
func allowed(name string) bool {
	return strings.HasPrefix(name, "GOUI_") || strings.HasPrefix(name, "EDGEAI_")
}

// Parse reads KEY=VALUE lines: blank lines and # comments are skipped, an
// optional "export " prefix and one pair of surrounding quotes are removed.
func Parse(text string) map[string]string {
	out := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\ufeff"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
		if k != "" {
			out[k] = v
		}
	}
	return out
}

// Apply sets the allowed, not yet set variables of the parsed file and returns
// the names it set (never the values).
func Apply(vars map[string]string) []string {
	var set []string
	for k, v := range vars {
		if !allowed(k) {
			continue
		}
		if _, exists := os.LookupEnv(k); exists {
			continue
		}
		if os.Setenv(k, v) == nil {
			set = append(set, k)
		}
	}
	return set
}

// LoadNextToExecutable loads <folder of the executable>/.env if it exists. A
// missing or unreadable file is not an error.
func LoadNextToExecutable() []string {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	return LoadFile(filepath.Join(filepath.Dir(exe), ".env"))
}

// LoadFile loads one .env file the same way.
func LoadFile(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return Apply(Parse(string(b)))
}
