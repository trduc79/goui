package main

import (
	"testing"
	"time"
)

func TestSizedTimeout(t *testing.T) {
	const (
		base  = 2 * time.Minute
		floor = 256 << 10
		limit = 30 * time.Minute
	)
	cases := []struct {
		name  string
		bytes int64
		want  time.Duration
	}{
		{"zero", 0, base},
		{"negative clamps to base", -1, base},
		{"small file is base plus a little", 512 << 10, base + 2*time.Second},
		{"ten MB", 10 << 20, base + time.Duration((10<<20)/floor)*time.Second},
		{"huge file is capped", 1 << 40, limit},
	}
	for _, c := range cases {
		if got := sizedTimeout(c.bytes); got != c.want {
			t.Errorf("%s: sizedTimeout(%d) = %s, want %s", c.name, c.bytes, got, c.want)
		}
	}
}

func TestWithSizedTimeout(t *testing.T) {
	// A big transfer raises the default deadline.
	c := remoteConn{timeout: 3 * time.Minute}
	got := c.withSizedTimeout(100 << 20).timeout
	if want := sizedTimeout(100 << 20); got != want {
		t.Errorf("big transfer: timeout = %s, want %s", got, want)
	}

	// A small transfer never lowers an already larger deadline.
	c = remoteConn{timeout: 20 * time.Minute}
	if got := c.withSizedTimeout(1 << 20).timeout; got != 20*time.Minute {
		t.Errorf("small transfer: timeout = %s, want 20m0s", got)
	}

	// An explicit -timeout (timeoutSet) is never overridden.
	c = remoteConn{timeout: 1 * time.Minute, timeoutSet: true}
	if got := c.withSizedTimeout(1 << 30).timeout; got != 1*time.Minute {
		t.Errorf("timeoutSet: timeout = %s, want 1m0s", got)
	}
}
