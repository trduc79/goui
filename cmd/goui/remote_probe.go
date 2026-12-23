//go:build windows

package main

import (
	"context"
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

// goui remote probe-input: the decoy probes of plan 13.7, run against the
// helper's idle echo. A dev command: it takes the local foreground for a few
// seconds, so it warns and counts down first.
func cmdRemoteProbeInput(args []string) error {
	fs := newFlagSet("remote probe-input")
	rowsFlag := fs.String("rows", "all", "rows to run: 10 (modifier bleed), 11 (remote interleave), 12 (local capture), 7b (posted click on a red code; needs the link key); a comma list, or all for 10, 11 and 12")
	techFlag := fs.String("techniques", "focus,attach,sendtimeout", "background techniques rows 10 and 12 measure (each that first delivers a clean probe line)")
	hwnd := fs.Uint64("hwnd", 0, "remote desktop session window (default: first visible session)")
	asJSON := fs.Bool("json", false, "print the report as JSON")
	countdown := fs.Duration("countdown", 3*time.Second, "time to take your hands off the keyboard before the first row")
	timeout := fs.Duration("timeout", 2*time.Minute, "longest the whole probe may take")
	module := fs.Int("module", defaultCodeModule, "code module size in px; must match the helper")
	quiet := fs.Int("quiet", defaultCodeQuiet, "code quiet zone in modules; must match the helper")
	resistance := fs.String("code-resistance", os.Getenv("GOUI_CODE_RESISTANCE"), "code error correction: low (default), medium or high; must match the helper; env GOUI_CODE_RESISTANCE")
	stopKey := fs.String("stop-key", "insert", "press this key five times quickly to stop at once")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("usage: goui remote probe-input [-rows 10,11,12,7b] [-techniques focus,attach,sendtimeout] [-hwnd N] [-json]")
	}
	rows, err := rdpbridge.ParseProbeRows(*rowsFlag)
	if err != nil {
		return fmt.Errorf("-rows: %w", err)
	}
	techs, err := parseProbeTechniques(*techFlag)
	if err != nil {
		return err
	}
	res, err := visualcode.ParseResistance(*resistance)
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
	session, err := findSession(uintptr(*hwnd))
	if err != nil {
		return err
	}
	input := rdpbridge.FindInputWindow(session)
	if input == 0 {
		return errors.New("remote session input window not found; is the session open?")
	}

	// Ctrl+C cancels, so the rows stop and let go of their keys; the stop key
	// lets go of them before it exits.
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	ctx, cancelT := context.WithTimeout(ctx, *timeout)
	defer cancelT()
	go func() {
		err := w32.WatchKeyPresses(ctx, stopVK, 5, 1500*time.Millisecond, false, func() {
			rdpbridge.ReleaseProbeKeys()
			rdpbridge.Logf("goui: emergency stop (stop key x5), exiting")
			os.Exit(130)
		})
		if err != nil {
			rdpbridge.Logf("goui: emergency stop unavailable: %v", err)
		}
	}()

	fmt.Fprintln(os.Stderr, probeWarning(rows, *stopKey, *countdown))
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(*countdown):
	}
	echoRows, clickRow := splitProbeRows(rows)
	var rep rdpbridge.ProbeInputReport
	if len(echoRows) > 0 {
		rep, err = rdpbridge.ProbeInput(ctx, session, input, params, rdpbridge.ProbeInputOptions{Rows: echoRows, Techniques: techs})
	}
	if clickRow && err == nil {
		out, cerr := probePostedClick(ctx, session, input, params, techs[0])
		if cerr != nil {
			err = cerr
		} else {
			rep.Outcomes = append(rep.Outcomes, out)
		}
	}
	if *asJSON {
		if perr := printJSON(rep); perr != nil {
			return perr
		}
	} else {
		fmt.Print(probeReportText(rep))
	}
	return err
}

