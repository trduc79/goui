package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
	"sync"
	"time"

	"goui/internal/rdpbridge"
	"goui/internal/w32"
)

// Keep-alive. The remote VM's idle policy (a Remote Desktop / AVD idle session
// limit, or the screen lock) counts keyboard and mouse input that arrives
// through the Remote Desktop client. goui's own typing is such input, so while
// goui is in use the session stays up; after a long quiet spell the VM
// disconnects or signs out, and the helper has to be started again by hand.
//
// Keep-alive starts automatically after the hub first reaches the helper. The
// hub pings when the remote window has been inactive for the interval, or the
// session is foreground and the whole PC has been idle for that long. It is
// the ordinary ping: background input only (it never brings the session
// forward, whatever -input says), safe typing (keys go out only while the
// billboard is seen focused, so nothing is typed into another window),
// recorded in the remote audit log like any command. It waits while this PC
// is locked or while a person is actively using the foreground session.

const (
	defaultKeepAliveEvery = 5 * time.Minute
	defaultKeepAliveFor   = 8 * time.Hour
	minKeepAliveEvery     = 30 * time.Second
	maxKeepAliveEvery     = time.Hour
	keepAlivePingTimeout  = time.Minute
)

// keepAlive is the hub's keep-alive state. The worker reads and changes it on
// every tick; the connection handlers turn it on and off and read its status,
// so it has its own lock and a status request never waits behind a command.
// The zero value is off.
type keepAlive struct {
	mu       sync.Mutex
	every    time.Duration // quiet time before a ping; 0 = off
	until    time.Time     // when keep-alive ends by itself; zero = never
	tmpl     hubRequest    // the ping request: window, code and input settings
	last     time.Time     // last activity: a command, a ping, or the person in the session
	lastPing time.Time
	lastErr  string // the last ping's error; empty when it answered
	pings    int
	fails    int
	waiting  string // why a due ping is held back (this PC is locked)
	ended    string // why keep-alive went off by itself
	// autoSuppressed is set by a manual off or an expired configured period.
	// A later successful helper connection must not silently turn it back on.
	autoSuppressed bool
}

// checkKeepAlive refuses an interval or period keep-alive cannot use. A period
// of 0 means no end.
func checkKeepAlive(every, period time.Duration) error {
	if every < minKeepAliveEvery || every > maxKeepAliveEvery {
		return fmt.Errorf("keep-alive interval %v: use %v to %v (under the VM's idle limit)", every, minKeepAliveEvery, maxKeepAliveEvery)
	}
	if period < 0 {
		return fmt.Errorf("keep-alive period %v: use a positive duration, or 0 for no end", period)
	}
	return nil
}

// keepAliveTemplate is the ping the keep-alive sends, made from the window,
// code and input settings of req (a command, or the request that turned
// keep-alive on). The input is always background: a keep-alive runs while
// nobody watches and must never bring the session forward.
func keepAliveTemplate(req hubRequest) hubRequest {
	return hubRequest{
		Cmd:         "call",
		Op:          rdpbridge.ExecLinkPing,
		TimeoutMs:   int(keepAlivePingTimeout / time.Millisecond),
		Hwnd:        req.Hwnd,
		Module:      req.Module,
		Quiet:       req.Quiet,
		Resistance:  req.Resistance,
		Input:       rdpbridge.InputBackground.String(),
		Posted:      true,
		Technique:   req.Technique,
		Strict:      req.Strict,
		TypeDelayMs: req.TypeDelayMs,
	}
}

// start turns keep-alive on. A period of 0 means no end. The first ping is
// due one interval after the last activity, or after now when there was none.
func (k *keepAlive) start(now time.Time, every, period time.Duration, from hubRequest) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.every, k.tmpl = every, keepAliveTemplate(from)
	k.until = time.Time{}
	if period > 0 {
		k.until = now.Add(period)
	}
	if k.last.IsZero() {
		k.last = now
	}
	k.lastPing, k.lastErr, k.pings, k.fails, k.waiting, k.ended = time.Time{}, "", 0, 0, "", ""
	k.autoSuppressed = false
}

