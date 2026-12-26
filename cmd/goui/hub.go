//go:build windows

package main

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"goui/internal/envx"
	"goui/internal/rdpbridge"
	"goui/internal/remotedesktop"
	"goui/internal/visualcode"
	"goui/internal/w32"
)

// The hub is the one process that talks to the helper. It keeps a single session
// open, runs every command one at a time in arrival order, and answers each
// `goui remote ...` over a local socket. Commands that arrive close together
// share the session, so they skip the connect and goodbye (about 3 s each);
// when the hub has been idle for -reuse it says goodbye, which also frees the
// helper and gives the user's window back. `goui remote` starts the hub when it
// is not running.

type hubRequest struct {
	Cmd         string  `json:"cmd"` // call | status | stop | input | reload | credentials | keepalive
	Auth        string  `json:"auth"`
	Call        string  `json:"call,omitempty"` // per-call token: routes input to its command
	Op          uint8   `json:"op,omitempty"`
	Arg         string  `json:"arg,omitempty"`
	Data        string  `json:"data,omitempty"` // input: stdin line
	EOF         bool    `json:"eof,omitempty"`  // input: close stdin
	TimeoutMs   int     `json:"timeout_ms,omitempty"`
	Hwnd        uint64  `json:"hwnd,omitempty"`
	Module      int     `json:"module,omitempty"`
	Quiet       int     `json:"quiet,omitempty"`
	Resistance  string  `json:"resistance,omitempty"`
	Input       string  `json:"input,omitempty"`     // foreground, background or auto; empty: an older CLI, read Posted
	Posted      bool    `json:"posted,omitempty"`    // background input: post key/mouse messages (older CLIs; Input wins)
	Technique   string  `json:"technique,omitempty"` // background delivery: post, focus, attach, sendtimeout, char
	Strict      bool    `json:"strict,omitempty"`
	TypeDelayMs float64 `json:"type_delay_ms,omitempty"`
	KeepAlive   string  `json:"keep_alive,omitempty"` // keepalive: on, off or status
	EveryMs     int64   `json:"every_ms,omitempty"`   // keepalive on: quiet time before a ping
	ForMs       int64   `json:"for_ms,omitempty"`     // keepalive on: when it ends by itself (0 = no end)
}

type hubReply struct {
	OK        bool   `json:"ok"`
	Data      []byte `json:"data,omitempty"`
	Err       string `json:"err,omitempty"`
	Session   uint64 `json:"session,omitempty"`
	Reused    bool   `json:"reused,omitempty"`
	ConnectMs int64  `json:"connect_ms,omitempty"`
	CallMs    int64  `json:"call_ms,omitempty"`
	QueuedMs  int64  `json:"queued_ms,omitempty"`
	Status    string `json:"status,omitempty"`
	Input     string `json:"input,omitempty"`     // how the session types: foreground or background
	Fallback  string `json:"fallback,omitempty"`  // auto: the connect step at which background failed
	Technique string `json:"technique,omitempty"` // background: how the session's keys are posted
	Helper    string `json:"helper,omitempty"`    // the helper's goui build, from its hello (helperUnreported: an older helper)
}

func hubSocketPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.TempDir()
	}
	return filepath.Join(home, "goui", "hub.sock")
}

func hubSocketPathDir() string { return filepath.Dir(hubSocketPath()) }

func hubLogPath() string { return filepath.Join(filepath.Dir(hubSocketPath()), "hub.log") }

// ---- server ----

type hubJob struct {
	req    hubRequest
	ctx    context.Context
	reply  chan hubReply
	queued time.Time
	// keepAlive marks the hub's own keep-alive ping: it is not counted as a
	// command in the hub status.
	keepAlive bool
}

type hubServer struct {
	// keyMu guards key/auth: the worker reads the key while connection
	// handlers check the auth and reload may replace both.
	keyMu  sync.RWMutex
	key    []byte
	auth   string
	keyGen int // bumped when the key changes, so an old session is not reused

	reuse time.Duration
	idle  time.Duration
	jobs  chan *hubJob
	stats *hubStats
	// locate finds the remote session window for a request (tests replace it).
	locate func(hwnd uintptr) (session, input uintptr, err error)

	// ka is the keep-alive (hub_keepalive.go); isLocked and inUse replace its
	// checks of this PC and the session window in tests.
	ka        keepAlive
	keepEvery time.Duration
	keepFor   time.Duration
	isLocked  func() bool
	inUse     func(session uintptr, within time.Duration) bool

	// stdin routing for the running command, shared with the connection
	// goroutines that carry input requests
	inMu     sync.Mutex
	inCh     chan execInput
	call     string // token of the running call
	early    map[string][]execInput
	finished map[string]time.Time // calls that ended, so late input is refused

	// owned by the worker goroutine
	scripts  scriptsSent
	sess     *rdpbridge.HostSession
	sessKey  string
	lastDone time.Time
}

func (h *hubServer) linkKey() []byte {
	h.keyMu.RLock()
	defer h.keyMu.RUnlock()
	return h.key
}

