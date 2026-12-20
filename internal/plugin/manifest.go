// Package plugin lets the helper drive other tools that live in the remote
// session (edgeai for Microsoft Edge is the first). A plugin is a manifest: which
// program to run, how to find or start its background hub, which of its commands
// the helper may run, and which extra commands are opt-in "capabilities" (eval,
// clone...). The helper enforces the manifest; it never trusts the host's
// command line. Manifests can be added as JSON files without changing goui.
package plugin

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Manifest describes one plugin.
type Manifest struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Exe says where the program is.
	Exe ExeSpec `json:"exe"`
	// Hub is optional: a background process the program talks to. The helper uses
	// it when it answers and starts it when it does not.
	Hub *HubSpec `json:"hub,omitempty"`
	// MaxOutput caps the bytes sent back over the screen link (default 64 KiB).
	MaxOutput int `json:"max_output,omitempty"`
	// BlockedFlags are long flag names (without --) refused everywhere; they are
	// lifted only by a capability that lists them in Unblock.
	BlockedFlags []string `json:"blocked_flags,omitempty"`
	// BlockedShort lists single letters refused as short flags, also inside
	// bundles such as -jy.
	BlockedShort string `json:"blocked_short,omitempty"`
	// ProfileFlag is the program's flag that picks which of several profiles a
	// command is for (edgeai: --use). The helper adds it, with the profile the host
	// asked for or the helper's default, to commands that do not already carry it.
	ProfileFlag string `json:"profile_flag,omitempty"`
	// NoProfile lists commands that never get the profile flag.
	NoProfile []string `json:"no_profile,omitempty"`
	// Commands are the commands allowed without any opt-in.
	Commands []Command `json:"commands"`
	// Capabilities are opt-in extras, enabled with the helper's -plugin-allow
	// <plugin>:<capability>.
	Capabilities map[string]Capability `json:"capabilities,omitempty"`
}

// ExeSpec locates the program. Paths may use $EXEDIR (goui's folder), ~ (home)
// and %VAR% (environment).
type ExeSpec struct {
	Env   string   `json:"env,omitempty"`   // environment variable holding the path
	Names []string `json:"names"`           // file names to look for, e.g. edgeai.exe
	Dirs  []string `json:"dirs,omitempty"`  // extra folders to look in
	OnPath bool    `json:"on_path,omitempty"` // also search PATH
}

// HubSpec finds and starts a plugin's hub.
type HubSpec struct {
	// StateDirEnv overrides StateDir when set (e.g. EDGEAI_STATE_DIR).
	StateDirEnv string `json:"state_dir_env,omitempty"`
	StateDir    string `json:"state_dir"`
	// StateFile is the file in the state folder that holds the hub's port.
	StateFile string `json:"state_file"`
	PortKey   string `json:"port_key"`
	// Start is the argument list that starts the hub, e.g. ["serve"].
	Start        []string `json:"start"`
	StartTimeout string   `json:"start_timeout,omitempty"`
	// Stop is the argument list that stops the hub cleanly (edgeai: ["stop"]). Empty
	// means the plugin cannot be restarted from the helper.
	Stop []string `json:"stop,omitempty"`
}

// Command allows one command word of the program.
type Command struct {
	Name string `json:"name"`
	// Subs, when set, limits the second word (when it is not a flag) to these.
	Subs []string `json:"subs,omitempty"`
	// RequireSub makes a second word from Subs mandatory.
	RequireSub bool `json:"require_sub,omitempty"`
	// Positional says the second word is free text (a search word, a name), so
	// Subs is not checked against it.
	Positional bool `json:"positional,omitempty"`
	// Except lists second words that are refused.
	Except []string `json:"except,omitempty"`
	// NeedsWord makes a second word (not a flag) mandatory.
	NeedsWord bool `json:"needs_word,omitempty"`
	// NoFlags refuses any flag.
	NoFlags bool `json:"no_flags,omitempty"`
	// OnlyFlags, when set, accepts only these long flags (value: takes a
	// value). It replaces the manifest's blocked-flag list for this command.
	OnlyFlags map[string]bool `json:"only_flags,omitempty"`
	// Deny lists second+third word pairs that are refused, e.g. "cache clear".
	Deny []string `json:"deny,omitempty"`
}

// Capability is an opt-in set of extra commands.
type Capability struct {
	Description string    `json:"description"`
	Risk        string    `json:"risk,omitempty"`
	Commands    []Command `json:"commands"`
}

// builtin holds the manifests that ship with goui.
var builtin = map[string]string{"edge": edgeManifest, "godisktalk": godisktalkManifest}

// Registry is the set of known plugins.
type Registry struct {
	byName map[string]*Manifest
	// Sources says where each manifest came from ("built in" or a file path).
	Sources map[string]string
}

// Get returns the plugin called name.
func (r *Registry) Get(name string) (*Manifest, error) {
	m, ok := r.byName[name]
	if !ok {
		return nil, fmt.Errorf("unknown plugin %q (known: %s)", name, strings.Join(r.Names(), ", "))
	}
	return m, nil
}

// Names lists the plugin names, sorted.
func (r *Registry) Names() []string {
	var out []string
	for n := range r.byName {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Load builds the registry: the built-in manifests, then every *.json file in the
// given folders (a file with the same name replaces the built-in one). A broken
// file is reported in the returned problems and skipped.
func Load(dirs ...string) (*Registry, []string) {
	r := &Registry{byName: map[string]*Manifest{}, Sources: map[string]string{}}
	var problems []string
	for name, text := range builtin {
		var m Manifest
		if err := json.Unmarshal([]byte(text), &m); err != nil {
			problems = append(problems, fmt.Sprintf("built-in %s: %v", name, err))
			continue
		}
		r.byName[m.Name] = &m
		r.Sources[m.Name] = "built in"
	}
	for _, dir := range dirs {
		files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s: %v", f, err))
				continue
			}
			var m Manifest
			if err := json.Unmarshal(b, &m); err != nil {
				problems = append(problems, fmt.Sprintf("%s: %v", f, err))
				continue
			}
			if err := m.Validate(); err != nil {
				problems = append(problems, fmt.Sprintf("%s: %v", f, err))
				continue
			}
			r.byName[m.Name] = &m
			r.Sources[m.Name] = f
		}
	}
	return r, problems
}

// Validate checks a manifest is usable.
func (m *Manifest) Validate() error {
	if m.Name == "" || strings.ContainsAny(m.Name, " :/\\") {
		return fmt.Errorf("bad plugin name %q", m.Name)
	}
	if len(m.Exe.Names) == 0 && m.Exe.Env == "" {
		return fmt.Errorf("plugin %s: exe needs names or env", m.Name)
	}
	if len(m.Commands) == 0 && len(m.Capabilities) == 0 {
		return fmt.Errorf("plugin %s allows no commands", m.Name)
	}
	if m.Hub != nil && (m.Hub.StateFile == "" || m.Hub.PortKey == "" || len(m.Hub.Start) == 0) {
		return fmt.Errorf("plugin %s: hub needs state_file, port_key and start", m.Name)
	}
	return nil
}

// DefaultDirs are the folders searched for extra manifests: plugins next to the
// goui executable and ~/goui/plugins.
func DefaultDirs() []string {
	var dirs []string
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Join(filepath.Dir(exe), "plugins"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, "goui", "plugins"))
	}
	return dirs
}
