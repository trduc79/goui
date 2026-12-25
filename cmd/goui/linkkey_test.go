package main

import (
	"bytes"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"goui/internal/envx"
	"goui/internal/rdpbridge"
)

// No test in this package may depend on the keys this user has rotated out.
func init() { retiredLinkKeys = func() []string { return nil } }

type fakeKeyHost struct {
	reg       map[string]string
	clip      string
	process   string
	cleared   bool
	broadcast int
	lossy     bool // writes of the key do not read back
}

func (f *fakeKeyHost) host(t *testing.T, random byte) keyHost {
	t.Helper()
	envFile := filepath.Join(t.TempDir(), ".env")
	if f.reg == nil {
		f.reg = map[string]string{}
	}
	id := func(subkey, name string) string { return subkey + `\` + name }
	return keyHost{
		random: bytes.NewReader(bytes.Repeat([]byte{random}, 32)),
		regGet: func(s, n string) (string, bool, error) {
			v, ok := f.reg[id(s, n)]
			return v, ok, nil
		},
		regSet: func(s, n, v string) error {
			if f.lossy && n == linkKeyEnv && v != f.reg[id(s, n)] && v != hexKey(1) {
				v = v[:10]
			}
			f.reg[id(s, n)] = v
			return nil
		},
		regDelete:      func(s, n string) error { delete(f.reg, id(s, n)); return nil },
		broadcast:      func() error { f.broadcast++; return nil },
		copySecret:     func(s string) error { f.clip = s; return nil },
		readClipboard:  func() (string, error) { return f.clip, nil },
		clearClipboard: func() error { f.clip, f.cleared = "", true; return nil },
		configured: func() []envx.Found {
			var out []envx.Found
			if f.process != "" {
				out = append(out, envx.Found{Value: f.process, Source: envx.SourceProcess})
			}
			return out
		},
		envFile: envFile,
	}
}

func (f *fakeKeyHost) userKey() string { return f.reg[userEnvSubkey+`\`+linkKeyEnv] }

func hexKey(b byte) string { return hex.EncodeToString(bytes.Repeat([]byte{b}, 32)) }

func useRetired(t *testing.T, f *fakeKeyHost, elevated bool) {
	t.Helper()
	old := retiredLinkKeys
	retiredLinkKeys = func() []string { return splitRetired(f.reg[gouiRegSubkey+`\`+retiredValue]) }
	t.Cleanup(func() { retiredLinkKeys = old })
	stubTrustedOnly(t, elevated)
}

func noKeys(t *testing.T, out string, err error, keys ...string) {
	t.Helper()
	if err != nil {
		out += err.Error()
	}
	for _, k := range keys {
		if strings.Contains(strings.ToLower(out), strings.ToLower(k[:16])) {
			t.Fatalf("output holds a key: %s", out)
		}
	}
}

func TestKeygenSetsCopiesAndRotates(t *testing.T) {
	f := &fakeKeyHost{}
	var out bytes.Buffer
	if err := cmdRemoteKey("keygen", nil, f.host(t, 1), &out); err != nil {
		t.Fatal(err)
	}
	if f.userKey() != hexKey(1) || f.clip != hexKey(1) || f.broadcast != 1 {
		t.Fatal("the key was not set, copied and announced")
	}
	if strings.Contains(out.String(), "Rotated") || !strings.Contains(out.String(), rdpbridge.KeyFingerprint(bytes.Repeat([]byte{1}, 32))) {
		t.Fatalf("first run: %s", out.String())
	}
	noKeys(t, out.String(), nil, hexKey(1))

	out.Reset()
	f.process = hexKey(1) // the terminal was opened after the first run
	if err := cmdRemoteKey("keygen", nil, f.host(t, 2), &out); err != nil {
		t.Fatal(err)
	}
	if f.userKey() != hexKey(2) || f.clip != hexKey(2) {
		t.Fatal("the key was not rotated")
	}
	if !strings.Contains(out.String(), "Rotated") || !strings.Contains(out.String(), "still holds the old") {
		t.Fatalf("second run: %s", out.String())
	}
	noKeys(t, out.String(), nil, hexKey(1), hexKey(2))

	// The stale process value and an old .env copy lose to the new key.
	useRetired(t, f, false)
	got := usableLinkKeys([]envx.Found{
		{Value: hexKey(1), Source: envx.SourceProcess},
		{Value: hexKey(1), Source: envx.SourceDotEnv},
		{Value: hexKey(2), Source: envx.SourceUser},
	})
	if len(got) != 1 || got[0].Source != envx.SourceUser {
		t.Fatalf("usable = %v", got)
	}
}

func TestElevatedKeepsItsProcessKey(t *testing.T) {
	f := &fakeKeyHost{reg: map[string]string{gouiRegSubkey + `\` + retiredValue: retiredHash(bytes.Repeat([]byte{1}, 32))}}
	useRetired(t, f, true)
	if got := usableLinkKeys([]envx.Found{{Value: hexKey(1), Source: envx.SourceProcess}}); len(got) != 1 {
		t.Fatalf("usable = %v", got)
	}
}

func TestLinkKeySaysWhenOnlyAReplacedKeyIsLeft(t *testing.T) {
	f := &fakeKeyHost{reg: map[string]string{gouiRegSubkey + `\` + retiredValue: retiredHash(bytes.Repeat([]byte{1}, 32))}}
	useRetired(t, f, false)
	stubKeyCandidates(t)            // nothing usable is left
	t.Setenv(linkKeyEnv, hexKey(1)) // though a value is configured
	_, err := linkKey()
	if err == nil || !strings.Contains(err.Error(), "replaced") {
		t.Fatalf("err = %v", err)
	}
	noKeys(t, "", err, hexKey(1))
}

func TestKeyVerifyFailureRestoresTheOldKey(t *testing.T) {
	f := &fakeKeyHost{lossy: true, reg: map[string]string{userEnvSubkey + `\` + linkKeyEnv: hexKey(1)}}
	var out bytes.Buffer
	err := cmdRemoteKey("keygen", nil, f.host(t, 2), &out)
	if err == nil || f.userKey() != hexKey(1) || f.clip != "" {
		t.Fatalf("err = %v; the old key must stay and nothing be copied", err)
	}
	noKeys(t, out.String(), err, hexKey(1), hexKey(2))
}

func TestKeyimport(t *testing.T) {
	f := &fakeKeyHost{clip: "  " + hexKey(3) + "\r\n"}
	var out bytes.Buffer
	if err := cmdRemoteKey("keyimport", nil, f.host(t, 0), &out); err != nil {
		t.Fatal(err)
	}
	if f.userKey() != hexKey(3) || !f.cleared {
		t.Fatal("the key was not set and the clipboard cleared")
	}
	noKeys(t, out.String(), nil, hexKey(3))
}

func TestKeyimportRefusesOtherContent(t *testing.T) {
	for _, clip := range []string{"", "my private note", hexKey(4)[:62], hexKey(4) + "ff"} {
		f := &fakeKeyHost{clip: clip}
		var out bytes.Buffer
		err := cmdRemoteKey("keyimport", nil, f.host(t, 0), &out)
		if err == nil || f.userKey() != "" || f.cleared || f.clip != clip {
			t.Fatalf("clipboard of %d characters: err = %v", len(clip), err)
		}
		if all := out.String() + err.Error(); strings.Contains(all, "private note") || strings.Contains(all, hexKey(4)[:16]) {
			t.Fatalf("the clipboard content was echoed: %s", all)
		}
	}
}

func TestKeyCommandsDoNotEchoArguments(t *testing.T) {
	f := &fakeKeyHost{}
	var out bytes.Buffer
	err := cmdRemoteKey("keyimport", []string{hexKey(5)}, f.host(t, 0), &out)
	if err == nil {
		t.Fatal("an argument was accepted")
	}
	noKeys(t, out.String(), err, hexKey(5))
}

func TestKeyCopyFailureNamesNoKey(t *testing.T) {
	f := &fakeKeyHost{}
	h := f.host(t, 6)
	h.copySecret = func(string) error { return errors.New("clipboard is busy") }
	var out bytes.Buffer
	err := cmdRemoteKey("keygen", nil, h, &out)
	if err == nil {
		t.Fatal("the failure was hidden")
	}
	noKeys(t, out.String(), err, hexKey(6))
}

func TestKeyRemovesOnlyItsLineFromDotEnv(t *testing.T) {
	f := &fakeKeyHost{clip: hexKey(7)}
	h := f.host(t, 0)
	body := "\ufeffGOUI_LINK_KEY=" + hexKey(1) + "\r\n# GOUI_LINK_KEY=example\r\n\r\nGOUI_SHELL=az\r\n  export GOUI_LINK_KEY = \"" + hexKey(2) + "\"\r\nGOUI_LINK_KEY_X=1\r\nlast=no newline"
	if err := os.WriteFile(h.envFile, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := cmdRemoteKey("keyimport", nil, h, &out); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(h.envFile)
	if err != nil {
		t.Fatal(err)
	}
	want := "\ufeff# GOUI_LINK_KEY=example\r\n\r\nGOUI_SHELL=az\r\nGOUI_LINK_KEY_X=1\r\nlast=no newline"
	if string(got) != want {
		t.Fatalf(".env = %q", got)
	}
	if !strings.Contains(out.String(), "Removed the GOUI_LINK_KEY line") {
		t.Fatalf("output: %s", out.String())
	}
	noKeys(t, out.String(), nil, hexKey(1), hexKey(2), hexKey(7))
	entries, err := os.ReadDir(filepath.Dir(h.envFile))
	if err != nil || len(entries) != 1 {
		t.Fatalf("a temporary file was left: %v", entries)
	}
}