func (h *hubServer) linkAuth() string {
	h.keyMu.RLock()
	defer h.keyMu.RUnlock()
	return h.auth
}

func (h *hubServer) setLinkKey(key []byte) {
	h.keyMu.Lock()
	defer h.keyMu.Unlock()
	h.key, h.auth = key, rdpbridge.LinkAuth(key)
	h.keyGen++
}

func (h *hubServer) linkKeyGeneration() int {
	h.keyMu.RLock()
	defer h.keyMu.RUnlock()
	return h.keyGen
}

// authMatches compares in constant time so a wrong key learns nothing.
func authMatches(got, want string) bool {
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// linkKeyCandidates lists every configured link key, in precedence order. The
// hub normally uses the first; recovery tries them all because the process
// environment can hold an older value than the Windows environment. Keys that a
// rotation replaced are left out. Tests replace it.
var linkKeyCandidates = func() []envx.Found { return usableLinkKeys(envx.Candidates(linkKeyEnv)) }

// onlyTrustedKeySources is true when a planted HKCU/.env key must not be
// adopted: the hub is elevated, or its token cannot be read (fail closed).
// Tests replace it.
var onlyTrustedKeySources = func() bool {
	elevated, err := w32.IsElevated()
	return err != nil || elevated
}

// authorize accepts the caller's auth. A long-lived hub may have been started
// before the key was set in the Windows environment (or before .env changed),
// so on a mismatch it re-reads the key and adopts it only when the caller
// already knows it.
func (h *hubServer) authorize(auth string) error {
	if authMatches(auth, h.linkAuth()) {
		return nil
	}
	trustedOnly := onlyTrustedKeySources()
	for _, f := range linkKeyCandidates() {
		// A medium-integrity process can write HKCU and .env. An elevated hub
		// must not accept a key from there, or such a process could take it over.
		if trustedOnly && !f.Source.TrustedWhenElevated() {
			continue
		}
		if key, err := rdpbridge.ParseLinkKey(f.Value); err == nil && authMatches(auth, rdpbridge.LinkAuth(key)) {
			h.setLinkKey(key)
			rdpbridge.Logf("hub: link key reloaded from the %s environment", f.Source)
			return nil
		}
	}
	return errors.New("this hub was started with a different link key; stop it with `goui remote hub -stop` and run again")
}

// credentialNames are the environment variables the hub and its services read.
// Only their names and sources are ever reported, never their values.
var credentialNames = []string{
	linkKeyEnv, "GOUI_EDGEAI", "EDGEAI_STATE_DIR", "GOUI_EDGEAI_PROFILE",
	"GOUI_DISK_DIR", "GOUI_PLUGIN_BLOCKLIST", "GOUI_SHELL",
}

// credentialsSummary says which credentials are set and where they come from.
func credentialsSummary() string {
	var parts []string
	for _, e := range envx.Summary(credentialNames) {
		if e.Name == linkKeyEnv && e.Set { // name the source in use, not a replaced one
			if found := linkKeyCandidates(); len(found) > 0 {
				e.Source = found[0].Source
			}
		}
		if e.Set {
			parts = append(parts, e.Name+"="+string(e.Source))
		} else {
			parts = append(parts, e.Name+"=missing")
		}
	}
	return strings.Join(parts, " ")
}

// reloadConfig re-reads the link key from every configured source, in
// precedence order, and adopts the first value that differs from the one in
// use. Trying all of them matters because the process environment can hold an
// older value than the Windows environment or .env. It reports only the names
// that changed, never values.
func (h *hubServer) reloadConfig() ([]string, error) {
	cands := linkKeyCandidates()
	if len(cands) == 0 {
		return nil, fmt.Errorf("%s is not set (process, .env next to goui.exe, Windows user or machine environment)", linkKeyEnv)
	}
	trustedOnly := onlyTrustedKeySources()
	var bad, blocked []envx.Source
	for _, f := range cands {
		key, err := rdpbridge.ParseLinkKey(f.Value)
		if err != nil {
			bad = append(bad, f.Source)
			continue
		}
		if authMatches(rdpbridge.LinkAuth(key), h.linkAuth()) {
			continue // this source already matches what the hub uses
		}
		if trustedOnly && !f.Source.TrustedWhenElevated() {
			blocked = append(blocked, f.Source)
			continue
		}
		h.setLinkKey(key)
		return []string{linkKeyEnv}, nil
	}
	if len(bad) > 0 {
		return nil, fmt.Errorf("%s is malformed in the %s environment (want 64 hex characters)", linkKeyEnv, joinSources(bad))
	}
	if len(blocked) > 0 {
		return nil, fmt.Errorf("%s differs in the %s environment, but an elevated hub only adopts its own process environment or the machine environment", linkKeyEnv, joinSources(blocked))
	}
	return nil, nil
}

func joinSources(sources []envx.Source) string {
	parts := make([]string, len(sources))
	for i, s := range sources {
		parts[i] = string(s)
	}
	return strings.Join(parts, ", ")
}

// inputQueueSize bounds stdin lines buffered for one command (and early ones).
const inputQueueSize = 64

// execInput is one stdin line (or EOF) for the running remote command.
type execInput struct {
	data string
	eof  bool
}

// inputSender is the part of a host session the input pump needs.
type inputSender interface {
	SendInput(ctx context.Context, id uint32, data string) error
	SendInputEOF(ctx context.Context, id uint32) error
}

// handleInput routes a stdin line to the call that owns it: the running call
// gets it directly, a queued call has it buffered until it starts, and a call
// that already ended refuses it. It never touches the session itself: only the
// pump does.
func (h *hubServer) handleInput(req hubRequest) hubReply {
	item := execInput{data: req.Data, eof: req.EOF}
	h.inMu.Lock()
	defer h.inMu.Unlock()
	if _, ok := h.finished[req.Call]; ok {
		return hubReply{Err: "the call for this input has already ended"}
	}
	if h.inCh != nil && req.Call == h.call {
		select {
		case h.inCh <- item:
			return hubReply{OK: true}
		default:
			return hubReply{Err: hubInputFull}
		}
	}
	// Buffered for a call that is queued (or has not started yet).
	if h.early == nil {
		h.early = map[string][]execInput{}
	}
	if len(h.early[req.Call]) >= inputQueueSize {
		return hubReply{Err: hubInputFull}
	}
	h.early[req.Call] = append(h.early[req.Call], item)
	return hubReply{OK: true}
}

// hubInputFull is the hub's reply when a call's input mailbox is full; it is
// the one input error worth retrying.
const hubInputFull = "input buffer full"

// retryableHubInputErr reports whether an input reply error is transient: the
// hub is up but the call's mailbox is momentarily full.
func retryableHubInputErr(msg string) bool {
	return strings.Contains(msg, hubInputFull)
}

// sendHubInput delivers one input item to the running call through exchange,
// retrying transient replies (mailbox full) with capped backoff until ctx ends.
func sendHubInput(ctx context.Context, exchange func(hubRequest) (hubReply, error), req hubRequest) error {
	delay := 200 * time.Millisecond
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rep, err := exchange(req)
		if err == nil && rep.Err == "" {
			return nil
		}
		if err == nil && !retryableHubInputErr(rep.Err) {
			return errors.New(rep.Err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		if delay < 2*time.Second {
			delay *= 2
			if delay > 2*time.Second {
				delay = 2 * time.Second
			}
		}
	}
}

// beginInput installs the stdin channel for the call identified by token and
// flushes only that call's early lines.
func (h *hubServer) beginInput(token string) chan execInput {
	inCh := make(chan execInput, inputQueueSize)
	h.inMu.Lock()
	delete(h.finished, token) // a retried call reuses its token
	// Invariant: handleInput caps early[token] at inputQueueSize, the channel
	// capacity, so this flush cannot block while holding inMu.
	for _, item := range h.early[token] {
		inCh <- item
	}
	delete(h.early, token)
	h.inCh, h.call = inCh, token
	h.inMu.Unlock()
	return inCh
}

// pruneFinishedLocked forgets calls that ended long ago. h.inMu must be held.
func (h *hubServer) pruneFinishedLocked() {
	for k, at := range h.finished {
		if time.Since(at) > time.Minute {
			delete(h.finished, k)
		}
	}
}

// abandonInput drops buffered input for a call that will never begin (failed
// to connect, refused, cancelled while queued) and refuses late lines.
func (h *hubServer) abandonInput(token string) {
	if token == "" {
		return
	}
	h.inMu.Lock()
	delete(h.early, token)
	if h.finished == nil {
		h.finished = map[string]time.Time{}
	}
	h.finished[token] = time.Now()
	h.pruneFinishedLocked()
	h.inMu.Unlock()
}

// endInput stops accepting input for the call and closes the pump's channel.
func (h *hubServer) endInput(token string, inCh chan execInput) {
	h.inMu.Lock()
	if h.call == token {
		h.inCh, h.call = nil, ""
	}
	delete(h.early, token)
	if h.finished == nil {
		h.finished = map[string]time.Time{}
	}
	h.finished[token] = time.Now()
	h.pruneFinishedLocked() // late senders stop after a few seconds
	h.inMu.Unlock()
	close(inCh)
}

// inputPump forwards stdin lines to the running command once its exec id is
// known (idCh), buffering lines that arrive earlier. On channel close it sends
// EOF so the remote handler can finish.
func inputPump(ctx context.Context, sess inputSender, in <-chan execInput, idCh <-chan uint32, done chan<- struct{}) {
	defer close(done)
	var id uint32
	haveID := false
	var buf []execInput
	// Bounded by the command's own context only: a shorter limit would cut off
	// the typing of a line, and the last line (EOF) has no later send to finish it.
	deliver := func(item execInput) {
		var err error
		if item.eof {
			err = sess.SendInputEOF(ctx, id)
		} else {
			err = sess.SendInput(ctx, id, item.data)
		}
		if err != nil {
			rdpbridge.Logf("hub: input delivery failed: %v", err)
		}
	}
	for {
		select {
		case got, ok := <-idCh:
			if !ok {
				idCh = nil
				continue
			}
			id, haveID = got, true
			idCh = nil
			for _, item := range buf {
				deliver(item)
			}
			buf = nil
		case item, ok := <-in:
			if !ok {
				if haveID {
					deliver(execInput{eof: true})
				}
				return
			}
			if haveID {
				deliver(item)
			} else {
				buf = append(buf, item)
			}
		}
	}
}

// locateSession is the real window lookup.
func locateSession(hwnd uintptr) (uintptr, uintptr, error) {
	session, err := findSession(hwnd)
	if err != nil {
		return 0, 0, err
	}
	input := rdpbridge.FindInputWindow(session)
	if input == 0 {
		if p := remotedesktop.SessionBlocker(session); p != nil {
			detail := p.Text
			if detail == "" {
				detail = p.Title
			}
			return 0, 0, fmt.Errorf("remote session is %s: %s", p.State, detail)
		}
		return 0, 0, errors.New("remote session input window not found; is the session open and not minimized?")
	}
	return session, input, nil
}

func (h *hubServer) dropSession(say bool) {
	if h.sess == nil {
		return
	}
	s := h.sess
	h.sess = nil
	h.stats.setSession(false)
	if say {
		rdpbridge.Logf("hub: closing the session")
	}
	_ = s.Close()
}

// hostOptionsFromRequest reads a request's input settings. A request from an
// older CLI has no Input, only Posted. An unknown mode or technique is refused
// rather than replaced by a default.
func hostOptionsFromRequest(req hubRequest) (rdpbridge.HostOptions, error) {
	mode := rdpbridge.InputForeground
	if req.Input != "" {
		m, err := rdpbridge.ParseInputMode(req.Input)
		if err != nil {
			return rdpbridge.HostOptions{}, err
		}
		mode = m
	} else if req.Posted {
		mode = rdpbridge.InputBackground
	}
	tech, err := rdpbridge.ParseInputTechnique(req.Technique)
	if err != nil {
		return rdpbridge.HostOptions{}, err
	}
	return rdpbridge.HostOptions{Input: mode, Technique: tech}, nil
}

// hubInputKey names the input settings a session was requested with, as part
// of the reuse key. A session is never reused for another mode: background
// checks at connect that the helper decodes lower-case lines, and a session
// opened in the foreground skipped that check. An auto session keeps what it
// settled on at connect, so the next auto command reuses a fallback instead of
// trying background again. The technique matters only for posted input.
func hubInputKey(o rdpbridge.HostOptions) string {
	switch o.Input {
	case rdpbridge.InputForeground:
		return "fg"
	case rdpbridge.InputBackground:
		return "bg-" + o.Technique.String()
	}
	return "auto-" + o.Technique.String()
}

// ensure returns a session for req: the open one when it is recent enough and
// was made with the same window, code and input settings, otherwise a new one.
func (h *hubServer) ensure(ctx context.Context, req hubRequest, opts rdpbridge.HostOptions, module, quiet int, resistance string) (sess *rdpbridge.HostSession, session uintptr, reused bool, connectMs int64, err error) {
	res, err := visualcode.ParseResistance(resistance)
	if err != nil {
		return nil, 0, false, 0, err
	}
	params, err := rdpbridge.CodeParams(module, quiet, res)
	if err != nil {
		return nil, 0, false, 0, err
	}
	session, input, err := h.locate(uintptr(req.Hwnd))
	if err != nil {
		return nil, 0, false, 0, err
	}
	k := fmt.Sprintf("%x/%d/%d/%s/%d/%s", session, module, quiet, res, h.linkKeyGeneration(), hubInputKey(opts))
	if h.sess != nil && h.sess.Alive() && h.sessKey == k && time.Since(h.lastDone) < h.reuse {
		h.sess.SendTimeout = 8 * time.Second
		return h.sess, session, true, 0, nil
	}
	h.dropSession(false)
	t0 := time.Now()
	rdpbridge.Stats.Reset()
	s, err := rdpbridge.ConnectHost(ctx, session, input, h.linkKey(), params, opts)
	if err != nil {
		return nil, 0, false, 0, err
	}
	s.SendTimeout = 0
	h.sess, h.sessKey = s, k
	h.stats.connected()
	h.stats.setSession(true)
	return s, session, false, time.Since(t0).Milliseconds(), nil
}

// run runs one command and records it in the audit log.
func (h *hubServer) run(job *hubJob) hubReply {
	aud := startRemoteAudit(job.req.Op)
	rep := h.runJob(job, aud)
	var err error
	if !rep.OK {
		err = errors.New(rep.Err)
	}
	aud.done(err)
	return rep
}

func (h *hubServer) runJob(job *hubJob, aud *remoteAudit) hubReply {
	req := job.req
	h.stats.setRunning(true)
	defer h.stats.setRunning(false)
	module, quiet, resistance := req.Module, req.Quiet, req.Resistance
	// The input mode and technique travel to ConnectHost as options and are
	// fixed for the session. An empty technique (an older CLI) means the
	// default; an unknown mode or technique is refused before anything runs.
	opts, err := hostOptionsFromRequest(req)
	if err != nil {
		h.abandonInput(req.Call)
		return hubReply{Err: err.Error(), QueuedMs: time.Since(job.queued).Milliseconds()}
	}
	// Strict is still a process global: every request sets it, and the hub
	// runs one job at a time.
	rdpbridge.SetStrict(req.Strict)
	if module == 0 {
		module = defaultCodeModule
	}
	if quiet == 0 {
		quiet = defaultCodeQuiet
	}
	if req.TypeDelayMs > 0 {
		rdpbridge.SetTypeDelay(time.Duration(req.TypeDelayMs * float64(time.Millisecond)))
	}
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 3 * time.Minute
	}
	ctx, cancel := context.WithTimeout(job.ctx, timeout)
	defer cancel()

	rep := hubReply{QueuedMs: time.Since(job.queued).Milliseconds()}
	for attempt := 0; attempt < 2; attempt++ {
		opts.SkipIfInUse = job.keepAlive
		sess, session, reused, cms, err := h.ensure(ctx, req, opts, module, quiet, resistance)
		if err != nil {
			h.abandonInput(req.Call)
			rep.Err = err.Error()
			return rep
		}
		rep.Session, rep.Reused, rep.ConnectMs = uint64(session), reused, cms
		aud.connected(session, sess)
		rep.Input, rep.Fallback, rep.Technique = sessionInputFields(sess)
		rep.Helper = helperBuild(sess)
		if err := checkHelperOffers(sess, req.Op); err != nil {
			sess.Release()
			h.abandonInput(req.Call)
			rep.Err = err.Error()
			return rep
		}
		if h.ka.autoStart(time.Now(), h.keepEvery, h.keepFor, req) {
			rdpbridge.Logf("hub: %s", h.ka.status(time.Now()))
		}
		t0 := time.Now()
		var res rdpbridge.Result
		inCh := h.beginInput(req.Call)
		idCh := make(chan uint32, 4)
		pumpDone := make(chan struct{})
		go inputPump(ctx, sess, inCh, idCh, pumpDone)
		_, _, _ = h.scripts.callScript(req.Op, req.Arg, func(arg string) ([]byte, bool, error) {
			res, err = sess.CallWithInputStream(ctx, req.Op, arg, nil, func(id uint32) {
				select {
				case idCh <- id:
				default: // a retried call keeps the first id
				}
			})
			if err != nil {
				return nil, false, err
			}
			return res.Data, res.OK, nil
		})
		h.endInput(req.Call, inCh)
		select {
		case <-pumpDone:
		case <-time.After(3 * time.Second):
			rdpbridge.Logf("hub: input pump did not drain in time")
		}
		rep.CallMs = time.Since(t0).Milliseconds()
		h.lastDone = time.Now()
		if err != nil {
			if attempt == 0 && mayResend(err, reused, job.keepAlive, req.Op) {
				// The kept-open session failed before the command left (or it was
				// the hub's ping): start over with a fresh one and send it again.
				rdpbridge.Logf("hub: the open session is gone (%v), reconnecting", err)
				h.dropSession(false)
				continue
			}
			h.dropSession(false) // do not reuse a session that just failed
			rep.Err = err.Error()
			return rep
		}
		sess.Release() // the user's own window comes back until the next command
		if !res.OK {
			rep.Err = "helper: " + string(res.Data)
			return rep
		}
		if !job.keepAlive {
			h.stats.commandDone() // a successful command, not a retried attempt
		}
		rep.OK, rep.Data = true, res.Data
		return rep
	}
	rep.Err = "could not reconnect to the helper"
	return rep
}

// mayResend reports whether a failed command may be sent again on a new session
// without the risk of running it twice: it went to a kept-open session and
// either nothing of it was written or it is the hub's own ping. A stream cannot
// replay its stdin.
func mayResend(err error, reused, keepAlive bool, op uint8) bool {
	var ns *rdpbridge.NotSentError
	return reused && errors.As(err, &ns) && (keepAlive || !ns.MaybeDelivered()) && !rdpbridge.IsStreamOp(op)
}

// reloadJob runs on the worker (it may drop the session) and answers a
// "reload" hub request.
func (h *hubServer) reloadJob() hubReply {
	changed, err := h.reloadConfig()
	if err != nil {
		return hubReply{Err: err.Error()}
	}
	h.dropSession(true)
	if len(changed) == 0 {
		return hubReply{OK: true, Status: "nothing changed; the session was closed so the next command reconnects"}
	}
	return hubReply{OK: true, Status: "reloaded " + strings.Join(changed, ", ") + "; the session was closed so the next command reconnects"}
}

func (h *hubServer) worker(ctx context.Context, stop context.CancelFunc) {
	tk := time.NewTicker(time.Second)
	defer tk.Stop()
	lastActive := time.Now()
	for {
		select {
		case <-ctx.Done():
			h.dropSession(true)
			return
		case job := <-h.jobs:
			h.stats.setQueued(len(h.jobs))
			if job.ctx.Err() != nil {
				h.abandonInput(job.req.Call)
				job.reply <- hubReply{Err: "cancelled before it started"}
				continue
			}
			if job.req.Cmd == "reload" {
				job.reply <- h.reloadJob()
				h.stats.setQueued(len(h.jobs))
				lastActive = time.Now()
				continue
			}
			rep := h.run(job)
			var reached *hubRequest
			if rep.Session != 0 {
				reached = &job.req // the keep-alive pings where commands work
			}
			h.ka.activity(time.Now(), reached)
			job.reply <- rep
			h.stats.setQueued(len(h.jobs))
			lastActive = time.Now()
		case <-tk.C:
			if h.sess != nil && (!h.sess.Alive() || time.Since(h.lastDone) >= h.reuse) {
				h.dropSession(true) // free the helper and give the window back
			}
			if h.keepAliveTick(ctx) {
				lastActive = time.Now()
			}
			// A hub keeping the session alive stays up: it exits only when
			// keep-alive is off (or has ended) and the idle time has passed.
			if h.sess == nil && h.idle > 0 && !h.ka.enabled() && time.Since(lastActive) >= h.idle {
				rdpbridge.Logf("hub: idle for %v, exiting", h.idle)
				stop()
			}
		}
	}
}

// listen serves requests on ln until ctx ends, running commands one at a time.
func (h *hubServer) listen(ctx context.Context, stop context.CancelFunc, ln net.Listener) {
	go func() { <-ctx.Done(); ln.Close() }()
	go h.serve(ctx, stop, ln)
	h.worker(ctx, stop)
}

func (h *hubServer) serve(ctx context.Context, stop context.CancelFunc, ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go h.handle(ctx, stop, c)
	}
}

