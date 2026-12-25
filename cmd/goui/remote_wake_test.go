//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"goui/internal/rdpbridge"
)

func TestWakeStatsOp(t *testing.T) {
	old := helperWake
	defer func() { helperWake = old }()
	keys, err := rdpbridge.ParseWakeKeys(rdpbridge.DefaultWakeKeys)
	if err != nil {
		t.Fatal(err)
	}
	helperWake = rdpbridge.NewWakeCounter(keys, rdpbridge.WakeWithin)
	data, err := helperExecutor().Call(context.Background(), rdpbridge.ExecWakeStats, "")
	if err != nil {
		t.Fatal(err)
	}
	var s rdpbridge.WakeStatus
	if err := json.Unmarshal(data, &s); err != nil || strings.Join(s.Keys, ",") != rdpbridge.DefaultWakeKeys || s.Registered {
		t.Fatalf("status %s, %v", data, err)
	}
}

func TestWakeVerdict(t *testing.T) {
	for want, got := range map[string]string{
		"delivered":                      wakeVerdict(2, 1, nil),
		"delivered, took the foreground": wakeVerdict(2, 1, rdpbridge.ErrWakeTookFront),
		"partial":                        wakeVerdict(1, 0, nil),
		"not sent":                       wakeVerdict(0, 0, errors.New("x")),
		"not delivered":                  wakeVerdict(0, 0, nil),
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
