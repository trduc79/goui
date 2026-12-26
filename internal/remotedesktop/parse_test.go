package remotedesktop

import (
	"os"
	"path/filepath"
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

func TestResolveRDPFile(t *testing.T) {
	dir := t.TempDir()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "session.rdp")
	if err := os.WriteFile(path, []byte("rdp"), 0o600); err != nil {
		t.Fatal(err)
	}
	abs, display, err := resolveRDPFile(path)
	if err != nil || abs != path {
		t.Fatalf("resolveRDPFile = %q, %q, %v", abs, display, err)
	}
	empty := filepath.Join(dir, "empty.rdp")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{empty, filepath.Join(dir, "session.txt"), "missing.rdp"} {
		if _, _, err := resolveRDPFile(invalid); err == nil {
			t.Fatalf("resolveRDPFile(%q) succeeded", invalid)
		}
	}
	insideHome := filepath.Join(home, "session.rdp")
	if err := os.WriteFile(insideHome, []byte("rdp"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(insideHome) })
	_, display, err = resolveRDPFile(insideHome)
	if err != nil || display != filepath.Join("~", "session.rdp") {
		t.Fatalf("home display = %q, %v", display, err)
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

func TestSessionMatchesVMByTitlePrefix(t *testing.T) {
	for _, title := range []string{
		"vm-example02 - Remote Desktop Connection",
		"vm-example02, PSM Address - psm-example - Remote Desktop Connection",
		"VM-EXAMPLE02 extra - Remote Desktop Connection",
	} {
		if !sessionMatchesVM(title, "vm-example02") {
			t.Errorf("sessionMatchesVM(%q) = false", title)
		}
	}
	if sessionMatchesVM("vm-example03 - Remote Desktop Connection", "vm-example02") {
		t.Fatal("different VM matched")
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

func TestPromptState(t *testing.T) {
	cases := []struct {
		title, text, want string
	}{
		{"Remote Desktop Connection", "Your Remote Desktop Services session has ended.", "expired"},
		{"Remote Desktop Connection", "Your remote session was disconnected.", "expired"},
		{"Remote Desktop Connection", "The remote computer is locked; unlock it to continue.", "locked"},
		{"Credentials", "Enter your credentials.", "verification"},
		{"Remote Desktop Connection", "The connection has been lost.", "disconnected"},
	}

	for _, c := range cases {
		if got := promptState(c.title, c.text); got != c.want {
			t.Errorf("promptState(%q, %q) = %q, want %q", c.title, c.text, got, c.want)
		}
	}
}

func TestIsRDPCertificateWarning(t *testing.T) {
	if !isRDPCertificateWarning("Remote Desktop Connection",
		"The identity of the remote computer cannot be verified. Certificate errors. Do you want to connect despite these certificate errors?") {
		t.Fatal("certificate warning was not recognized")
	}
	if isRDPCertificateWarning("Credentials", "Enter your password to authenticate") {
		t.Fatal("credential prompt was treated as a certificate warning")
	}
}

func TestIsRDPConnectionProgress(t *testing.T) {
	if !isRDPConnectionProgress("Connecting to: clppsm1-azure Configuring remote session... Securing remote connection...") {
		t.Fatal("mstsc connection progress was not recognized")
	}
	if isRDPConnectionProgress("The server name on the certificate is incorrect") {
		t.Fatal("certificate warning was treated as progress")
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
