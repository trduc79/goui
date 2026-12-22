// Package portal serves the goui web hub: one small JSON API over the agent's
// state (status, running jobs, job history, plugins, logs, hub control) that
// the embedded page in cmd/goui reads.
//
// The portal owns no state of its own. Each endpoint is backed by a function in
// Sources, so the same server can front the MCP agent, the dashboard process or
// a test, and a source that is not provided simply has no route.
package portal

import (
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"goui/internal/audit"
	"goui/internal/jobstore"
)

//go:embed page.html
var pageHTML []byte

// Status is the agent's overall state as the overview page shows it.
type Status struct {
	Version   string  `json:"version,omitempty"`
	Platform  string  `json:"platform,omitempty"`
	Started   string  `json:"started,omitempty"`
	UptimeSec float64 `json:"uptime_sec"`
	Hub       string  `json:"hub,omitempty"`
	Note      string  `json:"note,omitempty"`
}

// Capability is one opt-in plugin capability.
type Capability struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Risk        string `json:"risk,omitempty"`
}

// Plugin is one loaded plugin as the portal lists it.
type Plugin struct {
	Name         string       `json:"name"`
	Source       string       `json:"source,omitempty"`
	Description  string       `json:"description,omitempty"`
	Commands     []string     `json:"commands,omitempty"`
	Capabilities []Capability `json:"capabilities,omitempty"`
	Disabled     bool         `json:"disabled,omitempty"`
}

// PluginCheck is one plugin's availability on this machine.
type PluginCheck struct {
	Name       string `json:"name"`
	Program    string `json:"program,omitempty"`
	Error      string `json:"error,omitempty"`
	HubRunning bool   `json:"hub_running,omitempty"`
	HubPort    int    `json:"hub_port,omitempty"`
}

// Session is one running thing the agent can see: the hub, or a remote
// desktop session window.
type Session struct {
	Kind   string `json:"kind"` // "hub" or "rdp"
	Title  string `json:"title"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

// DiskItem is one result received over the disk path.
type DiskItem struct {
	Job   int    `json:"job"`
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
	State string `json:"state"`
	Rows  int64  `json:"rows,omitempty"`
	Bytes int64  `json:"bytes,omitempty"`
	Error string `json:"error,omitempty"`
}

// Disk is the disk collector's view on this machine.
type Disk struct {
	Dir   string     `json:"dir,omitempty"`
	Items []DiskItem `json:"items"`
	Error string     `json:"error,omitempty"`
}

// Alert is one thing worth a banner: a failed job, a hub that is not running,
// a record that stopped updating.
type Alert struct {
	Level string `json:"level"` // "warn" or "error"
	Text  string `json:"text"`
}

// Radar is the read-only view of the Radar hub: a summary of what it holds.
// The entries stay loose maps because the Radar record shapes are still
// evolving; the page renders the fields it knows.
type Radar struct {
	URL       string           `json:"url,omitempty"`
	Error     string           `json:"error,omitempty"`
	Warnings  []string         `json:"warnings,omitempty"`
	Brief     string           `json:"brief,omitempty"`
	Incidents []map[string]any `json:"incidents"`
	Alerts    []map[string]any `json:"alerts"`
	Columns   int              `json:"columns"`
	Edges     int              `json:"edges"`
}

// Sources are the portal's data providers. A nil field leaves its endpoint out.
type Sources struct {
	// Status reports the process state (uptime, platform, hub).
	Status func() Status
	// Jobs reports the queued and running jobs.
	Jobs func() []jobstore.Record
	// History reports the newest finished jobs, oldest first.
	History func(limit int) []jobstore.Record
	// Plugins reports the plugin manifests that are available.
	Plugins func() []Plugin
	// PluginCheck reports whether each plugin's program and hub exist here.
	PluginCheck func() []PluginCheck
	// PluginSet enables or disables one plugin by name.
	PluginSet func(name string, enabled bool) error
	// Logs returns the last lines of one named log source.
	Logs func(source string, lines int) ([]string, error)
	// Control performs one named action (for example hub status or restart)
	// and returns a short result.
	Control func(action string) (any, error)
	// Metrics reports the performance records behind the metrics page.
	Metrics func() any
	// Sessions reports the hub and the remote session windows.
	Sessions func() []Session
	// Disk reports the results received over the disk path.
	Disk func() Disk
	// Alerts reports what deserves a banner right now.
	Alerts func() []Alert
	// Radar reports the Radar hub's incidents, alerts and map summary.
	Radar func() Radar
	// Submit starts a job from tool arguments and returns its id and state.
	Submit func(args map[string]any) (any, error)
	// Cancel stops one job.
	Cancel func(id uint64) (any, error)
	// Input delivers extra input to a running, input-safe job.
	Input func(id uint64, data string) (any, error)
	// Audit receives one entry for every mutation, after it is attempted.
	Audit func(audit.Entry)
	// AuditLog reports the newest recorded entries, oldest first.
	AuditLog func(limit int) []audit.Entry
}

const (
	defaultLines = 200
	maxLines     = 5000
	defaultLimit = 50
	maxLimit     = 1000
)

// ErrNotFound marks a source error for a missing resource: the handler answers
// 404 instead of 400.
var ErrNotFound = errors.New("not found")

// ShortPath hides the account name in a path for display: the user's home
// folder becomes "~". Anything not under home is returned unchanged.
func ShortPath(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || p == "" {
		return p
	}
	home = strings.TrimRight(home, `\/`)
	if len(p) < len(home) {
		return p
	}
	if !strings.HasPrefix(p, home) && !strings.EqualFold(p[:len(home)], home) {
		return p
	}
	rest := p[len(home):]
	if strings.Trim(rest, `\/`) == "" {
		return "~"
	}
	if rest[0] != '\\' && rest[0] != '/' {
		return p // e.g. C:\Users\AdminOther is not under C:\Users\Admin
	}
	return "~" + rest
}

// TokenAuth wraps h and requires "Authorization: Bearer <token>" for every
// request that changes something (anything but GET and HEAD); reads stay open,
// so the page and status keep working without it. An empty (or blank) token
// disables the check. The token is compared in constant time over its hash, so
// its length does not leak either.
func TokenAuth(token string, h http.Handler) http.Handler {
	token = strings.TrimSpace(token)
	if token == "" {
		return h
	}
	want := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			h.ServeHTTP(w, r)
			return
		}
		scheme, cred, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		got := sha256.Sum256([]byte(strings.TrimSpace(cred)))
		if !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="goui portal"`)
			writeError(w, http.StatusUnauthorized, errors.New("a valid bearer token is required for this action"))
			return
		}
		h.ServeHTTP(w, r)
	})
}