func (h *hubServer) handle(ctx context.Context, stop context.CancelFunc, c net.Conn) {
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	r := bufio.NewReader(c)
	line, err := r.ReadBytes('\n')
	if err != nil {
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	var req hubRequest
	reply := func(rep hubReply) { b, _ := json.Marshal(rep); _, _ = c.Write(append(b, '\n')) }
	if json.Unmarshal(line, &req) != nil {
		reply(hubReply{Err: "bad request"})
		return
	}
	if err := h.authorize(req.Auth); err != nil {
		reply(hubReply{Err: err.Error()})
		return
	}
	switch req.Cmd {
	case "status":
		reply(hubReply{OK: true, Status: h.stats.String() + "; " + h.ka.status(time.Now())})
		return
	case "keepalive":
		reply(h.keepAliveRequest(req))
		return
	case "stop":
		reply(hubReply{OK: true, Status: "stopping"})
		stop()
		return
	case "credentials":
		reply(hubReply{OK: true, Status: credentialsSummary()})
		return
	case "input":
		reply(h.handleInput(req))
		return
	case "call", "reload":
	default:
		reply(hubReply{Err: "unknown command"})
		return
	}
	// The job is cancelled if the client goes away (Ctrl+C): the connection then
	// reads EOF.
	jctx, jcancel := context.WithCancel(ctx)
	defer jcancel()
	go func() { _, _ = r.Peek(1); jcancel() }()
	job := &hubJob{req: req, ctx: jctx, reply: make(chan hubReply, 1), queued: time.Now()}
	select {
	case h.jobs <- job:
		h.stats.setQueued(len(h.jobs)) // the worker's own updates cover the rest
	case <-ctx.Done():
		return
	}
	select {
	case rep := <-job.reply:
		reply(rep)
	case <-ctx.Done():
	}
}

func cmdRemoteHub(args []string) error {
	var reuse, idle time.Duration
	var doStop, doStatus, doReload, doCredentials bool
	var stopKey string
	fs := newFlagSet("remote hub")
	fs.DurationVar(&reuse, "reuse", 15*time.Second, "keep the session open this long after a command so the next one skips connecting; then say goodbye (keep it under the helper's -session-timeout)")
	fs.DurationVar(&idle, "idle", 30*time.Minute, "exit after this long with no commands and no open session (0 = never)")
	fs.BoolVar(&doStop, "stop", false, "stop the running hub")
	fs.BoolVar(&doStatus, "status", false, "say whether the hub is running")
	fs.BoolVar(&doReload, "reload", false, "re-read credentials (.env, Windows environment) and plugin manifests, then close the session so the next command reconnects")
	fs.BoolVar(&doCredentials, "credentials", false, "show which credential variables are set and where they come from (never their values)")
	fs.StringVar(&stopKey, "stop-key", "insert", "press this key five times quickly to stop the hub at once")
	strict := fs.Bool("strict", envBool("GOUI_STRICT"), "never press Enter unless the remote screen was just verified; text typed into the wrong window is reverted with Ctrl+Z (env GOUI_STRICT)")
	var diskDir, diskRecv string
	fs.StringVar(&diskDir, "disk-dir", "", "run the disk collector on this folder (the one the RDP client redirects, e.g. G:\\goui-disk); env GOUI_DISK_DIR")
	fs.StringVar(&diskRecv, "disk-recv", "", "where received results are kept (default %LOCALAPPDATA%\\goui\\disk\\recv)")
	keepAliveEvery, keepAliveFor := addKeepAliveHubFlags(fs)
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	rdpbridge.SetStrict(*strict)
	if diskDir == "" {
		if v, _, ok := envx.Lookup("GOUI_DISK_DIR"); ok {
			diskDir = v
		}
	}
	key, err := linkKey()
	if err != nil {
		return err
	}
	auth := rdpbridge.LinkAuth(key)
	if doStop || doStatus || doReload || doCredentials {
		cmd := "status"
		switch {
		case doStop:
			cmd = "stop"
		case doReload:
			cmd = "reload"
		case doCredentials:
			cmd = "credentials"
		}
		wait := 5 * time.Second
		if cmd == "reload" {
			wait = 30 * time.Second // it waits behind the running command
		}
		rep, err := hubExchange(hubRequest{Cmd: cmd, Auth: auth}, wait)
		if err != nil {
			var de *hubDialError
			if errors.As(err, &de) {
				fmt.Println("hub is not running")
				return nil
			}
			return err // the hub is running but did not answer in time
		}
		if rep.Err != "" {
			return errors.New(rep.Err)
		}
		fmt.Println("hub:", rep.Status)
		return nil
	}
	stopVK, err := parseStopKey(stopKey)
	if err != nil {
		return err
	}
	// Already running? Then there is nothing to do.
	if c, err := net.DialTimeout("unix", hubSocketPath(), time.Second); err == nil {
		c.Close()
		fmt.Fprintln(os.Stderr, "goui hub: already running")
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(hubSocketPath()), 0o700); err != nil {
		return err
	}
	_ = os.Remove(hubSocketPath()) // a stale file from a hub that did not exit cleanly
	ln, err := net.Listen("unix", hubSocketPath())
	if err != nil {
		return err
	}
	defer ln.Close()
	if rec, rerr := rdpbridge.StartRecorder("host"); rerr == nil {
		defer rec.Stop()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go pauseHotkey(ctx)
	go emergencyStop(ctx, stopVK, false)
	if diskDir != "" {
		col, err := startCollector(key, diskDir, diskRecv)
		if err != nil {
			return err
		}
		defer col.Close()
		rdpbridge.Logf("hub: disk collector on %s", diskDir)
	}
	h := &hubServer{key: key, auth: auth, reuse: reuse, idle: idle, jobs: make(chan *hubJob, 64), stats: newHubStats(reuse), locate: locateSession}
	rdpbridge.Logf("hub: started (key fingerprint %s), session kept %v after the last command", fingerprint(key), reuse)
	h.startKeepAliveFromFlags(*keepAliveEvery, *keepAliveFor)
	h.listen(ctx, stop, ln)
	rdpbridge.Logf("hub: stopped")
	return nil
}

func fingerprint(key []byte) string { return rdpbridge.KeyFingerprint(key) }

// ---- client ----

// hubDialError means the hub is not reachable, so the request was definitely
// not delivered and may be retried after starting the hub.
type hubDialError struct{ err error }

func (e *hubDialError) Error() string { return e.err.Error() }
func (e *hubDialError) Unwrap() error { return e.err }

func hubExchange(req hubRequest, wait time.Duration) (hubReply, error) {
	c, err := net.DialTimeout("unix", hubSocketPath(), 2*time.Second)
	if err != nil {
		return hubReply{}, &hubDialError{err: err}
	}
	defer c.Close()
	b, _ := json.Marshal(req)
	if _, err := c.Write(append(b, '\n')); err != nil {
		return hubReply{}, err
	}
	_ = c.SetReadDeadline(time.Now().Add(wait))
	line, err := bufio.NewReader(c).ReadBytes('\n')
	if err != nil {
		return hubReply{}, err
	}
	var rep hubReply
	if err := json.Unmarshal(line, &rep); err != nil {
		return hubReply{}, err
	}
	return rep, nil
}

// hubSysProcAttr is how the background hub is spawned: detached, in its own
// process group, and without HideWindow. DETACHED_PROCESS already means no
// console window, so HideWindow is not needed - and it is harmful: it makes
// Windows start the process with a hidden show-state, and the first ShowWindow
// call the process makes then uses that state instead of the one it passed. The
// hub's first ShowWindow is bringing the remote session forward, so a hidden
// hub hid the user's Remote Desktop window on its first command.
func hubSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: 0x00000008 | 0x00000200} // DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP
}

