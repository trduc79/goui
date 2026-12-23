package main

import (
	"fmt"
	"strings"
	"time"

	"goui/internal/audit"
	"goui/internal/rdpbridge"
)

// remoteAudit records one remote command in the audit log (plan-stealth-input.md
// section 6): background input is not seen by the user, so the log says how
// every line was typed. One entry per command, not per line: the lines are the
// link's frames, and the command is what the user would want to find.
//
// It never records the command's argument: it can hold SQL, a script or a
// file's content. The helper keeps its own shell audit of those (-shell-audit).
type remoteAudit struct {
	op      uint8
	t0      time.Time
	fg0     int64 // rdpbridge.TypedLines when the command began
	bg0     int64
	session uintptr
	// The session's input mode and technique, once it is connected.
	input, technique string
}

// startRemoteAudit begins the entry of a command about to run.
func startRemoteAudit(op uint8) *remoteAudit {
	fg, bg := rdpbridge.TypedLines()
	return &remoteAudit{op: op, t0: time.Now(), fg0: fg, bg0: bg}
}

// connected notes the session the command runs in.
func (a *remoteAudit) connected(session uintptr, sess *rdpbridge.HostSession) {
	a.session = session
	if sess != nil {
		a.input, _, a.technique = sessionInputFields(sess)
	}
}

// entry is the audit entry for the command, ended with err (nil: ok).
func (a *remoteAudit) entry(err error) audit.Entry {
	fg, bg := rdpbridge.TypedLines()
	e := audit.Entry{
		Time:            a.t0,
		Action:          "remote " + rdpbridge.ExecName(a.op),
		Outcome:         "ok",
		Input:           a.input,
		Technique:       a.technique,
		LinesForeground: fg - a.fg0,
		LinesBackground: bg - a.bg0,
	}
	if a.session != 0 {
		e.Target = fmt.Sprintf("session %#x", a.session)
	}
	if err != nil {
		e.Outcome = shortPathsIn(err.Error())
	}
	return e
}

// writeAudit is where remote commands are recorded; tests replace it.
var writeAudit = func(e audit.Entry) error { return audit.New(audit.DefaultPath()).Append(e) }

// done writes the entry. A log that cannot be written is said on the log and
// never fails the command.
func (a *remoteAudit) done(err error) {
	if werr := writeAudit(a.entry(err)); werr != nil {
		rdpbridge.Logf("audit log: %s", shortPathsIn(werr.Error()))
	}
}

// shortPathsIn shortens the audit log's own path in a message (AGENTS.md: no
// user name in output).
func shortPathsIn(msg string) string {
	p := audit.DefaultPath()
	return strings.ReplaceAll(msg, p, shortPath(p))
}
