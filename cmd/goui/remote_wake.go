//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"goui/internal/rdpbridge"
	"goui/internal/visualcode"
	"goui/internal/w32"
)

// The helper's side of the wake sequence.

// helperWake counts the helper's wake keys; without keys it only reports that
// the sequence is off.
var helperWake = rdpbridge.NewWakeCounter(nil, rdpbridge.WakeWithin)

// Registration is tried again for a while: after a restart the old helper may
// still hold the keys.
const (
	wakeRegisterTries = 20
	wakeRegisterRetry = time.Second
)

// startWakeKeys registers the sequence in the background; heard, when set, runs
// on every key and woken on each completed sequence. A failure is logged
// and reported by wake-stats; the helper runs on without the sequence.
func startWakeKeys(ctx context.Context, keys []uint16, heard, woken func()) {
	c := rdpbridge.NewWakeCounter(keys, rdpbridge.WakeWithin)
	helperWake = c
	if len(keys) == 0 {
		rdpbridge.Logf("helper: wake keys are off")
		return
	}
	names := strings.Join(c.Status().Keys, ",")
	go func() {
		for try := 1; ; try++ {
			err := w32.RunKeyHotkeys(ctx, keys, func() {
				c.SetRegistered(true, "")
				rdpbridge.Logf("helper: wake keys %s registered", names)
			}, func(vk uint16) {
				if heard != nil {
					heard()
				}
				done := c.Hit(vk, time.Now())
				rdpbridge.Logf("helper: wake key %s", rdpbridge.WakeKeyName(vk))
				if done {
					rdpbridge.Logf("helper: wake sequence %s completed (%d so far)", names, c.Status().Sequences)
					if woken != nil {
						woken()
					}
				}
			})
			if err == nil || ctx.Err() != nil {
				c.SetRegistered(false, "")
				return
			}
			c.SetRegistered(false, err.Error())
			if try >= wakeRegisterTries {
				rdpbridge.Logf("helper: wake keys %s unavailable: %v", names, err)
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wakeRegisterRetry):
			}
		}
	}()
}

// wakeStatsOp answers ExecWakeStats.
func wakeStatsOp(context.Context, string) ([]byte, error) {
	return json.Marshal(helperWake.Status())
}

// goui remote wake-probe: do posted F13-F24 keys reach the hotkeys registered
// inside the session? For each technique it posts the helper's sequence once
// and reads the helper's counters.

// wakeSettle is how long posted keys get to arrive before the counters are
// read.
const wakeSettle = time.Second

type wakeProbeRow struct {
	Technique string `json:"technique"` // as asked
	Posted    string `json:"posted"`    // as really posted
	Session   string `json:"session"`   // behind or front
	Hits      int    `json:"hits"`
	Sequences int    `json:"sequences"`
	Verdict   string `json:"verdict"`
	Detail    string `json:"detail,omitempty"`
}

type wakeProbeReport struct {
	Keys []string       `json:"keys"`
	Rows []wakeProbeRow `json:"rows"`
}

