package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"goui/internal/envx"
	"goui/internal/filelock"
)

// The blocklist is the operator's "off" switch for a plugin: a small JSON file
// naming disabled plugins. Manifests are never edited, so enabling a plugin
// again is just removing its name.

// blocklistMu serializes read-modify-write of the file inside this process.
var blocklistMu sync.Mutex

// BlocklistPath is $GOUI_PLUGIN_BLOCKLIST, or <home>\goui\plugins-disabled.json.
func BlocklistPath() string {
	if v, _, ok := envx.Lookup("GOUI_PLUGIN_BLOCKLIST"); ok {
		if p := strings.TrimSpace(v); p != "" {
			return p
		}
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.TempDir()
	}
	return filepath.Join(home, "goui", "plugins-disabled.json")
}

// LoadBlocklist returns the disabled plugin names. A missing file means none.
func LoadBlocklist() (map[string]bool, error) {
	b, err := os.ReadFile(BlocklistPath())
	if errors.Is(err, os.ErrNotExist) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	if err := json.Unmarshal(b, &names); err != nil {
		return nil, fmt.Errorf("blocklist %s: %w", BlocklistPath(), err)
	}
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[n] = true
	}
	return out, nil
}

// SetDisabled adds or removes name in the blocklist and saves it atomically.
func SetDisabled(name string, disabled bool) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("plugin name is required")
	}
	path := BlocklistPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	blocklistMu.Lock()
	defer blocklistMu.Unlock()
	lock, err := filelock.Acquire(path+".lock", 2*time.Second)
	if err != nil {
		return err
	}
	defer lock.Release()
	names, err := LoadBlocklist()
	if err != nil {
		return err
	}
	if disabled {
		names[name] = true
	} else {
		delete(names, name)
	}
	list := make([]string, 0, len(names))
	for n := range names {
		list = append(list, n)
	}
	sort.Strings(list)
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "blocklist-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil { // a crash must not leave an empty blocklist
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := renameRetry(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// renameRetry renames over path, retrying briefly: on Windows a reader that
// has the file open without FILE_SHARE_DELETE blocks the rename until it
// closes.
func renameRetry(tmp, path string) error {
	var err error
	for i := 0; i < 20; i++ {
		if err = os.Rename(tmp, path); err == nil {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return err
}

// blocklistWarn makes an unreadable blocklist warn once, not once per command.
var blocklistWarn sync.Once

// Disabled reports whether the operator disabled this plugin. An unreadable
// blocklist counts as not disabled - a broken file must not silently turn the
// plugins off - but it is warned about once.
func (m *Manifest) Disabled() bool {
	names, err := LoadBlocklist()
	if err != nil {
		blocklistWarn.Do(func() {
			fmt.Fprintf(os.Stderr, "goui: ignoring the plugin blocklist: %v\n", err)
		})
		return false
	}
	return names[m.Name]
}
