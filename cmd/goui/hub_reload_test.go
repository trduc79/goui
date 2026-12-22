//go:build windows

package main

import (
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"goui/internal/envx"
	"goui/internal/rdpbridge"
)

func testKey(b byte) []byte {
	k := make([]byte, 32)
	for i := range k {
		k[i] = b
	}
	return k
}

func testHub(key []byte) *hubServer {
	return &hubServer{
		key: key, auth: rdpbridge.LinkAuth(key),
		reuse: time.Second, jobs: make(chan *hubJob, 4), stats: newHubStats(time.Second),
	}
}

// stubKeyCandidates replaces the environment lookup so tests never depend on
// the machine's real variables.
func stubKeyCandidates(t *testing.T, found ...envx.Found) {
	t.Helper()
	old := linkKeyCandidates
	linkKeyCandidates = func() []envx.Found { return found }
	t.Cleanup(func() { linkKeyCandidates = old })
}

func stubTrustedOnly(t *testing.T, trusted bool) {
	t.Helper()
	old := onlyTrustedKeySources
	onlyTrustedKeySources = func() bool { return trusted }
	t.Cleanup(func() { onlyTrustedKeySources = old })
}

func TestAuthorizeAdoptsUpdatedEnvironmentKey(t *testing.T) {
	h := testHub(testKey(1))
	next := testKey(2)
	stubTrustedOnly(t, false)
	stubKeyCandidates(t, envx.Found{Value: hex.EncodeToString(next), Source: envx.SourceUser})
	if err := h.authorize(rdpbridge.LinkAuth(next)); err != nil {
		t.Fatal(err)
	}
	if h.linkAuth() != rdpbridge.LinkAuth(next) {
		t.Error("the hub did not adopt the key from the environment")
	}
}

func TestAuthorizeAdoptsPersistentKeyDespiteStaleProcessValue(t *testing.T) {
	h := testHub(testKey(1))
	stale, next := testKey(2), testKey(3)
	stubTrustedOnly(t, false)
	stubKeyCandidates(t,
		envx.Found{Value: hex.EncodeToString(stale), Source: envx.SourceProcess},
		envx.Found{Value: hex.EncodeToString(next), Source: envx.SourceUser},
	)
	if err := h.authorize(rdpbridge.LinkAuth(next)); err != nil {
		t.Fatal(err)
	}
	if h.linkAuth() != rdpbridge.LinkAuth(next) {
		t.Error("the hub kept the stale process key")
	}
}

func TestAuthorizeRefusesUserKeyWhenElevated(t *testing.T) {
	h := testHub(testKey(1))
	next := testKey(2)
	stubTrustedOnly(t, true)
	stubKeyCandidates(t, envx.Found{Value: hex.EncodeToString(next), Source: envx.SourceUser})
	if err := h.authorize(rdpbridge.LinkAuth(next)); err == nil {
		t.Fatal("an elevated hub adopted a user-writable key")
	}
	if h.linkAuth() != rdpbridge.LinkAuth(testKey(1)) {
		t.Error("the key changed")
	}
}

func TestAuthorizeAcceptsMachineKeyWhenElevated(t *testing.T) {
	h := testHub(testKey(1))
	next := testKey(2)
	stubTrustedOnly(t, true)
	stubKeyCandidates(t, envx.Found{Value: hex.EncodeToString(next), Source: envx.SourceMachine})
	if err := h.authorize(rdpbridge.LinkAuth(next)); err != nil {
		t.Fatal(err)
	}
	if h.linkAuth() != rdpbridge.LinkAuth(next) {
		t.Error("the machine key was not adopted")
	}
}

func TestReloadConfigBlocksUserKeyWhenElevated(t *testing.T) {
	h := testHub(testKey(1))
	stubTrustedOnly(t, true)
	stubKeyCandidates(t, envx.Found{Value: hex.EncodeToString(testKey(2)), Source: envx.SourceUser})
	if _, err := h.reloadConfig(); err == nil || !strings.Contains(err.Error(), "elevated hub") {
		t.Fatalf("err = %v", err)
	}
	if h.linkAuth() != rdpbridge.LinkAuth(testKey(1)) {
		t.Error("the key changed")
	}
}

func TestReloadConfigAdoptsMachineKeyWhenElevated(t *testing.T) {
	h := testHub(testKey(1))
	next := testKey(2)
	stubTrustedOnly(t, true)
	stubKeyCandidates(t, envx.Found{Value: hex.EncodeToString(next), Source: envx.SourceMachine})
	changed, err := h.reloadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != 1 || h.linkAuth() != rdpbridge.LinkAuth(next) {
		t.Fatalf("changed = %v", changed)
	}
}