// autoStart enables keep-alive after the first successful helper connection.
// It is a no-op when disabled by configuration, already enabled, or explicitly
// stopped by the user or an expired period.
func (k *keepAlive) autoStart(now time.Time, every, period time.Duration, from hubRequest) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	if every == 0 || k.every != 0 || k.autoSuppressed {
		return false
	}
	k.every, k.tmpl = every, keepAliveTemplate(from)
	k.until = time.Time{}
	if period > 0 {
		k.until = now.Add(period)
	}
	k.last = now
	k.lastPing, k.lastErr, k.pings, k.fails, k.waiting, k.ended = time.Time{}, "", 0, 0, "", ""
	return true
}

// stop turns keep-alive off; why, when set, is shown in its status.
func (k *keepAlive) stop(why string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.every, k.waiting, k.ended, k.autoSuppressed = 0, "", why, true
}

func (k *keepAlive) enabled() bool { return k.interval() > 0 }

// interval is the quiet time before a ping; 0 when keep-alive is off.
func (k *keepAlive) interval() time.Duration {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.every
}

// activity records a command at now. When the command reached the helper, its
// settings become the ping's, so the keep-alive follows the window and code
// that work.
func (k *keepAlive) activity(now time.Time, reached *hubRequest) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.last = now
	if reached != nil {
		k.tmpl = keepAliveTemplate(*reached)
	}
}

// due reports whether a ping should be sent now, and returns it. An open
// session means a command ran moments ago, so nothing is due then. At the end
// of the period keep-alive turns itself off and expired is true.
func (k *keepAlive) due(now time.Time, sessionOpen bool) (ping hubRequest, ok, expired bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.every == 0 {
		return hubRequest{}, false, false
	}
	if !k.until.IsZero() && !now.Before(k.until) {
		k.every, k.waiting, k.ended, k.autoSuppressed = 0, "", "its period ended at "+k.until.Format("15:04"), true
		return hubRequest{}, false, true
	}
	if sessionOpen || now.Sub(k.last) < k.every {
		return hubRequest{}, false, false
	}
	return k.tmpl, true, false
}

// hold notes why a due ping is not sent; it is tried again on the next tick.
// It reports whether the reason is new, so the hub logs it once.
func (k *keepAlive) hold(why string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	changed := k.waiting != why
	k.waiting = why
	return changed
}

// personActive records why the due ping is held. It deliberately does not
// reset the timer: the next ticks observe global input idle time and ping as
// soon as the full threshold has elapsed, rather than starting another full
// threshold at the moment the check happened.
func (k *keepAlive) personActive(now time.Time) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.waiting = "the remote session is in front and this PC is in use"
}

// pinged records a ping that ended at now; errText is empty when the helper
// answered.
func (k *keepAlive) pinged(now time.Time, errText string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.last, k.lastPing, k.lastErr, k.waiting = now, now, errText, ""
	k.pings++
	if errText != "" {
		k.fails++
	}
}

// status is keep-alive's state in one line, for the hub status and the
// keepalive command.
func (k *keepAlive) status(now time.Time) string {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.every == 0 {
		if k.ended != "" {
			return "keep-alive off (" + k.ended + ")"
		}
		return "keep-alive off"
	}
	parts := []string{fmt.Sprintf("keep-alive on: a ping after %v with no remote-window activity, or no whole-PC activity while the session is foreground", k.every)}
	if k.until.IsZero() {
		parts = append(parts, "no end")
	} else {
		parts = append(parts, fmt.Sprintf("until %s (%v left)", k.until.Format("15:04"), k.until.Sub(now).Round(time.Minute)))
	}
	switch {
	case k.waiting != "":
		parts = append(parts, "waiting: "+k.waiting)
	case k.lastPing.IsZero():
		parts = append(parts, "no ping yet")
	case k.lastErr != "":
		parts = append(parts, fmt.Sprintf("last ping %v ago FAILED: %s", now.Sub(k.lastPing).Round(time.Second), k.lastErr))
	default:
		parts = append(parts, fmt.Sprintf("last ping %v ago answered", now.Sub(k.lastPing).Round(time.Second)))
	}
	if k.pings > 0 {
		parts = append(parts, fmt.Sprintf("%s, %d failed", count(k.pings, "ping"), k.fails))
	}
	if k.waiting == "" {
		next := k.every - now.Sub(k.last)
		if next < 0 {
			next = 0
		}
		parts = append(parts, fmt.Sprintf("next in about %v", next.Round(time.Second)))
	}
	return strings.Join(parts, "; ")
}

