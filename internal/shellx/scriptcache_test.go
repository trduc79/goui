package shellx

import (
	"strings"
	"testing"
)

func TestScriptCacheEvictsOldest(t *testing.T) {
	var c scriptCache
	for _, h := range []string{"a", "b", "c"} {
		c.put(h, "script "+h, 2)
	}
	if _, ok := c.get("a"); ok {
		t.Error("a should have been evicted")
	}
	if _, ok := c.get("b"); !ok {
		t.Error("b is gone")
	}
	c.put("d", "script d", 2) // b was just used, so c goes
	if _, ok := c.get("c"); ok {
		t.Error("c should have been evicted")
	}
	if _, ok := c.get("b"); !ok {
		t.Error("b was evicted although it was used last")
	}
	big := strings.Repeat("x", scriptCacheBytes/2+1)
	c.put("e", big, 10)
	c.put("f", big, 10)
	if c.size > scriptCacheBytes {
		t.Errorf("size %d over the cap", c.size)
	}
}
