package remotedesktop

import (
	"reflect"
	"strings"
	"testing"
)

func TestValidateComputer(t *testing.T) {
	if got, err := validateComputer("  desk.example.com "); err != nil || got != "desk.example.com" {
		t.Fatalf("got %q err=%v", got, err)
	}
	for _, bad := range []string{"", "   ", "host\nname", "host\x00"} {
		if _, err := validateComputer(bad); err == nil {
			t.Fatalf("validateComputer(%q) expected error", bad)
		}
	}
}

func TestSessionHost(t *testing.T) {
	cases := []struct {
		title string
		host  string
		ok    bool
	}{
		{"desk.example.com - Remote Desktop Connection", "desk.example.com", true},
		{"  desk.example.test - Remote Desktop Connection  ", "desk.example.test", true},
		{"Remote Desktop Connection", "", false},
		{" - Remote Desktop Connection", "", false},
		{"RemoteApp", "", false},
		{"Credentials", "", false},
	}
	for _, c := range cases {
		host, ok := sessionHost(c.title)
		if host != c.host || ok != c.ok {
			t.Errorf("sessionHost(%q) = (%q, %v), want (%q, %v)", c.title, host, ok, c.host, c.ok)
		}
	}
}

func TestCleanText(t *testing.T) {
	cases := map[string]string{
		"&Connect":        "Connect",
		"Co&nnect":        "Connect",
		"Prin&ters":       "Printers",
		"Save && quit":    "Save & quit",
		"  &Options <<  ": "Options <<",
		"&Computer:":      "Computer:",
		"":                "",
	}
	for in, want := range cases {
		if got := cleanText(in); got != want {
			t.Errorf("cleanText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSameComputer(t *testing.T) {
	if !sameComputer(" Desk.Example.Test ", "desk.example.test") {
		t.Fatal("expected case and whitespace insensitive match")
	}
	if sameComputer("desk.example.com", "other.example.com") {
		t.Fatal("different hosts must not match")
	}
}

func TestPromptText(t *testing.T) {
	parts := []string{"", "The identity cannot be verified.", "&Yes", "The identity cannot be verified.", strings.Repeat("x", 301), "Do you want to connect?"}
	want := "The identity cannot be verified. Yes Do you want to connect?"
	if got := promptText(parts, 8); got != want {
		t.Fatalf("promptText = %q, want %q", got, want)
	}
	if got := promptText([]string{"a", "b", "c"}, 2); got != "a b" {
		t.Fatalf("cap not applied: %q", got)
	}
}

func TestAddUnique(t *testing.T) {
	got := addUnique(nil, "Connect")
	got = addUnique(got, "Connect")
	got = addUnique(got, "")
	got = addUnique(got, "Cancel")
	if !reflect.DeepEqual(got, []string{"Connect", "Cancel"}) {
		t.Fatalf("addUnique = %v", got)
	}
}
