//go:build windows

package appwin

import (
	"errors"
	"testing"
)

func TestPreferStopsAtFirstSuccess(t *testing.T) {
	var ran []string
	step := func(name string, err error) Step {
		return Step{Method: name, Run: func() error { ran = append(ran, name); return err }}
	}
	method, err := Prefer(step("uia", errors.New("no pattern")), step("posted", nil), step("foreground", nil))
	if err != nil || method != "posted" {
		t.Fatalf("method=%q err=%v", method, err)
	}
	if len(ran) != 2 || ran[0] != "uia" || ran[1] != "posted" {
		t.Fatalf("ran = %v", ran)
	}
}

func TestPreferAllFail(t *testing.T) {
	first := errors.New("first")
	method, err := Prefer(
		Step{Method: "uia", Run: func() error { return first }},
		Step{Method: "posted", Run: func() error { return errors.New("second") }},
	)
	if method != "" || !errors.Is(err, first) {
		t.Fatalf("method=%q err=%v", method, err)
	}
	if _, err := Prefer(); err == nil {
		t.Fatal("expected error for empty plan")
	}
}
