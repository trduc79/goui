package plugin

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestBlocklist(t *testing.T) {
	t.Setenv("GOUI_PLUGIN_BLOCKLIST", filepath.Join(t.TempDir(), "disabled.json"))
	m := &Manifest{Name: "edge"}
	if m.Disabled() {
		t.Fatal("disabled with no blocklist")
	}
	if err := SetDisabled("edge", true); err != nil {
		t.Fatal(err)
	}
	if !m.Disabled() {
		t.Fatal("edge should be disabled")
	}
	if b, err := os.ReadFile(BlocklistPath()); err != nil || !strings.Contains(string(b), "edge") {
		t.Fatalf("blocklist file = %q, %v", b, err)
	}
	if err := SetDisabled("edge", false); err != nil {
		t.Fatal(err)
	}
	if m.Disabled() {
		t.Fatal("edge should be enabled again")
	}
	if names, err := LoadBlocklist(); err != nil || len(names) != 0 {
		t.Fatalf("blocklist = %v, %v", names, err)
	}
}

func TestDisabledPluginRefusesToRun(t *testing.T) {
	t.Setenv("GOUI_PLUGIN_BLOCKLIST", filepath.Join(t.TempDir(), "disabled.json"))
	m := &Manifest{Name: "edge"}
	if err := SetDisabled("edge", true); err != nil {
		t.Fatal(err)
	}
	_, err := m.Run(context.Background(), "cmd", []string{"status"}, RunOptions{})
	if err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("run = %v", err)
	}
}

func TestBlocklistPreservesOtherNames(t *testing.T) {
	// The folder does not exist yet: SetDisabled must create it.
	t.Setenv("GOUI_PLUGIN_BLOCKLIST", filepath.Join(t.TempDir(), "sub", "disabled.json"))
	if err := SetDisabled("edge", true); err != nil {
		t.Fatal(err)
	}
	if err := SetDisabled("godisktalk", true); err != nil {
		t.Fatal(err)
	}
	if err := SetDisabled("edge", false); err != nil {
		t.Fatal(err)
	}
	names, err := LoadBlocklist()
	if err != nil || len(names) != 1 || !names["godisktalk"] {
		t.Fatalf("names = %v, %v", names, err)
	}
}

func TestBlocklistConcurrentWriters(t *testing.T) {
	t.Setenv("GOUI_PLUGIN_BLOCKLIST", filepath.Join(t.TempDir(), "disabled.json"))
	var wg sync.WaitGroup
	for _, n := range []string{"a", "b", "c", "d"} {
		wg.Add(1)
		go func(n string) {
			defer wg.Done()
			if err := SetDisabled(n, true); err != nil {
				t.Errorf("set %s: %v", n, err)
			}
		}(n)
	}
	wg.Wait()
	names, err := LoadBlocklist()
	if err != nil || len(names) != 4 {
		t.Fatalf("names = %v, %v", names, err)
	}
}

func TestCorruptBlocklistDoesNotDisable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "disabled.json")
	t.Setenv("GOUI_PLUGIN_BLOCKLIST", path)
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if (&Manifest{Name: "edge"}).Disabled() {
		t.Fatal("a corrupt blocklist must not disable plugins")
	}
	if _, err := LoadBlocklist(); err == nil {
		t.Fatal("expected a parse error")
	}
	if err := SetDisabled("edge", true); err == nil {
		t.Fatal("expected SetDisabled to refuse a corrupt blocklist")
	}
}
