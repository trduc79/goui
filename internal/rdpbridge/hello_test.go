package rdpbridge

import "testing"

func TestNextHelloAlwaysChanges(t *testing.T) {
	prev := ""
	seen := map[string]bool{}
	for range 2000 {
		h := nextHello(prev)
		if h == prev || h == "" {
			t.Fatalf("%q after %q", h, prev)
		}
		prev, seen[h] = h, true
	}
	if len(seen) != len(hellos) {
		t.Errorf("%d of %d greetings came up", len(seen), len(hellos))
	}
}
