//go:build windows

package main

import (
	"context"
	"fmt"
	"testing"

	"goui/internal/rdpbridge"
)

// The hub sends a command again only when that cannot run it twice.
func TestMayResend(t *testing.T) {
	unwritten := &rdpbridge.NotSentError{Err: context.DeadlineExceeded}
	written := &rdpbridge.NotSentError{Err: fmt.Errorf("%w: %w", rdpbridge.ErrSendAbandoned, context.DeadlineExceeded)}
	for _, c := range []struct {
		name              string
		err               error
		reused, keepAlive bool
		want              bool
	}{
		{"nothing written", unwritten, true, false, true},
		{"written", written, true, false, false},
		{"written ping", written, true, true, true},
		{"new session", unwritten, false, false, false},
		{"other error", context.DeadlineExceeded, true, false, false},
	} {
		if got := mayResend(c.err, c.reused, c.keepAlive, rdpbridge.ExecType); got != c.want {
			t.Errorf("%s: mayResend = %v, want %v", c.name, got, c.want)
		}
	}
}
