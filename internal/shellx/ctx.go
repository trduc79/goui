package shellx

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"goui/internal/shellreq"
)

// The context holds what the host would otherwise send with every call:
// subscription, resource group, data factory... (so "pipeline list" is a dozen
// bytes instead of eighty), and the short ids the helper handed out, so a later
// "#a1b2c3d4" can be turned back into the full run id.

const maxShortIDs = 5000

var (
	ctxKeyRe   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,23}$`)
	ctxValueRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _.()/+:,-]{0,127}$`)
	shortIDRe  = regexp.MustCompile(`^#[0-9a-fA-F]{4,32}$`)
	refRe      = regexp.MustCompile(`^@([a-z][a-z0-9_]{0,23})$`)
)

type ctxStore struct {
	mu    sync.Mutex
	path  string // "" keeps everything in memory
	vals  map[string]string
	ids   map[string]string // short hex (no "#") -> full id, lower case with dashes
	order []string          // short keys, oldest first
	dirty bool
}

type ctxFile struct {
	Vals map[string]string `json:"vals"`
	IDs  [][2]string       `json:"ids"`
}

func newCtxStore(path string) *ctxStore {
	c := &ctxStore{path: path, vals: map[string]string{}, ids: map[string]string{}}
	if path == "" {
		return c
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return c
	}
	var f ctxFile
	if json.Unmarshal(b, &f) != nil {
		return c
	}
	for k, v := range f.Vals {
		if ctxKeyRe.MatchString(k) && ctxValueRe.MatchString(v) {
			c.vals[k] = v
		}
	}
	for _, p := range f.IDs {
		if _, dup := c.ids[p[0]]; !dup && shortIDRe.MatchString("#"+p[0]) && guidRe.MatchString(p[1]) {
			c.ids[p[0]] = p[1]
			c.order = append(c.order, p[0])
		}
	}
	return c
}

// save writes the store if it changed. Callers hold no lock.
func (c *ctxStore) save() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.path == "" || !c.dirty {
		return
	}
	f := ctxFile{Vals: c.vals, IDs: make([][2]string, 0, len(c.order))}
	for _, k := range c.order {
		f.IDs = append(f.IDs, [2]string{k, c.ids[k]})
	}
	b, err := json.Marshal(f)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o700); err != nil {
		return
	}
	tmp := c.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil && os.Rename(tmp, c.path) == nil {
		c.dirty = false
	}
}

// CheckCtxKV reports why context values may not be stored, or nil. The host uses it
// to refuse a bad value before anything is typed; the helper checks again.
func CheckCtxKV(kv map[string]string) error {
	for k, v := range kv {
		if !ctxKeyRe.MatchString(k) {
			return fmt.Errorf("ctx key %q: use lower-case letters, digits and _ (at most 24)", k)
		}
		if !ctxValueRe.MatchString(v) {
			return fmt.Errorf("ctx %s: value has a character that is not allowed (letters, digits, space and _ . ( ) / + : , - only; at most 128)", k)
		}
	}
	return nil
}

// Set checks and stores context values.
func (c *ctxStore) Set(kv map[string]string) error {
	if err := CheckCtxKV(kv); err != nil {
		return err
	}
	c.mu.Lock()
	for k, v := range kv {
		c.vals[k] = v
	}
	c.dirty = true
	c.mu.Unlock()
	c.save()
	return nil
}

// Unset removes keys; an unknown key is not an error.
func (c *ctxStore) Unset(keys []string) {
	c.mu.Lock()
	for _, k := range keys {
		delete(c.vals, k)
	}
	c.dirty = true
	c.mu.Unlock()
	c.save()
}

// Get returns one value.
func (c *ctxStore) Get(k string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.vals[k]
	return v, ok
}

// Table lists the values, well-known keys first.
func (c *ctxStore) Table() *Table {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &Table{Cols: []string{"key", "value"}, Rows: [][]any{}}
	done := map[string]bool{}
	for _, k := range shellreq.CtxKeys {
		if v, ok := c.vals[k]; ok {
			t.Rows = append(t.Rows, []any{k, v})
			done[k] = true
		}
	}
	var rest []string
	for k := range c.vals {
		if !done[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	for _, k := range rest {
		t.Rows = append(t.Rows, []any{k, c.vals[k]})
	}
	t.Rows = append(t.Rows, []any{"ids", fmt.Sprintf("%d remembered", len(c.ids))})
	return t
}

// Short returns the short id ("#" and 8 hex characters; more when two ids would
// collide) for a GUID, and remembers the pair.
func (c *ctxStore) Short(full string) string {
	full = strings.ToLower(full)
	hexID := strings.ReplaceAll(full, "-", "")
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, n := range []int{8, 12, 16, 32} {
		key := hexID[:n]
		have, taken := c.ids[key]
		if taken && have != full {
			continue
		}
		if !taken {
			c.ids[key] = full
			c.order = append(c.order, key)
			c.dirty = true
			for len(c.order) > maxShortIDs {
				delete(c.ids, c.order[0])
				c.order = c.order[1:]
			}
		}
		return "#" + key
	}
	return full
}

// expandID turns "#a1b2c3d4" (or any longer prefix of the id) back into the full
// id the helper saw.
func (c *ctxStore) expandID(tok string) (string, error) {
	key := strings.ToLower(tok[1:])
	c.mu.Lock()
	defer c.mu.Unlock()
	if full, ok := c.ids[key]; ok {
		return full, nil
	}
	var found string
	for _, full := range c.ids {
		if strings.HasPrefix(strings.ReplaceAll(full, "-", ""), key) {
			if found != "" && found != full {
				return "", fmt.Errorf("%s matches more than one id: give more characters", tok)
			}
			found = full
		}
	}
	if found == "" {
		return "", fmt.Errorf("%s is not an id this helper has seen (give the full id)", tok)
	}
	return found, nil
}

// errCtxMissing is wrapped by Resolve for an "@name" that has no value.
var errCtxMissing = errors.New("context value not set")

// Resolve replaces "@name" with the context value and "#shortid" with the full id,
// in a whole word or after "=" in a flag (--run-id=#a1b2c3d4). A word that starts
// with "@" but has no value is an error, so an az "@file" argument can never pass
// through.
func (c *ctxStore) Resolve(tokens []string) ([]string, error) {
	out := make([]string, len(tokens))
	for i, tok := range tokens {
		prefix, val := "", tok
		if strings.HasPrefix(tok, "-") {
			if j := strings.IndexByte(tok, '='); j >= 0 {
				prefix, val = tok[:j+1], tok[j+1:]
			}
		}
		// A JMESPath query may start with "@" (the current node): leave it alone.
		if prefix == "--query=" || (i > 0 && tokens[i-1] == "--query") {
			out[i] = tok
			continue
		}
		switch {
		case refRe.MatchString(val):
			name := val[1:]
			v, ok := c.Get(name)
			if !ok {
				return nil, fmt.Errorf("%w: @%s (set it with: goui remote ctx set %s=<value>)", errCtxMissing, name, name)
			}
			val = v
		case strings.HasPrefix(val, "@"):
			return nil, fmt.Errorf("%q: arguments that start with @ are only context values (letters, digits, _)", val)
		case shortIDRe.MatchString(val):
			full, err := c.expandID(val)
			if err != nil {
				return nil, err
			}
			val = full
		}
		out[i] = prefix + val
	}
	return out, nil
}