func TestAuthorizeRefusesUnknownKey(t *testing.T) {
	h := testHub(testKey(1))
	stubKeyCandidates(t, envx.Found{Value: hex.EncodeToString(testKey(2)), Source: envx.SourceUser})
	if err := h.authorize(rdpbridge.LinkAuth(testKey(3))); err == nil {
		t.Fatal("a key that is neither the hub's nor the environment's was accepted")
	}
	if h.linkAuth() != rdpbridge.LinkAuth(testKey(1)) {
		t.Error("the key changed on a refusal")
	}
}

func TestAuthorizeAcceptsCurrentKeyWithoutReload(t *testing.T) {
	h := testHub(testKey(1))
	consulted := 0
	old := linkKeyCandidates
	linkKeyCandidates = func() []envx.Found { consulted++; return nil }
	t.Cleanup(func() { linkKeyCandidates = old })

	if err := h.authorize(rdpbridge.LinkAuth(testKey(1))); err != nil {
		t.Fatal(err)
	}
	if consulted != 0 {
		t.Error("the environment was consulted for a matching key")
	}
}

func TestReloadConfigReportsChangedNames(t *testing.T) {
	h := testHub(testKey(1))
	stubTrustedOnly(t, false)
	stubKeyCandidates(t, envx.Found{Value: hex.EncodeToString(testKey(2)), Source: envx.SourceUser})
	changed, err := h.reloadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(changed, ",") != "GOUI_LINK_KEY" {
		t.Fatalf("changed = %v", changed)
	}
	if h.linkAuth() != rdpbridge.LinkAuth(testKey(2)) {
		t.Error("the key was not updated")
	}
}

func TestReloadConfigAdoptsPersistentKeyAfterStaleProcessValue(t *testing.T) {
	stale, next := testKey(2), testKey(3)
	h := testHub(stale) // the hub runs with the stale process value
	stubTrustedOnly(t, false)
	stubKeyCandidates(t,
		envx.Found{Value: hex.EncodeToString(stale), Source: envx.SourceProcess},
		envx.Found{Value: hex.EncodeToString(next), Source: envx.SourceUser},
	)
	changed, err := h.reloadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != 1 || h.linkAuth() != rdpbridge.LinkAuth(next) {
		t.Fatalf("changed = %v, auth = %s", changed, h.linkAuth())
	}
}

func TestReloadConfigNothingChanged(t *testing.T) {
	key := testKey(1)
	h := testHub(key)
	stubKeyCandidates(t, envx.Found{Value: hex.EncodeToString(key), Source: envx.SourceProcess})
	changed, err := h.reloadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != 0 {
		t.Fatalf("changed = %v; want none", changed)
	}
}

func TestReloadConfigBadKey(t *testing.T) {
	h := testHub(testKey(1))
	stubKeyCandidates(t, envx.Found{Value: "not-a-key", Source: envx.SourceProcess})
	if _, err := h.reloadConfig(); err == nil {
		t.Fatal("a malformed key was accepted")
	}
}

func TestReloadConfigNoKey(t *testing.T) {
	h := testHub(testKey(1))
	stubKeyCandidates(t)
	if _, err := h.reloadConfig(); err == nil || !strings.Contains(err.Error(), "is not set") {
		t.Fatalf("err = %v", err)
	}
}

func TestCredentialsSummaryHidesValues(t *testing.T) {
	secret := strings.Repeat("ab", 32)
	t.Setenv(linkKeyEnv, secret)
	s := credentialsSummary()
	if strings.Contains(s, secret) {
		t.Fatalf("the summary leaked the key: %s", s)
	}
	if !strings.Contains(s, "GOUI_LINK_KEY=process") {
		t.Fatalf("summary = %s", s)
	}
}

func TestReloadJobReportsAndKeepsTheSessionOnError(t *testing.T) {
	h := testHub(testKey(1))
	stubKeyCandidates(t, envx.Found{Value: "not-a-key", Source: envx.SourceProcess})
	rep := h.reloadJob()
	if rep.OK || rep.Err == "" {
		t.Fatalf("reply = %+v", rep)
	}
}

func TestReloadJobReportsTheAdoptedKey(t *testing.T) {
	h := testHub(testKey(1))
	stubTrustedOnly(t, false)
	stubKeyCandidates(t, envx.Found{Value: hex.EncodeToString(testKey(2)), Source: envx.SourceUser})
	rep := h.reloadJob()
	if !rep.OK || !strings.Contains(rep.Status, "GOUI_LINK_KEY") {
		t.Fatalf("reply = %+v", rep)
	}
}

func TestKeyGenerationChangesOnAdoption(t *testing.T) {
	h := testHub(testKey(1))
	before := h.linkKeyGeneration()
	h.setLinkKey(testKey(2))
	if h.linkKeyGeneration() == before {
		t.Error("the key generation did not change, so an old session could be reused")
	}
}

func TestFoundStringRedactsTheValue(t *testing.T) {
	f := envx.Found{Value: strings.Repeat("ab", 32), Source: envx.SourceUser}
	if strings.Contains(f.String(), f.Value) {
		t.Fatalf("Found.String leaked the value: %s", f)
	}
}