// ---- hub side ----

// pcLocked reports whether this PC is locked (tests replace h.isLocked).
func (h *hubServer) pcLocked() bool {
	if h.isLocked != nil {
		return h.isLocked()
	}
	return w32.WorkstationLocked()
}

// sessionInUse reports whether the person is working in the session: its
// window is in front and the keyboard or mouse was used within d (tests
// replace h.inUse).
func (h *hubServer) sessionInUse(session uintptr, d time.Duration) bool {
	if h.inUse != nil {
		return h.inUse(session, d)
	}
	return w32.IsForegroundWindow(session) && w32.IdleTime() < d
}

// keepAliveTick sends a keep-alive ping when one is due. It runs on the
// worker, so the ping takes its turn like any command. It reports whether a
// ping was sent.
func (h *hubServer) keepAliveTick(ctx context.Context) bool {
	now := time.Now()
	ping, ok, expired := h.ka.due(now, h.sess != nil)
	if expired {
		rdpbridge.Logf("hub: keep-alive ended (%s)", h.ka.status(now))
	}
	if !ok {
		return false
	}
	if h.pcLocked() {
		if h.ka.hold("this PC is locked; goui cannot type until it is unlocked") {
			rdpbridge.Logf("hub: keep-alive waits: this PC is locked")
		}
		return false
	}
	if session, _, err := h.locate(uintptr(ping.Hwnd)); err == nil && h.sessionInUse(session, h.ka.interval()) {
		h.ka.personActive(now) // the VM sees the person's own input
		return false
	}
	ping.Call = inputToken()
	rep := h.run(&hubJob{req: ping, ctx: ctx, queued: now, keepAlive: true})
	if strings.Contains(rep.Err, rdpbridge.ErrSessionInUse.Error()) {
		// Someone is working there, and the VM sees their input.
		h.ka.personActive(time.Now())
		rdpbridge.Logf("hub: keep-alive skipped: the remote session is in use")
		return false
	}
	h.ka.pinged(time.Now(), rep.Err)
	if rep.Err != "" {
		rdpbridge.Logf("hub: keep-alive ping failed: %s", rep.Err)
	} else {
		rdpbridge.Logf("hub: keep-alive ping answered in %d ms", rep.ConnectMs+rep.CallMs)
	}
	return true
}

// keepAliveRequest answers a "keepalive" hub request: on, off or status.
func (h *hubServer) keepAliveRequest(req hubRequest) hubReply {
	now := time.Now()
	switch req.KeepAlive {
	case "on":
		every := time.Duration(req.EveryMs) * time.Millisecond
		period := time.Duration(req.ForMs) * time.Millisecond
		if err := checkKeepAlive(every, period); err != nil {
			return hubReply{Err: err.Error()}
		}
		h.ka.start(now, every, period, req)
		rdpbridge.Logf("hub: %s", h.ka.status(now))
	case "off":
		if h.ka.enabled() {
			h.ka.stop("turned off")
			rdpbridge.Logf("hub: keep-alive turned off")
		}
	case "", "status":
	default:
		return hubReply{Err: fmt.Sprintf("keepalive: unknown action %q (on, off or status)", req.KeepAlive)}
	}
	return hubReply{OK: true, Status: h.ka.status(now)}
}

// startKeepAliveFromFlags configures automatic keep-alive. It starts only
// after a command successfully connects to the helper, so the request supplies
// the actual session window and code settings.
func (h *hubServer) startKeepAliveFromFlags(every, period time.Duration) {
	if every == 0 {
		h.keepEvery, h.keepFor = 0, 0
		return
	}
	if err := checkKeepAlive(every, period); err != nil {
		warnDefault("-keep-alive", every.String(), err, "keep-alive off")
		return
	}
	h.keepEvery, h.keepFor = every, period
	rdpbridge.Logf("hub: keep-alive is automatic after a successful helper connection (ping after %v idle, no end: %v)", every, period == 0)
}

// ---- client ----

