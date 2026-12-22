package envx

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func stubPlatform(t *testing.T, fn func(string) (string, Source, bool)) {
	t.Helper()
	old := platformLookup
	platformLookup = fn
	t.Cleanup(func() { platformLookup = old })
}

func stubDotEnv(t *testing.T, path string) {
	t.Helper()
	old := dotEnvPath
	dotEnvPath = func() string { return path }
	t.Cleanup(func() { dotEnvPath = old })
}

func TestLookupPrecedence(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	body := "ENVX_A=dotenv\nENVX_B=dotenv\nENVX_C=dotenv\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	stubDotEnv(t, path)
	stubPlatform(t, func(name string) (string, Source, bool) {
		switch name {
		case "ENVX_A", "ENVX_B":
			return "user", SourceUser, true
		case "ENVX_C", "ENVX_D":
			return "machine", SourceMachine, true
		}
		return "", SourceMissing, false
	})
	t.Setenv("ENVX_A", "process")

	cases := []struct {
		name string
		want string
		src  Source
	}{
		{"ENVX_A", "process", SourceProcess}, // process beats .env and registry
		{"ENVX_B", "dotenv", SourceDotEnv},   // .env beats the user environment
		{"ENVX_C", "dotenv", SourceDotEnv},   // .env beats the machine environment
		{"ENVX_D", "machine", SourceMachine}, // registry when nothing else has it
		{"ENVX_E", "", SourceMissing},
	}
	for _, c := range cases {
		v, src, ok := Lookup(c.name)
		if v != c.want || src != c.src || ok != (c.want != "") {
			t.Errorf("Lookup(%s) = %q, %s, %v; want %q, %s", c.name, v, src, ok, c.want, c.src)
		}
	}
}

func TestCandidatesListsEveryLayer(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte("ENVX_ALL=dotenv\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stubDotEnv(t, path)
	stubPlatform(t, func(string) (string, Source, bool) { return "user", SourceUser, true })
	t.Setenv("ENVX_ALL", "process")

	c := Candidates("ENVX_ALL")
	if len(c) != 3 {
		t.Fatalf("candidates = %+v", c)
	}
	for i, want := range []struct {
		v   string
		src Source
	}{{"process", SourceProcess}, {"dotenv", SourceDotEnv}, {"user", SourceUser}} {
		if c[i].Value != want.v || c[i].Source != want.src {
			t.Errorf("candidate %d = %+v; want %s from %s", i, c[i], want.v, want.src)
		}
	}
}

func TestEmptyProcessValueFallsThrough(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte("ENVX_EMPTY=from-dotenv\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stubDotEnv(t, path)
	stubPlatform(t, func(string) (string, Source, bool) { return "", SourceMissing, false })
	t.Setenv("ENVX_EMPTY", "")

	v, src, ok := Lookup("ENVX_EMPTY")
	if v != "from-dotenv" || src != SourceDotEnv || !ok {
		t.Fatalf("Lookup = %q, %s, %v; want the .env value", v, src, ok)
	}
}

func TestSummaryNeverShowsValues(t *testing.T) {
	const secret = "super-secret-value"
	t.Setenv("ENVX_SECRET", secret)
	stubDotEnv(t, filepath.Join(t.TempDir(), "missing.env"))
	stubPlatform(t, func(string) (string, Source, bool) { return "", SourceMissing, false })

	sum := Summary([]string{"ENVX_SECRET", "ENVX_MISSING"})
	b, err := json.Marshal(sum)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), secret) {
		t.Fatalf("summary leaked the value: %s", b)
	}
	if !strings.Contains(string(b), `"source":"process"`) || !strings.Contains(string(b), `"set":false`) {
		t.Fatalf("summary = %s", b)
	}
	if strings.Contains(sum[0].String(), secret) {
		t.Fatalf("Entry.String leaked the value: %s", sum[0])
	}
}
