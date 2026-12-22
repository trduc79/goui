//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseVersionBuild(t *testing.T) {
	for _, c := range []struct {
		in, want string
		ok       bool
	}{
		{"goui 0.1.0 (32c050b2) windows/amd64 go1.24.0\r\n", "32c050b2", true},
		{"goui 0.1.0 (abcd1234+local) windows/amd64 go1.24.0", "abcd1234+local", true},
		{"goui 0.1.0", "", false},
		{"goui 0.1.0 () windows/amd64", "", false},
		{"edgeai 2.0 (1234)", "", false},
		{"", "", false},
	} {
		got, ok := parseVersionBuild(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("parseVersionBuild(%q) = %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

// TestHelperNote: a note only when the builds are known and differ, and it
// names both ways to update.
func TestHelperNote(t *testing.T) {
	for _, c := range []struct{ helper, own string }{
		{"", "32c050b2"},         // an older hub reports nothing
		{"32c050b2", "32c050b2"}, // the same build
		{"32c050b2", "unknown"},  // this goui has no version control stamp
	} {
		if n := helperNote(c.helper, c.own); n != "" {
			t.Errorf("helperNote(%q, %q) = %q, want none", c.helper, c.own, n)
		}
	}
	for _, helper := range []string{helperUnreported, "d0b3a77e"} {
		n := helperNote(helper, "32c050b2")
		for _, want := range []string{"32c050b2", "goui remote update", "goui_remote_update"} {
			if !strings.Contains(n, want) {
				t.Errorf("helperNote(%q) = %q, want it to name %q", helper, n, want)
			}
		}
	}
	if n := helperNote("d0b3a77e", "32c050b2"); !strings.Contains(n, "d0b3a77e") {
		t.Errorf("the note should name the helper's build: %q", n)
	}
}

func TestWithHelperNote(t *testing.T) {
	base := errors.New("the helper does not serve shell commands")
	if err := withHelperNote(base, ""); err != base {
		t.Errorf("no note: %v, want the error as it was", err)
	}
	err := withHelperNote(base, "the helper runs an older goui build")
	if !errors.Is(err, base) || !strings.Contains(err.Error(), "older goui build") {
		t.Errorf("with a note: %v", err)
	}
}

func TestUpdateCheckLine(t *testing.T) {
	if l := updateCheckLine("32c050b2", "32c050b2"); !strings.Contains(l, "the same build") {
		t.Errorf("same: %q", l)
	}
	if l := updateCheckLine(helperUnreported, "32c050b2"); !strings.Contains(l, "older") || !strings.Contains(l, "goui remote update") {
		t.Errorf("unreported: %q", l)
	}
	if l := updateCheckLine("d0b3a77e", "32c050b2"); !strings.Contains(l, "d0b3a77e") || !strings.Contains(l, "32c050b2") {
		t.Errorf("differ: %q", l)
	}
}

// TestRemoteUpdateRefusesBeforeConnecting: wrong options are refused before
// anything reaches the session.
func TestRemoteUpdateRefusesBeforeConnecting(t *testing.T) {
	t.Setenv("GOUI_REMOTE_INPUT", "")
	t.Setenv("GOUI_DISK_DIR", "")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-target", "bogus"}, "-target"},
		{nil, "GOUI_DISK_DIR"},
		{[]string{"goui.exe"}, "GOUI_DISK_DIR"},
		{[]string{"-target", "plugin:edge", "-check"}, "-check compares goui builds"},
		{[]string{"-target", "plugin:edge"}, "give the file"},
		{[]string{"a.exe", "b.exe"}, "usage: goui remote update"},
	} {
		err := cmdRemoteShell("update", append([]string{"-stats=false"}, c.args...))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("remote update %v: %v, want %q", c.args, err, c.want)
		}
	}
}

// TestFileBuildRefusesAnotherProgram: only a file that answers "version" like
// goui is installed as the helper.
func TestFileBuildRefusesAnotherProgram(t *testing.T) {
	where := filepath.Join(os.Getenv("SystemRoot"), "System32", "where.exe")
	if _, err := os.Stat(where); err != nil {
		t.Skip("where.exe not found")
	}
	if b, err := fileBuild(where); err == nil {
		t.Fatalf("fileBuild(where.exe) = %q, want a refusal", b)
	}
	// The same refusal comes before the command reaches the session.
	t.Setenv("GOUI_REMOTE_INPUT", "")
	err := cmdRemoteShell("update", []string{"-stats=false", "-disk-dir", t.TempDir(), where})
	if err == nil || !strings.Contains(err.Error(), "does not answer") {
		t.Fatalf("remote update where.exe: %v, want a refusal", err)
	}
}
