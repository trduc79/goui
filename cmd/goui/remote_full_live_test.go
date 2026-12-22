//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"goui/internal/rdpbridge"
	"goui/internal/visualcode"
)

// TestLiveFullRounds runs every remote operation the helper offers, against the
// apps that are open on this PC, over the real optical link, round after round
// (GOUI_ROUNDS, default 10). Each round is one helper session that runs all the
// steps, then a second short session that only pings, so connect and goodbye are
// exercised every round too. It only reads and navigates: it never sends a
// message. Chat, note and channel text is never printed, only sizes and counts.
//
// Run with GOUI_OPTICAL_LIVE=1 GOUI_LIVE_FULL=1 and a long timeout, one package
// at a time: go test -p 1 -timeout 40m -run TestLiveFullRounds ./cmd/goui/
func TestLiveFullRounds(t *testing.T) {
	if os.Getenv("GOUI_OPTICAL_LIVE") == "" || os.Getenv("GOUI_LIVE_FULL") == "" {
		t.Skip("set GOUI_OPTICAL_LIVE=1 and GOUI_LIVE_FULL=1 to run (opens a window and drives the open apps)")
	}
	rounds := 10
	if v, err := strconv.Atoi(os.Getenv("GOUI_ROUNDS")); err == nil && v > 0 {
		rounds = v
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	bb, err := rdpbridge.NewBillboard("goui link test", 100, 100, 600, 600)
	if err != nil {
		t.Fatal(err)
	}
	defer bb.Close()
	showLogOnBoard(bb)
	if rec, err := rdpbridge.StartRecorder("local-test"); err == nil {
		defer rec.Stop()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()
	go keepBillboardFocused(ctx, bb, time.Second)
	hexec := helperExecutor()
	hexec.SetTaskTimeout(2 * time.Minute)
	bb.SetBusyLimit(2 * time.Minute)
	hexec.SetWorkHook(bb.SetBusy)
	helperErr := make(chan error, 1)
	go func() {
		helperErr <- rdpbridge.ServeHelper(ctx, bb, key,
			rdpbridge.Hello{Host: "local-test", User: "test", Caps: 1, Ver: 1},
			hexec, visualcode.Default(), 20*time.Second)
	}()

	type tally struct {
		runs, fails, skips int
		total, max         time.Duration
		lastErr            string
	}
	results := map[string]*tally{}
	var order []string
	record := func(name string, d time.Duration, err error, skipped bool) {
		r := results[name]
		if r == nil {
			r = &tally{}
			results[name] = r
			order = append(order, name)
		}
		switch {
		case skipped:
			r.skips++
		case err != nil:
			r.runs++
			r.fails++
			r.lastErr = err.Error()
			t.Errorf("%s: %v", name, err)
		default:
			r.runs++
			r.total += d
			if d > r.max {
				r.max = d
			}
		}
	}

	// call runs one op and records it. The result text is never logged.
	call := func(s *rdpbridge.HostSession, name string, op uint8, arg string) []byte {
		t0 := time.Now()
		cctx, c := context.WithTimeout(ctx, 45*time.Second)
		defer c()
		res, err := s.Call(cctx, op, arg)
		if err == nil && !res.OK {
			err = fmt.Errorf("helper refused: %s", truncate(string(res.Data), 120))
		}
		record(name, time.Since(t0), err, false)
		if err != nil {
			return nil
		}
		return res.Data
	}
	teamsOp := func(s *rdpbridge.HostSession, name string, args ...string) []byte {
		b, _ := json.Marshal(map[string]any{"args": args})
		return call(s, name, rdpbridge.ExecTeams, string(b))
	}
	click := func(s *rdpbridge.HostSession, name string) {
		b, _ := json.Marshal(map[string]any{"app": "teams", "action": "click", "name": name, "type": "Button"})
		call(s, "teams click "+name, rdpbridge.ExecAppAct, string(b))
	}

	session := func(label string, fn func(s *rdpbridge.HostSession)) {
		sctx, sc := context.WithTimeout(ctx, 90*time.Second)
		defer sc()
		t0 := time.Now()
		s, err := rdpbridge.ConnectHost(sctx, bb.HWND(), bb.HWND(), key, visualcode.Default(), rdpbridge.HostOptions{})
		if err != nil {
			record("connect", time.Since(t0), err, false)
			return
		}
		record("connect", time.Since(t0), nil, false)
		fn(s)
		g0 := time.Now()
		s.Close()
		record("goodbye", time.Since(g0), nil, false)
	}

	snapApps := []string{"teams", "slack", "onenote", "storageexplorer"}
	for round := 1; round <= rounds; round++ {
		r0 := time.Now()
		session("main", func(s *rdpbridge.HostSession) {
			call(s, "ping", rdpbridge.ExecLinkPing, "")
			if b := call(s, "apps", rdpbridge.ExecAppList, ""); b != nil {
				var names []string
				if json.Unmarshal(b, &names) != nil || len(names) < 4 {
					t.Errorf("apps list = %q, want at least 4 apps", b)
				}
			}
			for _, app := range snapApps {
				t0 := time.Now()
				cctx, c := context.WithTimeout(ctx, 2*time.Minute)
				res, err := s.Call(cctx, rdpbridge.ExecAppSnapshot, app+" 60")
				c()
				name := "snapshot " + app
				switch {
				case err != nil:
					record(name, time.Since(t0), err, false)
				case !res.OK && strings.Contains(strings.ToLower(string(res.Data)), "not found"):
					record(name, 0, nil, true) // the app is not open on this PC
				case !res.OK:
					record(name, time.Since(t0), fmt.Errorf("helper refused: %s", truncate(string(res.Data), 120)), false)
				default:
					record(name, time.Since(t0), nil, false)
				}
			}
			// Start every round from the chat list, whatever page Teams was left on.
			click(s, "Chat")
			teamsOp(s, "teams status", "status")
			if b := teamsOp(s, "teams chats", "chats"); b != nil {
				var out struct {
					Chats []json.RawMessage `json:"chats"`
				}
				if json.Unmarshal(b, &out) != nil || len(out.Chats) == 0 {
					t.Errorf("teams chats returned no chats")
				}
			}
			teamsOp(s, "teams read", "read", "-limit", "5")
			teamsOp(s, "teams scroll up", "scroll", "-direction", "up", "-steps", "1")
			teamsOp(s, "teams scroll down", "scroll", "-direction", "down", "-steps", "1")
			teamsOp(s, "teams search", "search", "-query", "the", "-limit", "5")
			teamsOp(s, "teams clear-search", "clear-search")
			teamsOp(s, "teams snapshot", "snapshot", "-max", "60")
			click(s, "Activity")
			click(s, "Calendar")
			click(s, "Chat")
		})
		session("reconnect", func(s *rdpbridge.HostSession) {
			call(s, "ping (second session)", rdpbridge.ExecLinkPing, "")
		})
		t.Logf("round %d/%d done in %v", round, rounds, time.Since(r0).Round(100*time.Millisecond))
	}
	cancel()
	<-helperErr

	var b strings.Builder
	fmt.Fprintf(&b, "\n%-26s %5s %5s %5s %9s %9s\n", "step", "runs", "fail", "skip", "avg", "max")
	sort.SliceStable(order, func(i, j int) bool { return false })
	totalFails := 0
	for _, name := range order {
		r := results[name]
		avg := time.Duration(0)
		if ok := r.runs - r.fails; ok > 0 {
			avg = r.total / time.Duration(ok)
		}
		fmt.Fprintf(&b, "%-26s %5d %5d %5d %9s %9s", name, r.runs, r.fails, r.skips, avg.Round(10*time.Millisecond), r.max.Round(10*time.Millisecond))
		if r.lastErr != "" {
			fmt.Fprintf(&b, "  last error: %s", truncate(r.lastErr, 90))
		}
		b.WriteString("\n")
		totalFails += r.fails
	}
	fmt.Fprintf(&b, "total failures: %d over %d rounds\n", totalFails, rounds)
	t.Log(b.String())
	t.Log(rdpbridge.Stats.Report())
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
