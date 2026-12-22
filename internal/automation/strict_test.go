//go:build windows

package automation

import "testing"

func TestStrictOn(t *testing.T) {
	for v, want := range map[string]bool{
		"": false, "0": false, "no": false, "off": false,
		"1": true, "true": true, " YES ": true, "on": true,
	} {
		if got := strictOn(v); got != want {
			t.Errorf("strictOn(%q) = %v, want %v", v, got, want)
		}
	}
}