// Register mounts the portal's JSON API on mux. The page itself is served by
// New, or by the caller at "/" when it wants its own routes beside the API.
func Register(mux *http.ServeMux, s Sources) {
	h := handler{s: s}
	mux.HandleFunc("/api", h.routes)
	if s.Status != nil {
		mux.HandleFunc("/api/status", h.get(h.status))
	}
	if s.Jobs != nil {
		allow := "GET, HEAD"
		if s.Submit != nil {
			allow += ", POST"
		}
		mux.HandleFunc("/api/jobs", h.getAllow(h.jobs, allow))
	}
	if s.History != nil {
		mux.HandleFunc("/api/history", h.get(h.history))
	}
	if s.Plugins != nil {
		mux.HandleFunc("/api/plugins", h.get(h.plugins))
	}
	if s.PluginCheck != nil {
		mux.HandleFunc("/api/plugins/check", h.get(h.pluginCheck))
	}
	if s.PluginSet != nil {
		mux.HandleFunc("POST /api/plugins/{name}/enable", h.guarded(h.pluginSet(true)))
		mux.HandleFunc("POST /api/plugins/{name}/disable", h.guarded(h.pluginSet(false)))
	}
	if s.Logs != nil {
		mux.HandleFunc("/api/logs", h.get(h.logs))
	}
	if s.Control != nil {
		mux.HandleFunc("/api/control", h.post(h.control))
	}
	if s.Metrics != nil {
		mux.HandleFunc("/api/metrics", h.get(h.metrics))
	}
	if s.Sessions != nil {
		mux.HandleFunc("/api/sessions", h.get(h.sessions))
	}
	if s.Disk != nil {
		mux.HandleFunc("/api/disk", h.get(h.disk))
	}
	if s.Alerts != nil {
		mux.HandleFunc("/api/alerts", h.get(h.alerts))
	}
	if s.Radar != nil {
		mux.HandleFunc("/api/radar", h.get(h.radar))
	}
	if s.Submit != nil {
		mux.HandleFunc("POST /api/jobs", h.guarded(h.submit))
	}
	if s.Cancel != nil {
		mux.HandleFunc("POST /api/jobs/{id}/cancel", h.guarded(h.cancel))
	}
	if s.Input != nil {
		mux.HandleFunc("POST /api/jobs/{id}/input", h.guarded(h.input))
	}
	if s.AuditLog != nil {
		mux.HandleFunc("/api/audit", h.get(h.auditLog))
	}
}

// New returns the portal's full handler: the JSON API plus the page at "/".
func New(s Sources) *http.ServeMux {
	mux := http.NewServeMux()
	Register(mux, s)
	mux.HandleFunc("/", page)
	return mux
}

