package rdpbridge

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// The wake sequence: a short series of F13-F24 keys the helper registers as
// system-wide hotkeys and the host posts to the remote desktop client, so the
// host can reach a helper that does not have the keyboard focus. The sequence
// is not a secret.

const (
	vkF13 = 0x7C
	vkF24 = 0x87

	// DefaultWakeKeys is the helper's -wake-keys default.
	DefaultWakeKeys = "F15,F16"
	// WakeKeysOff switches the sequence off.
	WakeKeysOff = "off"
	// WakeWithin is how long the whole sequence may take.
	WakeWithin = 3 * time.Second

	maxWakeKeys = 4
)

// ParseWakeKeys reads a comma list of one to four keys F13 to F24, in the
// order they are pressed. "off" gives no keys.
func ParseWakeKeys(s string) ([]uint16, error) {
	s = strings.TrimSpace(s)
	if strings.EqualFold(s, WakeKeysOff) {
		return nil, nil
	}
	parts := strings.Split(s, ",")
	if len(parts) > maxWakeKeys {
		return nil, fmt.Errorf("at most %d wake keys, got %d", maxWakeKeys, len(parts))
	}
	var keys []uint16
	for _, p := range parts {
		p = strings.ToUpper(strings.TrimSpace(p))
		var n int
		if _, err := fmt.Sscanf(p, "F%d", &n); err != nil || n < 13 || n > 24 || p != fmt.Sprintf("F%d", n) {
			return nil, fmt.Errorf("wake key %q: want F13 to F24, or %q", p, WakeKeysOff)
		}
		keys = append(keys, uint16(vkF13+n-13))
	}
	return keys, nil
}

// WakeKeyName is the name of a wake key, such as "F15".
func WakeKeyName(vk uint16) string {
	if !IsWakeKey(vk) {
		return fmt.Sprintf("vk 0x%02x", vk)
	}
	return fmt.Sprintf("F%d", int(vk)-vkF13+13)
}

// IsWakeKey reports whether vk is one of F13 to F24, the only keys a wake
// sequence may hold.
func IsWakeKey(vk uint16) bool { return vk >= vkF13 && vk <= vkF24 }

// WakeStatus is the helper's answer to ExecWakeStats.
type WakeStatus struct {
	Keys       []string `json:"keys"`
	Registered bool     `json:"registered"`
	Hits       int      `json:"hits"`      // single hotkey presses seen
	Sequences  int      `json:"sequences"` // whole sequences, in order and in time
	Error      string   `json:"error,omitempty"`
}

type wakeHit struct {
	vk uint16
	at time.Time
}

// WakeCounter matches hotkey presses against the wake sequence and counts
// them. It is safe for concurrent use.
type WakeCounter struct {
	mu         sync.Mutex
	keys       []uint16
	within     time.Duration
	recent     []wakeHit // at most len(keys), oldest first
	hits, seqs int
	registered bool
	problem    string
}

// NewWakeCounter counts the sequence keys, completed within the given time.
func NewWakeCounter(keys []uint16, within time.Duration) *WakeCounter {
	return &WakeCounter{keys: append([]uint16(nil), keys...), within: within}
}

// Hit records one press at the given time and reports whether it completed the
// sequence. The last len(keys) presses must be the sequence, in order, no more
// than within apart from first to last.
func (c *WakeCounter) Hit(vk uint16, at time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hits++
	n := len(c.keys)
	if n == 0 {
		return false
	}
	c.recent = append(c.recent, wakeHit{vk, at})
	if len(c.recent) > n {
		c.recent = c.recent[len(c.recent)-n:]
	}
	if len(c.recent) < n || at.Sub(c.recent[0].at) > c.within {
		return false
	}
	for i, h := range c.recent {
		if h.vk != c.keys[i] {
			return false
		}
	}
	c.recent = c.recent[:0] // a press belongs to one sequence only
	c.seqs++
	return true
}

// SetRegistered records whether the hotkeys are registered, and why not.
func (c *WakeCounter) SetRegistered(ok bool, problem string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.registered, c.problem = ok, problem
}

// Status is the current count.
func (c *WakeCounter) Status() WakeStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := WakeStatus{Keys: []string{}, Registered: c.registered, Hits: c.hits, Sequences: c.seqs, Error: c.problem}
	for _, k := range c.keys {
		s.Keys = append(s.Keys, WakeKeyName(k))
	}
	return s
}
