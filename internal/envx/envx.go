// Package envx resolves environment variables for long-lived processes.
//
// A process environment is a snapshot taken when it was created: a variable
// set in Windows afterwards (setx, System Properties, or an edited .env) is
// invisible to a hub that is already running. Lookup checks, in order:
//
//  1. the process environment,
//  2. the .env file next to the executable,
//  3. the Windows user environment,
//  4. the Windows machine environment.
//
// The registry is only read on Windows, and only read-only. Values are never
// logged: Summary and Entry report names and sources only.
package envx

import (
	"os"
	"path/filepath"

	"goui/internal/dotenv"
)

// Source says where a variable was found.
type Source string

const (
	SourceProcess Source = "process"
	SourceDotEnv  Source = "dotenv"
	SourceUser    Source = "user"
	SourceMachine Source = "machine"
	SourceMissing Source = "missing"
)

// Entry is one variable's state, without its value.
type Entry struct {
	Name   string `json:"name"`
	Source Source `json:"source"`
	Set    bool   `json:"set"`
}

// String renders an entry without its value.
func (e Entry) String() string { return e.Name + "=" + string(e.Source) }

// dotEnvPath is the .env file next to the executable (the one dotenv loads at
// start). Tests replace it.
var dotEnvPath = func() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(exe), ".env")
}

// platformLookup reads the persistent Windows environment. Tests replace it.
var platformLookup = lookupPlatform

// Found is one configured value and where it came from.
type Found struct {
	Value  string
	Source Source
}

// Candidates returns every configured value of name in precedence order.
// Callers normally want Lookup; a caller that must notice a stale process value
// (the hub's key recovery) can try them all. Values are never logged.
func Candidates(name string) []Found {
	var out []Found
	if v, ok := os.LookupEnv(name); ok && v != "" {
		out = append(out, Found{Value: v, Source: SourceProcess})
	}
	if path := dotEnvPath(); path != "" {
		if b, err := os.ReadFile(path); err == nil {
			if v, ok := dotenv.Parse(string(b))[name]; ok && v != "" {
				out = append(out, Found{Value: v, Source: SourceDotEnv})
			}
		}
	}
	if v, src, ok := platformLookup(name); ok && v != "" {
		out = append(out, Found{Value: v, Source: src})
	}
	return out
}

// Lookup returns name's effective value and where it came from. An empty value
// counts as not set, so a blank entry does not hide a real one further down.
func Lookup(name string) (string, Source, bool) {
	if c := Candidates(name); len(c) > 0 {
		return c[0].Value, c[0].Source, true
	}
	return "", SourceMissing, false
}

// Summary reports each name's source and whether it is set. It never returns
// or formats a value.
func Summary(names []string) []Entry {
	out := make([]Entry, 0, len(names))
	for _, n := range names {
		_, src, ok := Lookup(n)
		out = append(out, Entry{Name: n, Source: src, Set: ok})
	}
	return out
}