// splitProbeRows separates 7b, which needs a session, from the rows read from
// the idle echo.
func splitProbeRows(rows []rdpbridge.ProbeRow) (echoRows []rdpbridge.ProbeRow, clickRow bool) {
	for _, r := range rows {
		if r == rdpbridge.ProbePostedClick {
			clickRow = true
		} else {
			echoRows = append(echoRows, r)
		}
	}
	return echoRows, clickRow
}

// probePostedClick runs 7b: a background session with tech, then
// rdpbridge.ProbeClickWhileRed, then the session's goodbye.
func probePostedClick(ctx context.Context, session, input uintptr, params visualcode.Params, tech rdpbridge.InputTechnique) (rdpbridge.ProbeOutcome, error) {
	key, err := linkKey()
	if err != nil {
		return rdpbridge.ProbeOutcome{}, fmt.Errorf("row 7b needs the link key: %w", err)
	}
	sess, err := rdpbridge.ConnectHost(ctx, session, input, key, params, rdpbridge.HostOptions{Input: rdpbridge.InputBackground, Technique: tech})
	if err != nil {
		return rdpbridge.ProbeOutcome{}, fmt.Errorf("row 7b: %w", err)
	}
	defer sess.Close()
	out := rdpbridge.ProbeClickWhileRed(ctx, sess, session, input, params, tech)
	rdpbridge.Logf("host: probe-input #%s with %s: %s (%s)", out.Row, out.Technique, out.Verdict, out.Detail)
	return out, nil
}

// parseProbeTechniques reads the -techniques list. auto is a request, not a
// way to post keys, so it is refused.
func parseProbeTechniques(s string) ([]rdpbridge.InputTechnique, error) {
	var out []rdpbridge.InputTechnique
	for _, part := range strings.Split(s, ",") {
		t, err := rdpbridge.ParseInputTechnique(strings.TrimSpace(part))
		if err != nil {
			return nil, fmt.Errorf("-techniques: %w", err)
		}
		if t == rdpbridge.InputTechniqueAuto {
			return nil, errors.New("-techniques: auto picks a technique; name the ones to measure (focus, attach, sendtimeout, post)")
		}
		out = append(out, t)
	}
	return out, nil
}

// probeWarning says what is about to happen on the user's screen.
func probeWarning(rows []rdpbridge.ProbeRow, stopKey string, countdown time.Duration) string {
	var b strings.Builder
	b.WriteString("goui probe-input: ")
	decoy, session := false, false
	for _, r := range rows {
		switch r {
		case rdpbridge.ProbeModifierBleed, rdpbridge.ProbeLocalCapture:
			decoy = true
		case rdpbridge.ProbeRemoteInterleave:
			session = true
		}
	}
	if decoy {
		b.WriteString("a small goui window comes to the front; Shift is pressed and released there and abc123 is typed into it. ")
	}
	if session {
		b.WriteString("The session comes to the front and \"decoy\" is typed into the helper's billboard. ")
	}
	for _, r := range rows {
		if r == rdpbridge.ProbePostedClick {
			b.WriteString("Row 7b connects to the helper, which turns its code red for up to 15 s (a small goui window takes focus in the session), and one click is posted on the code; nothing comes to the front here. ")
		}
	}
	fmt.Fprintf(&b, "Keep your hands off the keyboard and mouse until your window comes back (about 10-20 s). Starting in %s; press %s five times to stop.", countdown, stopKey)
	return b.String()
}

// probeReportText is the report as a table.
func probeReportText(rep rdpbridge.ProbeInputReport) string {
	var b strings.Builder
	caps := "off"
	if rep.CapsLock {
		caps = "on"
	}
	fmt.Fprintf(&b, "client: %s, Caps Lock %s; techniques that deliver: %s\n", rep.Client, caps, strings.Join(rep.Delivers, ", "))
	if len(rep.TakesForeground) > 0 {
		fmt.Fprintf(&b, "brought the session to the front, left out: %s\n", strings.Join(rep.TakesForeground, ", "))
	}
	for _, o := range rep.Outcomes {
		fmt.Fprintf(&b, "#%-3s %-28s %-13s %s\n", o.Row, o.Technique, o.Verdict, o.Detail)
	}
	return b.String()
}