// startHub launches the hub as a detached background process with the same
// environment (so it has the link key) and waits until it listens.
func startHub() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(hubLogPath()), 0o700); err != nil {
		return err
	}
	logf, err := os.OpenFile(hubLogPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	cmd := exec.Command(exe, "remote", "hub")
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = hubSysProcAttr()
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if c, err := net.DialTimeout("unix", hubSocketPath(), 300*time.Millisecond); err == nil {
			c.Close()
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return fmt.Errorf("the hub did not start (see %s)", hubLogPath())
}

// runViaHub sends one command to the hub (starting it if needed) and prints the
// result the same way a direct run would. helper, when set, receives the
// helper's goui build as the hub reports it.
func runViaHub(call remoteCall, req hubRequest, showStats bool, helper *string) error {
	key, err := linkKey()
	if err != nil {
		return err
	}
	req.Cmd, req.Auth, req.Op, req.Arg = "call", rdpbridge.LinkAuth(key), call.op, call.arg
	// A per-call token routes input requests to this call only, so one client's
	// EOF can never close another call's stdin.
	req.Call = inputToken()
	// Input requests for a stream op: piped stdin is forwarded line by line
	// and EOF is sent when it closes; with no piped stdin EOF is sent at once
	// so a script reading stdin never blocks. The hub buffers requests that
	// arrive before the command starts. Non-stream ops get no input at all.
	sendInput := func(ctx context.Context, auth, callID, line string, eof bool) error {
		return sendHubInput(ctx, func(r hubRequest) (hubReply, error) {
			return hubExchange(r, 10*time.Second)
		}, hubRequest{Cmd: "input", Auth: auth, Call: callID, Data: line, EOF: eof})
	}
	inCtx, inCancel := context.WithCancel(context.Background())
	defer inCancel()
	if rdpbridge.IsStreamOp(call.op) {
		auth, callID := req.Auth, req.Call
		if stdinIsPiped(os.Stdin) {
			go forwardInput(inCtx, stdinLines(os.Stdin), func(line string, eof bool) error {
				return sendInput(inCtx, auth, callID, line, eof)
			})
		} else {
			go func() { _ = sendInput(inCtx, auth, callID, "", true) }()
		}
	}
	wait := time.Duration(req.TimeoutMs)*time.Millisecond + 30*time.Second
	rep, err := hubExchange(req, wait)
	if err != nil {
		// Only a dial failure proves the request was not delivered: start the
		// hub and try once. Any other error may mean it already ran.
		var de *hubDialError
		if !errors.As(err, &de) {
			return err
		}
		if serr := startHub(); serr != nil {
			return fmt.Errorf("hub: %w", serr)
		}
		if rep, err = hubExchange(req, wait); err != nil {
			return fmt.Errorf("hub: %w", err)
		}
	}
	if showStats {
		how := "new session"
		if rep.Reused {
			how = "session reused"
		}
		fmt.Fprintf(os.Stderr, "goui: hub: %s%s, connect %.1fs, command %.1fs, queued %.1fs\n", how, inputNote(rep), float64(rep.ConnectMs)/1000, float64(rep.CallMs)/1000, float64(rep.QueuedMs)/1000)
		if note := helperNote(rep.Helper, buildCommit()); note != "" {
			fmt.Fprintf(os.Stderr, "goui: %s\n", note)
		}
	}
	if helper != nil {
		*helper = rep.Helper
	}
	if rep.Err != "" {
		// An older helper is a common cause of a refusal: say so in the error,
		// which is the line a caller (the MCP tools) shows.
		return withHelperNote(errors.New(rep.Err), helperNote(rep.Helper, buildCommit()))
	}
	return call.render(rep.Data, uintptr(rep.Session))
}

// helperUnreported is the hub's word for a helper whose hello carries no
// build: one from before builds were reported, so older than this host.
const helperUnreported = "unreported"

// helperBuild is the goui build the session's helper reported in its hello.
func helperBuild(s *rdpbridge.HostSession) string {
	if b := s.HelperHello().Build; b != "" {
		return b
	}
	return helperUnreported
}

// helperNote says that the helper runs another goui build than this one, and
// how to update it; empty when the builds match or either is not known (an
// older hub reports none; a build without version control is "unknown").
func helperNote(helper, own string) string {
	switch {
	case helper == "" || helper == own || own == "unknown":
		return ""
	case helper == helperUnreported:
		return "the helper runs an older goui build than this one (" + own + "); update it with goui remote update, or the goui_remote_update MCP tool"
	}
	return "the helper runs goui build " + helper + ", this goui is " + own + "; goui remote update (or the goui_remote_update MCP tool) installs this build there"
}

// inputNote says how a hub session types, for the status line: empty for an
// older hub that does not report it.
func inputNote(rep hubReply) string {
	switch {
	case rep.Input == "":
		return ""
	case rep.Fallback != "":
		return fmt.Sprintf(" (%s input: background failed at the %s step)", rep.Input, rep.Fallback)
	case rep.Technique != "":
		return " (" + rep.Input + " input, " + rep.Technique + ")"
	}
	return " (" + rep.Input + " input)"
}

// sessionInputFields are how a session types, for the hub reply: its input
// mode, the step auto fell back at, and for background input the technique
// its keys are posted with.
func sessionInputFields(s *rdpbridge.HostSession) (input, fallback, technique string) {
	if s.InputMode() == rdpbridge.InputBackground {
		technique = s.Technique().String()
	}
	return s.InputMode().String(), s.Fallback(), technique
}
