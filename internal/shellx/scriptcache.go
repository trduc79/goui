package shellx

import "sync"

// scriptCache keeps PowerShell scripts in memory, by hash, so the host can run a
// script again without sending it again (plan 6.6). It is memory only: nothing the
// host sent is written to disk, the audit log still holds hashes only, and a helper
// restart empties it (the host then sends the text once more).
type scriptCache struct {
	mu    sync.Mutex
	m     map[string]string
	order []string // oldest first
	size  int
}

const scriptCacheBytes = 2 << 20

func (c *scriptCache) get(hash string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.m[hash]
	if ok {
		c.touch(hash)
	}
	return s, ok
}

func (c *scriptCache) touch(hash string) {
	for i, h := range c.order {
		if h == hash {
			c.order = append(append(c.order[:i:i], c.order[i+1:]...), hash)
			return
		}
	}
}

func (c *scriptCache) put(hash, script string, max int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]string{}
	}
	if _, ok := c.m[hash]; ok {
		c.touch(hash)
		return
	}
	c.m[hash] = script
	c.order = append(c.order, hash)
	c.size += len(script)
	for len(c.order) > 1 && (len(c.order) > max || c.size > scriptCacheBytes) {
		old := c.order[0]
		c.order = c.order[1:]
		c.size -= len(c.m[old])
		delete(c.m, old)
	}
}