func page(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(pageHTML)
}

type handler struct{ s Sources }

func (h handler) get(fn http.HandlerFunc) http.HandlerFunc {
	return h.getAllow(fn, "GET, HEAD")
}

// getAllow is get with an explicit Allow header, for a path that also has a
// method-specific route (POST /api/jobs).
func (h handler) getAllow(fn http.HandlerFunc, allow string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", allow)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		fn(w, r)
	}
}

func (h handler) post(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		h.guarded(fn)(w, r)
	}
}

// guarded refuses cross-site mutations: requiring a JSON content type forces a
// preflight in a browser, and a foreign Origin is refused outright.
func (h handler) guarded(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			err := errors.New("Content-Type must be application/json")
			h.record(r, "rejected", r.URL.Path, err)
			writeError(w, http.StatusUnsupportedMediaType, err)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && !sameOrigin(r, origin) {
			err := errors.New("cross-origin requests are refused")
			h.record(r, "rejected", r.URL.Path, err)
			writeError(w, http.StatusForbidden, err)
			return
		}
		fn(w, r)
	}
}

func (h handler) routes(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api" {
		http.NotFound(w, r)
		return
	}
	var out []string
	add := func(ok bool, path string) {
		if ok {
			out = append(out, path)
		}
	}
	add(h.s.Status != nil, "/api/status")
	add(h.s.Jobs != nil, "/api/jobs")
	add(h.s.History != nil, "/api/history")
	add(h.s.Plugins != nil, "/api/plugins")
	add(h.s.PluginCheck != nil, "/api/plugins/check")
	add(h.s.PluginSet != nil, "POST /api/plugins/{name}/enable")
	add(h.s.PluginSet != nil, "POST /api/plugins/{name}/disable")
	add(h.s.Logs != nil, "/api/logs")
	add(h.s.Control != nil, "/api/control")
	add(h.s.Metrics != nil, "/api/metrics")
	add(h.s.Sessions != nil, "/api/sessions")
	add(h.s.Disk != nil, "/api/disk")
	add(h.s.Alerts != nil, "/api/alerts")
	add(h.s.Radar != nil, "/api/radar")
	add(h.s.Submit != nil, "POST /api/jobs")
	add(h.s.Cancel != nil, "POST /api/jobs/{id}/cancel")
	add(h.s.Input != nil, "POST /api/jobs/{id}/input")
	add(h.s.AuditLog != nil, "/api/audit")
	if out == nil {
		out = []string{}
	}
	writeJSON(w, map[string]any{"endpoints": out})
}

func (h handler) status(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, h.s.Status())
}

func (h handler) jobs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, orEmpty(h.s.Jobs()))
}

func (h handler) history(w http.ResponseWriter, r *http.Request) {
	limit := queryInt(r, "limit", defaultLimit, 1, maxLimit)
	writeJSON(w, orEmpty(h.s.History(limit)))
}

func (h handler) plugins(w http.ResponseWriter, r *http.Request) {
	ps := h.s.Plugins()
	if ps == nil {
		ps = []Plugin{}
	}
	writeJSON(w, ps)
}

func (h handler) pluginCheck(w http.ResponseWriter, r *http.Request) {
	cs := h.s.PluginCheck()
	if cs == nil {
		cs = []PluginCheck{}
	}
	writeJSON(w, cs)
}

func (h handler) pluginSet(enabled bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if name == "" {
			err := errors.New("plugin name is required")
			h.record(r, pluginAction(enabled), "", err)
			writeError(w, http.StatusBadRequest, err)
			return
		}
		if err := h.s.PluginSet(name, enabled); err != nil {
			code := http.StatusInternalServerError
			if errors.Is(err, ErrNotFound) {
				code = http.StatusNotFound
			}
			h.record(r, pluginAction(enabled), name, err)
			writeError(w, code, err)
			return
		}
		h.record(r, pluginAction(enabled), name, nil)
		writeJSON(w, map[string]any{"name": name, "enabled": enabled})
	}
}

func pluginAction(enabled bool) string {
	if enabled {
		return "plugin.enable"
	}
	return "plugin.disable"
}

func (h handler) auditLog(w http.ResponseWriter, r *http.Request) {
	limit := queryInt(r, "limit", 200, 1, 5000)
	es := h.s.AuditLog(limit)
	if es == nil {
		es = []audit.Entry{}
	}
	writeJSON(w, es)
}

// record notes one mutation in the caller's audit log, if it has one. It never
// fails the request.
func (h handler) record(r *http.Request, action, target string, err error) {
	if h.s.Audit == nil {
		return
	}
	e := audit.Entry{Time: time.Now(), Remote: r.RemoteAddr, Action: action, Target: target, Outcome: "ok"}
	if err != nil {
		e.Outcome = err.Error()
	}
	h.s.Audit(e)
}

