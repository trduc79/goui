package dotenv

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParse(t *testing.T) {
	got := Parse("\ufeff# comment\n\nGOUI_A=1\nexport GOUI_B = \"two words\"\nGOUI_C='x'\nnovalue\nGOUI_D=a=b\n")
	want := map[string]string{"GOUI_A": "1", "GOUI_B": "two words", "GOUI_C": "x", "GOUI_D": "a=b"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestLoadFileRules(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".env")
	os.WriteFile(p, []byte("GOUI_TEST_NEW=v1\nGOUI_TEST_SET=from-file\nPATH=evil\nOTHER_X=1\nEDGEAI_TEST_NEW=v2\n"), 0o600)
	t.Setenv("GOUI_TEST_SET", "already")
	os.Unsetenv("GOUI_TEST_NEW")
	os.Unsetenv("EDGEAI_TEST_NEW")
	defer os.Unsetenv("GOUI_TEST_NEW")
	defer os.Unsetenv("EDGEAI_TEST_NEW")
	names := LoadFile(p)
	if len(names) != 2 {
		t.Fatalf("set %v", names)
	}
	if os.Getenv("GOUI_TEST_NEW") != "v1" || os.Getenv("EDGEAI_TEST_NEW") != "v2" {
		t.Error("allowed variables not set")
	}
	if os.Getenv("GOUI_TEST_SET") != "already" {
		t.Error("an existing variable was overridden")
	}
	if os.Getenv("OTHER_X") != "" || os.Getenv("PATH") == "evil" {
		t.Error("a name outside GOUI_/EDGEAI_ was set")
	}
	if LoadFile(filepath.Join(dir, "missing.env")) != nil {
		t.Error("missing file should load nothing")
	}
}
