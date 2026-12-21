// Package portal serves the goui web hub: one small JSON API over the agent's
// state (status, running jobs, job history, plugins, logs, hub control) that
// the embedded page in cmd/goui reads.
//
// The portal owns no state of its own. Each endpoint is backed by a function in
// Sources, so the same server can front the MCP agent, the dashboard process or
// a test, and a source that is not provided simply has no route.
package portal

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"goui/internal/jobstore"
)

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
	// Logs returns the last lines of one named log source.
	Logs func(source string, lines int) ([]string, error)
	// Control performs one named action (for example hub status or restart)
	// and returns a short result.
	Control func(action string) (any, error)
	// Metrics reports the performance records behind the metrics page.
	Metrics func() any
}

const (
	defaultLines = 200
	maxLines     = 5000
	defaultLimit = 50
	maxLimit     = 1000
)

// Register mounts the portal's API on mux. The page itself is served by the
// caller at "/", so the API never swallows other routes.
func Register(mux *http.ServeMux, s Sources) {
	h := handler{s: s}
	mux.HandleFunc("/api", h.routes)
	if s.Status != nil {
		mux.HandleFunc("/api/status", h.get(h.status))
	}
	if s.Jobs != nil {
		mux.HandleFunc("/api/jobs", h.get(h.jobs))
	}
	if s.History != nil {
		mux.HandleFunc("/api/history", h.get(h.history))
	}
	if s.Plugins != nil {
		mux.HandleFunc("/api/plugins", h.get(h.plugins))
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
}

type handler struct{ s Sources }

func (h handler) get(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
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
	add(h.s.Logs != nil, "/api/logs")
	add(h.s.Control != nil, "/api/control")
	add(h.s.Metrics != nil, "/api/metrics")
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
	// A foreign page can post here with a simple request: require JSON (which
	// forces a preflight) and refuse an Origin that is not this host.
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		writeError(w, http.StatusUnsupportedMediaType, errors.New("Content-Type must be application/json"))
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && !sameOrigin(r, origin) {
		writeError(w, http.StatusForbidden, errors.New("cross-origin control requests are refused"))
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("body must be JSON: %w", err))
		return
	}
	action := strings.TrimSpace(req.Action)
	if action == "" {
		writeError(w, http.StatusBadRequest, errors.New("action is required"))
		return
	}
	res, err := h.s.Control(action)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, map[string]any{"action": action, "result": res})
}

func (h handler) metrics(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, h.s.Metrics())
}

// sameOrigin reports whether origin names the host this request was sent to.
func sameOrigin(r *http.Request, origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return u.Host != "" && strings.EqualFold(u.Host, r.Host)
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