// reject records a refused mutation and answers it with 400.
func (h handler) reject(w http.ResponseWriter, r *http.Request, action, target string, err error) {
	h.record(r, action, target, err)
	writeError(w, http.StatusBadRequest, err)
}

func (h handler) logs(w http.ResponseWriter, r *http.Request) {
	source := strings.TrimSpace(r.URL.Query().Get("source"))
	if source == "" {
		source = "hub"
	}
	lines := queryInt(r, "lines", defaultLines, 1, maxLines)
	out, err := h.s.Logs(source, lines)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if out == nil {
		out = []string{}
	}
	writeJSON(w, map[string]any{"source": source, "lines": out})
}

func (h handler) control(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string `json:"action"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(&req); err != nil {
		h.reject(w, r, "control", "", fmt.Errorf("body must be JSON: %w", err))
		return
	}
	action := strings.TrimSpace(req.Action)
	if action == "" {
		h.reject(w, r, "control", "", errors.New("action is required"))
		return
	}
	res, err := h.s.Control(action)
	h.record(r, action, "", err)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, map[string]any{"action": action, "result": res})
}

func (h handler) metrics(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, h.s.Metrics())
}

func (h handler) sessions(w http.ResponseWriter, r *http.Request) {
	ss := h.s.Sessions()
	if ss == nil {
		ss = []Session{}
	}
	writeJSON(w, ss)
}

func (h handler) disk(w http.ResponseWriter, r *http.Request) {
	d := h.s.Disk()
	if d.Items == nil {
		d.Items = []DiskItem{}
	}
	writeJSON(w, d)
}

func (h handler) alerts(w http.ResponseWriter, r *http.Request) {
	as := h.s.Alerts()
	if as == nil {
		as = []Alert{}
	}
	writeJSON(w, as)
}

func (h handler) radar(w http.ResponseWriter, r *http.Request) {
	d := h.s.Radar()
	if d.Incidents == nil {
		d.Incidents = []map[string]any{}
	}
	if d.Alerts == nil {
		d.Alerts = []map[string]any{}
	}
	writeJSON(w, d)
}

// pathID parses the job id from a "/api/jobs/{id}/..." route.
func pathID(r *http.Request) (uint64, error) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("job id %q is not a number", r.PathValue("id"))
	}
	return id, nil
}

func (h handler) submit(w http.ResponseWriter, r *http.Request) {
	dec := json.NewDecoder(io.LimitReader(r.Body, 8<<20))
	var body map[string]any
	if err := dec.Decode(&body); err != nil {
		h.reject(w, r, "job.submit", "", fmt.Errorf("body must be a JSON object: %w", err))
		return
	}
	if body == nil {
		h.reject(w, r, "job.submit", "", errors.New("body must be a JSON object"))
		return
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		h.reject(w, r, "job.submit", "", errors.New("body must be a single JSON object"))
		return
	}
	out, err := h.s.Submit(body)
	target, _ := body["tool"].(string)
	h.record(r, "job.submit", target, err)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, out)
}

func (h handler) cancel(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		h.reject(w, r, "job.cancel", r.PathValue("id"), err)
		return
	}
	out, err := h.s.Cancel(id)
	h.record(r, "job.cancel", strconv.FormatUint(id, 10), err)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, out)
}

func (h handler) input(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		h.reject(w, r, "job.input", r.PathValue("id"), err)
		return
	}
	var body struct {
		Input *string `json:"input"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		h.reject(w, r, "job.input", strconv.FormatUint(id, 10), fmt.Errorf("body must be JSON: %w", err))
		return
	}
	if body.Input == nil {
		h.reject(w, r, "job.input", strconv.FormatUint(id, 10), errors.New("input is required"))
		return
	}
	out, err := h.s.Input(id, *body.Input)
	h.record(r, "job.input", strconv.FormatUint(id, 10), err)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, out)
}

// sameOrigin reports whether origin names the host this request was sent to.
func sameOrigin(r *http.Request, origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return u.Host != "" && strings.EqualFold(u.Host, r.Host)
}

// Loopback reports whether addr (a listen address such as "localhost:8787")
// names only the local machine. The portal has no authentication, so a
// non-loopback address is exposed to the network and should be warned about.
func Loopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return false // an empty host listens on every interface
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func orEmpty(rs []jobstore.Record) []jobstore.Record {
	if rs == nil {
		return []jobstore.Record{}
	}
	return rs
}

func queryInt(r *http.Request, name string, def, lo, hi int) int {
	v, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil {
		return def
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}
