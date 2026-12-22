package main

import (
	"strings"
	"testing"
	"time"
)

func TestEnvDuration(t *testing.T) {
	const n = "GOUI_TEST_DURATION"
	for v, want := range map[string]time.Duration{"": 30 * time.Second, "45s": 45 * time.Second, "2m": 2 * time.Minute, "0": 0, "junk": 30 * time.Second, "-5s": 30 * time.Second} {
		t.Setenv(n, v)
		if got := envDuration(n, 30*time.Second); got != want {
			t.Errorf("%q: got %v, want %v", v, got, want)
		}
	}
}

func TestEnvBool(t *testing.T) {
	const n = "GOUI_TEST_BOOL"
	for v, want := range map[string]bool{"": false, "1": true, "TRUE": true, " yes ": true, "on": true, "0": false, "no": false, "junk": false} {
		t.Setenv(n, v)
		if got := envBool(n); got != want {
			t.Errorf("%q: got %v, want %v", v, got, want)
		}
	}
}

func TestLenientFamilies(t *testing.T) {
	fams, bad := lenientFamilies("az, nope,PS,az,adf")
	if strings.Join(fams, ",") != "az,ps" || len(bad) != 2 {
		t.Errorf("fams = %v, bad = %v", fams, bad)
	}
}