// cmdRemoteKeepAlive is goui remote keepalive [on|off|status]: it turns the
// hub's keep-alive on or off, or shows it.
func cmdRemoteKeepAlive(args []string) error {
	const usage = "usage: goui remote keepalive [on|off|status] [-every 5m] [-for 8h] [-hwnd N]"
	action := "status"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action, args = args[0], args[1:]
	}
	fs := newFlagSet("remote keepalive")
	defEvery := envDuration("GOUI_KEEP_ALIVE", 0)
	if defEvery == 0 {
		defEvery = defaultKeepAliveEvery
	}
	every := fs.Duration("every", defEvery, "on: ping the helper after this long without goui or person activity; keep it under the VM's idle limit (30s to 1h; env GOUI_KEEP_ALIVE)")
	period := fs.Duration("for", envDuration("GOUI_KEEP_ALIVE_FOR", defaultKeepAliveFor), "on: turn keep-alive off by itself after this long (0 = only when turned off or the hub stops; env GOUI_KEEP_ALIVE_FOR)")
	hwnd := fs.Uint64("hwnd", 0, "on: remote desktop session window (default: first visible session; a later command's window replaces it)")
	module := fs.Int("module", defaultCodeModule, "on: code module size in px; must match the helper")
	quiet := fs.Int("quiet", defaultCodeQuiet, "on: code quiet zone in modules; must match the helper")
	technique := fs.String("technique", "auto", "on: background input delivery (auto, focus, attach, sendtimeout, post); the keep-alive always types in the background")
	typeDelay := fs.Duration("type-delay", 8*time.Millisecond, "on: pause after each character typed into the session")
	applyLinkFlags := addLinkFlags(fs)
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		if action != "status" || fs.NArg() > 1 {
			return errors.New(usage)
		}
		action = fs.Arg(0)
	}
	switch action {
	case "on", "off", "status":
	default:
		return fmt.Errorf("unknown keepalive action %q\n%s", action, usage)
	}
	resistance, err := applyLinkFlags()
	if err != nil {
		return err
	}
	if action == "on" {
		if err := checkKeepAlive(*every, *period); err != nil {
			return err
		}
		if _, err := rdpbridge.ParseInputTechnique(*technique); err != nil {
			return fmt.Errorf("-technique: %w", err)
		}
	}
	key, err := linkKey()
	if err != nil {
		return err
	}
	req := hubRequest{
		Cmd: "keepalive", Auth: rdpbridge.LinkAuth(key), KeepAlive: action,
		EveryMs: every.Milliseconds(), ForMs: period.Milliseconds(),
		Hwnd: *hwnd, Module: *module, Quiet: *quiet, Resistance: resistance,
		Technique: *technique, Strict: rdpbridge.StrictEnabled(),
		TypeDelayMs: float64(*typeDelay) / float64(time.Millisecond),
	}
	rep, err := hubExchange(req, 5*time.Second)
	var de *hubDialError
	if errors.As(err, &de) {
		if action != "on" {
			fmt.Println("hub is not running, so keep-alive is off")
			return nil
		}
		if err := startHub(); err != nil {
			return err
		}
		rep, err = hubExchange(req, 5*time.Second)
	}
	if err != nil {
		return err
	}
	if rep.Err == "unknown command" {
		return errors.New("the running hub is an older goui build without keep-alive; stop it (goui remote hub -stop) and try again")
	}
	if rep.Err != "" {
		return errors.New(rep.Err)
	}
	fmt.Println(rep.Status)
	return nil
}

// addKeepAliveHubFlags registers the hub's -keep-alive and -keep-alive-for.
func addKeepAliveHubFlags(fs *flag.FlagSet) (every, period *time.Duration) {
	every = fs.Duration("keep-alive", envDuration("GOUI_KEEP_ALIVE", defaultKeepAliveEvery), "after a successful helper connection, ping it after this long with the remote window inactive, or with the whole PC inactive while the session is foreground (0 = off; 30s to 1h; env GOUI_KEEP_ALIVE)")
	period = fs.Duration("keep-alive-for", envDuration("GOUI_KEEP_ALIVE_FOR", 0), "turn automatic keep-alive off by itself after this long (0 = no end; env GOUI_KEEP_ALIVE_FOR)")
	return every, period
}
