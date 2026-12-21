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
)

// The blocklist is the operator's "off" switch for a plugin: a small JSON file
// naming disabled plugins. Manifests are never edited, so enabling a plugin
// again is just removing its name.

// blocklistMu serializes read-modify-write of the file inside this process.
var blocklistMu sync.Mutex

// BlocklistPath is $GOUI_PLUGIN_BLOCKLIST, or <home>\goui\plugins-disabled.json.
func BlocklistPath() string {
	if p := strings.TrimSpace(os.Getenv("GOUI_PLUGIN_BLOCKLIST")); p != "" {
		return p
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
	unlock, err := lockBlocklist(path)
	if err != nil {
		return err
	}
	defer unlock()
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
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// lockBlocklist takes an exclusive lock file beside the blocklist so two goui
// processes cannot lose each other's updates. A lock older than a minute is
// assumed to be left by a crashed process and is removed.
func lockBlocklist(path string) (func(), error) {
	lock := path + ".lock"
	deadline := time.Now().Add(2 * time.Second)
	for {
		f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			f.Close()
			return func() { os.Remove(lock) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if st, serr := os.Stat(lock); serr == nil && time.Since(st.ModTime()) > time.Minute {
			os.Remove(lock) // a crashed holder
			continue
		}
		if time.Now().After(deadline) {
			return nil, errors.New("the plugin blocklist is locked by another process")
		}
		time.Sleep(20 * time.Millisecond)
	}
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
