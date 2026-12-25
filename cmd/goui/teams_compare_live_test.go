//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"goui/internal/rdpbridge"
	"goui/internal/visualcode"
)

type cmpMsg struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

func parseMsgs(b []byte) (name string, msgs []cmpMsg) {
	var v struct {
		Chat     json.RawMessage `json:"chat"`
		Messages []cmpMsg        `json:"messages"`
	}
	_ = json.Unmarshal(b, &v)
	var o struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(v.Chat, &o) == nil {
		name = o.Name
	} else {
		_ = json.Unmarshal(v.Chat, &name)
	}
	return name, v.Messages
}

func fp(msgs []cmpMsg) string {
	var ids []string
	for _, m := range msgs {
		ids = append(ids, m.ID)
	}
	x := sha256.Sum256([]byte(strings.Join(ids, ",")))
	return fmt.Sprintf("%x", x[:4])
}

// TestLiveTeamsCompare reads the open chat three ways and compares message ids and
// text sizes only (never the text): (1) directly with the Teams client, (2) the same
// command through the helper link (loopback), (3) Teams on the web through the
// edgeai hub in the helper, for the edgeai profile in GOUI_EDGE_PROFILE. The Edge
// profile is pointed at the same chat by name.
// Needs GOUI_OPTICAL_LIVE=1 GOUI_COMPARE_LIVE=1 GOUI_EDGE_PROFILE=<name> and edgeai
// (GOUI_EDGEAI or PATH).
func TestLiveTeamsCompare(t *testing.T) {
	if os.Getenv("GOUI_OPTICAL_LIVE") == "" || os.Getenv("GOUI_COMPARE_LIVE") == "" {
		t.Skip("set GOUI_OPTICAL_LIVE=1 and GOUI_COMPARE_LIVE=1")
	}
	profile := os.Getenv("GOUI_EDGE_PROFILE")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	t0 := time.Now()
	out, err := runLocalTeams(ctx, []string{"read", "-limit", "0"})
	if err != nil {
		t.Fatal(err)
	}
	name, direct := parseMsgs(out)
	if name == "" {
		t.Fatal("direct Teams read did not report a conversation name")
	}
	if len(direct) == 0 {
		t.Fatal("direct Teams read returned no messages")
	}
	t.Logf("1 direct:      %d messages, first id %s, ids hash %s, first text len %d (%v)", len(direct), direct[0].ID, fp(direct), len(direct[0].Text), time.Since(t0).Round(time.Millisecond))

	key := make([]byte, 32)
	rand.Read(key)
	bb, err := rdpbridge.NewBillboard("goui link test", 100, 100, 600, 600)
	if err != nil {
		t.Fatal(err)
	}
	defer bb.Close()
	go keepBillboardFocused(ctx, bb, time.Second)
	hexec := helperExecutor()
	hexec.SetTaskTimeout(3 * time.Minute)
	bb.SetBusyLimit(3 * time.Minute)
	hexec.SetWorkHook(bb.SetBusy)
	go rdpbridge.ServeHelper(ctx, bb, key, rdpbridge.Hello{Host: "local-test", User: "test", Caps: 1, Ver: 1}, hexec, visualcode.Default(), 20*time.Second)

	s, err := rdpbridge.ConnectHost(ctx, bb.HWND(), bb.HWND(), key, visualcode.Default(), rdpbridge.HostOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	call := func(op uint8, args ...string) ([]byte, time.Duration) {
		b, _ := json.Marshal(map[string]any{"args": args})
		c0 := time.Now()
		res, err := s.Call(ctx, op, string(b))
		if err != nil {
			t.Fatal(err)
		}
		if !res.OK {
			t.Fatalf("helper refused: %.120s", res.Data)
		}
		return res.Data, time.Since(c0)
	}

	rb, d := call(rdpbridge.ExecTeams, "read", "-limit", "0")
	remoteName, remote := parseMsgs(rb)
	if remoteName != "" && !strings.EqualFold(remoteName, name) {
		t.Fatalf("helper read opened %q, direct read used %q", remoteName, name)
	}
	if len(remote) == 0 {
		t.Fatal("helper Teams read returned no messages")
	}
	t.Logf("2 via helper:  %d messages, first id %s, ids hash %s, first text len %d (%v)", len(remote), remote[0].ID, fp(remote), len(remote[0].Text), d.Round(time.Millisecond))
	if !reflect.DeepEqual(remote, direct) {
		t.Errorf("helper result differs from the direct read")
	}

	if profile != "" {
		eb, d := call(rdpbridge.ExecEdge, "teams", "read", "--use", profile, "--json", "-L", "0", name)
		edgeName, edge := parseMsgs(eb)
		if edgeName != "" && !strings.EqualFold(edgeName, name) {
			t.Fatalf("edgeai read opened %q, direct read used %q", edgeName, name)
		}
		if len(edge) == 0 {
			t.Fatal("edgeai Teams read returned no messages")
		}
		t.Logf("3 via edgeai:  %d messages, first id %s, ids hash %s, first text len %d (%v)", len(edge), edge[0].ID, fp(edge), len(edge[0].Text), d.Round(time.Millisecond))
		if fp(edge) != fp(direct) {
			t.Errorf("edgeai read returns different messages than the Teams client")
		}
	}
}