func cmdRemoteWakeProbe(args []string) error {
	fs := newFlagSet("remote wake-probe")
	techFlag := fs.String("techniques", "focus,attach,sendtimeout,post", "posted techniques to try, one after the other")
	front := fs.Bool("front", false, "bring the session to the front for the run, then give your window back (default: leave the session where it is)")
	hwnd := fs.Uint64("hwnd", 0, "remote desktop session window (default: first visible session)")
	asJSON := fs.Bool("json", false, "print the report as JSON")
	timeout := fs.Duration("timeout", 2*time.Minute, "longest the whole probe may take")
	module := fs.Int("module", defaultCodeModule, "code module size in px; must match the helper")
	quiet := fs.Int("quiet", defaultCodeQuiet, "code quiet zone in modules; must match the helper")
	stopKey := fs.String("stop-key", "insert", "press this key five times quickly to stop at once")
	applyLinkFlags := addLinkFlags(fs)
	inputOptions := addInputFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("usage: goui remote wake-probe [-front] [-techniques focus,attach,sendtimeout,post] [-hwnd N] [-json]")
	}
	techs, err := parseProbeTechniques(*techFlag)
	if err != nil {
		return err
	}
	resistance, err := applyLinkFlags()
	if err != nil {
		return err
	}
	opts, err := inputOptions()
	if err != nil {
		return err
	}
	res, err := visualcode.ParseResistance(resistance)
	if err != nil {
		return err
	}
	params, err := rdpbridge.CodeParams(*module, *quiet, res)
	if err != nil {
		return err
	}
	stopVK, err := parseStopKey(*stopKey)
	if err != nil {
		return err
	}
	key, err := linkKey()
	if err != nil {
		return err
	}
	session, err := findSession(uintptr(*hwnd))
	if err != nil {
		return err
	}
	input := rdpbridge.FindInputWindow(session)
	if input == 0 {
		return errors.New("remote session input window not found; is the session open?")
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	ctx, cancelT := context.WithTimeout(ctx, *timeout)
	defer cancelT()
	go emergencyStop(ctx, stopVK, false)

	sess, err := rdpbridge.ConnectHost(ctx, session, input, key, params, opts)
	if err != nil {
		return err
	}
	defer sess.Close()
	stats := func() (rdpbridge.WakeStatus, error) {
		var s rdpbridge.WakeStatus
		data, err := callOK(ctx, sess, rdpbridge.ExecWakeStats, "")
		if err != nil {
			return s, fmt.Errorf("reading the wake counters: %w (a helper from before wake-probe refuses this: update it with goui remote update)", err)
		}
		return s, json.Unmarshal(data, &s)
	}
	prev, err := stats()
	if err != nil {
		return err
	}
	if !prev.Registered {
		return fmt.Errorf("the helper has no wake keys registered (keys %v, %q); start it with -wake-keys %s", prev.Keys, prev.Error, rdpbridge.DefaultWakeKeys)
	}
	keys, err := rdpbridge.ParseWakeKeys(strings.Join(prev.Keys, ","))
	if err != nil {
		return fmt.Errorf("the helper reported unusable wake keys: %w", err)
	}

	if *front {
		user := w32.GetForegroundWindow()
		if err := w32.EnsureForeground(session, 2*time.Second); err != nil {
			return fmt.Errorf("-front: %w", err)
		}
		defer func() {
			if user != 0 && user != session && w32.IsWindow(user) {
				w32.ActivateWithoutKeys(user)
			}
		}()
	}

	rep := wakeProbeReport{Keys: prev.Keys}
	tried := map[string]bool{}
	for _, tech := range techs {
		inFront := w32.IsForegroundWindow(session)
		row := wakeProbeRow{Technique: tech.String(), Session: "behind"}
		if inFront {
			row.Session = "front"
		}
		eff := rdpbridge.EffectiveWakeTechnique(tech, inFront).String()
		if tried[row.Session+" "+eff] {
			continue // with the session in front, several techniques post the same way
		}
		tried[row.Session+" "+eff] = true
		used, serr := sess.PostWakeKeys(ctx, keys, tech)
		row.Posted = used.String()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wakeSettle):
		}
		cur, err := stats()
		if err != nil {
			fmt.Print(wakeProbeText(rep))
			return err
		}
		row.Hits, row.Sequences = cur.Hits-prev.Hits, cur.Sequences-prev.Sequences
		row.Verdict = wakeVerdict(row.Hits, row.Sequences, serr)
		if serr != nil {
			row.Detail = serr.Error()
		}
		prev = cur
		rep.Rows = append(rep.Rows, row)
		rdpbridge.Logf("host: wake-probe %s (%s, session %s): %s", row.Technique, row.Posted, row.Session, row.Verdict)
	}
	if *asJSON {
		return printJSON(rep)
	}
	fmt.Print(wakeProbeText(rep))
	return nil
}

// wakeVerdict reads one row. The helper's counters decide, even when posting
// reported a problem.
func wakeVerdict(hits, sequences int, sendErr error) string {
	switch {
	case sequences > 0 && errors.Is(sendErr, rdpbridge.ErrWakeTookFront):
		return "delivered, took the foreground"
	case sequences > 0:
		return "delivered"
	case hits > 0:
		return "partial"
	case sendErr != nil:
		return "not sent"
	}
	return "not delivered"
}

// wakeProbeText is the report as a table.
func wakeProbeText(rep wakeProbeReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "wake keys: %s\n", strings.Join(rep.Keys, ","))
	var ok []string
	for _, r := range rep.Rows {
		fmt.Fprintf(&b, "%-12s posted %-12s session %-7s hits %d sequences %d  %s", r.Technique, r.Posted, r.Session, r.Hits, r.Sequences, r.Verdict)
		if r.Detail != "" {
			fmt.Fprintf(&b, " (%s)", r.Detail)
		}
		b.WriteByte('\n')
		if r.Verdict == "delivered" {
			ok = append(ok, r.Posted+" ("+r.Session+")")
		}
	}
	if len(ok) == 0 {
		ok = []string{"none"}
	}
	fmt.Fprintf(&b, "delivered by: %s\n", strings.Join(ok, ", "))
	return b.String()
}
