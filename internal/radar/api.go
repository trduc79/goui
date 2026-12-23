package radar

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"goui/internal/notify"
)

// The hub is the one writer of a Radar folder. Everything else (the dashboard,
// the CLI, the MCP tools) reads and changes it through this JSON API over
// localhost, guarded by a per-run token. Reads never block; writes are
// serialized, and a config write is audited in config/changes.jsonl.

// API is the hub.
type API struct {
	store    *Store
	token    string
	mu       sync.Mutex
	inc      *Incidents
	ingest   *EventIngest
	notifier notify.Notifier
}

// SetNotifier sets where alerts are pushed (the Windows toast in the command,
// a Fake in tests).
func (a *API) SetNotifier(n notify.Notifier) { a.notifier = n }

// NewAPI takes the folder's lock and loads the incident set.
func NewAPI(dir, token string) (*API, error) {
	if token == "" {
		return nil, errors.New("radar: the API needs a token")
	}
	st, err := Open(dir)
	if err != nil {
		return nil, err
	}
	inc, err := LoadIncidents(st)
	if err != nil {
		st.Close()
		return nil, err
	}
	ingest, err := LoadEventIngest(st)
	if err != nil {
		st.Close()
		return nil, err
	}
	return &API{store: st, token: token, inc: inc, ingest: ingest}, nil
}

// Close releases the folder.
func (a *API) Close() error { return a.store.Close() }

// Store is the writer (for the command that serves the API).
func (a *API) Store() *Store { return a.store }

// Handler serves the API. Every request must carry the token in the
// X-Radar-Token header.
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/radar/health", a.health)
	mux.HandleFunc("GET /api/radar/incidents", a.listIncidents)
	mux.HandleFunc("POST /api/radar/incidents/{id}/{op}", a.changeIncident)
	mux.HandleFunc("GET /api/radar/map/find", a.mapFind)
	mux.HandleFunc("GET /api/radar/map/lineage", a.mapLineage)
	mux.HandleFunc("GET /api/radar/map/columns", a.mapColumns)
	mux.HandleFunc("GET /api/radar/eta", a.mapETA)
	mux.HandleFunc("GET /api/radar/history", a.history)
	mux.HandleFunc("GET /api/radar/brief", a.brief)
	mux.HandleFunc("GET /api/radar/alerts", a.listAlerts)
	mux.HandleFunc("GET /api/radar/warnings", a.listWarnings)
	mux.HandleFunc("POST /api/radar/map/ingest", a.ingestMap)
	mux.HandleFunc("POST /api/radar/triage", a.triage)
	mux.HandleFunc("POST /api/radar/events", a.ingestEvents)
	mux.HandleFunc("GET /api/radar/config/{name}", a.getConfig)
	mux.HandleFunc("POST /api/radar/config/{name}", a.putConfig)
	mux.HandleFunc("GET /api/radar/suggestions", a.listSuggestions)
	mux.HandleFunc("POST /api/radar/suggestions", a.proposeSuggestion)
	mux.HandleFunc("POST /api/radar/suggestions/{id}/{op}", a.changeSuggestion)
	return a.guard(mux)
}

func (a *API) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := r.Header.Get("X-Radar-Token")
		if subtle.ConstantTimeCompare([]byte(tok), []byte(a.token)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
}

func fail(w http.ResponseWriter, code int, format string, args ...any) {
	writeJSON(w, code, map[string]string{"error": fmt.Sprintf(format, args...)})
}

func (a *API) health(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	heartbeats := make(map[string]time.Time, len(a.ingest.heartbeats))
	for source, at := range a.ingest.heartbeats {
		heartbeats[source] = at
	}
	a.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "dir": a.store.Dir(),
		"at": time.Now().UTC().Format(time.RFC3339), "heartbeats": heartbeats})
}

func (a *API) listIncidents(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	list := a.inc.List(r.URL.Query().Get("day"))
	a.mu.Unlock()
	writeJSON(w, http.StatusOK, list)
}

// changeIncident is POST /incidents/{id}/{ack|note|resolve}.
func (a *API) changeIncident(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text string `json:"text"`
		Jira string `json:"jira"`
		Who  string `json:"who"`
	}
	if err := decodeBody(r, &body); err != nil {
		fail(w, http.StatusBadRequest, "%v", err)
		return
	}
	id, op := r.PathValue("id"), r.PathValue("op")
	a.mu.Lock()
	defer a.mu.Unlock()
	cur, ok := a.inc.Get(id)
	if !ok {
		fail(w, http.StatusNotFound, "no incident %q", id)
		return
	}
	who := userName()
	next, err := Transition(cur, op, who, body.Text, body.Jira, time.Now())
	if err != nil {
		fail(w, http.StatusBadRequest, "%v", err)
		return
	}
	if _, err := SaveIncident(a.store, time.Now(), next); err != nil {
		fail(w, http.StatusInternalServerError, "saving the incident: %v", err)
		return
	}
	a.inc.Put(next)
	writeJSON(w, http.StatusOK, next)
}

func userName() string {
	for _, k := range []string{"USERNAME", "USER"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return "unknown"
}

// session opens a read-only view next to the hub.
func (a *API) session() (*Session, error) { return OpenSession(a.store.Dir()) }

func (a *API) mapFind(w http.ResponseWriter, r *http.Request) {
	s, err := a.session()
	if err != nil {
		fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	max, _ := strconv.Atoi(r.URL.Query().Get("max"))
	writeJSON(w, http.StatusOK, s.Find(r.URL.Query().Get("q"), max))
}

func (a *API) mapLineage(w http.ResponseWriter, r *http.Request) {
	s, err := a.session()
	if err != nil {
		fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	depth, _ := strconv.Atoi(r.URL.Query().Get("depth"))
	node, up := r.URL.Query().Get("node"), r.URL.Query().Get("dir") != "down"
	at := time.Time{}
	if v := r.URL.Query().Get("at"); v != "" {
		if at, err = time.Parse(time.RFC3339, v); err != nil {
			fail(w, http.StatusBadRequest, "at: %v", err)
			return
		}
	}
	if at.IsZero() {
		writeJSON(w, http.StatusOK, s.Lineage(node, up, depth))
		return
	}
	writeJSON(w, http.StatusOK, s.LineageAt(node, up, depth, at))
}

func (a *API) mapETA(w http.ResponseWriter, r *http.Request) {
	s, err := a.session()
	if err != nil {
		fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	var due time.Time
	if v := r.URL.Query().Get("due"); v != "" {
		if due, err = time.Parse(time.RFC3339, v); err != nil {
			fail(w, http.StatusBadRequest, "due: %v", err)
			return
		}
	}
	writeJSON(w, http.StatusOK, s.ETA(r.URL.Query().Get("target"), due, time.Now()))
}

// configTargets are the files people edit through the API and their type.
func configTargets() map[string]func() any {
	return map[string]func() any{
		"commitments": func() any { return &CommitFile{} },
		"overrides":   func() any { return &Overrides{} },
		"groups":      func() any { return &map[string]any{} },
		"alerts":      func() any { return &map[string]any{} },
		"audience":    func() any { return &map[string]any{} },
		"holidays":    func() any { return &map[string]any{} },
	}
}

func (a *API) configPath(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := r.PathValue("name")
	if _, ok := configTargets()[name]; !ok {
		fail(w, http.StatusNotFound, "no config %q", name)
		return "", false
	}
	return filepath.Join(a.store.Dir(), "config", name+".json"), true
}

func (a *API) getConfig(w http.ResponseWriter, r *http.Request) {
	path, ok := a.configPath(w, r)
	if !ok {
		return
	}
	v := configTargets()[r.PathValue("name")]()
	if err := LoadConfig(path, v); err != nil {
		fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	tag, err := configETag(v)
	if err != nil {
		fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	w.Header().Set("ETag", tag)
	writeJSON(w, http.StatusOK, v)
}

func configETag(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return `"` + hex.EncodeToString(sum[:]) + `"`, nil
}

// putConfig is POST /config/{name} with {"value":..., "reason":"...", "who":"..."}.
func (a *API) putConfig(w http.ResponseWriter, r *http.Request) {
	path, ok := a.configPath(w, r)
	if !ok {
		return
	}
	var body struct {
		Value  json.RawMessage `json:"value"`
		Reason string          `json:"reason"`
		Who    string          `json:"who"`
	}
	if err := decodeBody(r, &body); err != nil {
		fail(w, http.StatusBadRequest, "%v", err)
		return
	}
	if len(body.Value) == 0 {
		fail(w, http.StatusBadRequest, "value is required")
		return
	}
	if strings.TrimSpace(body.Reason) == "" {
		fail(w, http.StatusBadRequest, "reason is required (it goes into the audit trail)")
		return
	}
	v := configTargets()[r.PathValue("name")]()
	if err := json.Unmarshal(body.Value, v); err != nil {
		fail(w, http.StatusBadRequest, "value: %v", err)
		return
	}
	if err := validateConfigValue(r.PathValue("name"), v); err != nil {
		fail(w, http.StatusBadRequest, "value: %v", err)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	old := configTargets()[r.PathValue("name")]()
	if err := LoadConfig(path, old); err != nil {
		if r.Header.Get("If-Match") != "" {
			fail(w, http.StatusConflict, "cannot compare a newer configuration: %v", err)
			return
		}
		old = map[string]string{"unreadable": err.Error()}
	}
	if expected := r.Header.Get("If-Match"); expected != "" {
		current, err := configETag(old)
		if err != nil {
			fail(w, http.StatusInternalServerError, "%v", err)
			return
		}
		if expected != current {
			fail(w, http.StatusPreconditionFailed, "configuration changed; reload before saving")
			return
		}
	}
	if err := SaveConfig(path, v); err != nil {
		fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	if err := appendConfigChange(a.store.Dir(), userName(), r.PathValue("name"), body.Reason, body.Who, old, v); err != nil {
		// The change is already on disk: warn in a header instead of a 500 that
		// would make the caller retry and audit it twice.
		w.Header().Set("X-Radar-Audit-Error", err.Error())
	}
	writeJSON(w, http.StatusOK, v)
}

func (a *API) listSuggestions(w http.ResponseWriter, r *http.Request) {
	list, err := LoadSuggestions(a.store)
	if err != nil {
		fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	if r.URL.Query().Get("pending") == "1" {
		kept := list[:0]
		for _, sug := range list {
			if sug.State == SugPending {
				kept = append(kept, sug)
			}
		}
		list = kept
	}
	writeJSON(w, http.StatusOK, list)
}

// proposeSuggestion is POST /suggestions: file a proposed edge or rule for a
// person to review. It is never used until accepted.
func (a *API) proposeSuggestion(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Edge       *Edge           `json:"edge"`
		Rule       json.RawMessage `json:"rule"`
		Why        string          `json:"why"`
		Confidence string          `json:"confidence"`
	}
	if err := decodeBody(r, &body); err != nil {
		fail(w, http.StatusBadRequest, "%v", err)
		return
	}
	sug := Suggestion{Why: body.Why, Conf: body.Confidence, Src: "ai"}
	switch {
	case body.Edge != nil:
		sug.Kind, sug.Edge = "edge", body.Edge
	case len(body.Rule) > 0:
		sug.Kind, sug.Rule = "rule", body.Rule
	default:
		fail(w, http.StatusBadRequest, "give an edge or a rule")
		return
	}
	a.mu.Lock()
	got, isNew, err := Propose(a.store, time.Now(), sug)
	a.mu.Unlock()
	if err != nil {
		fail(w, http.StatusBadRequest, "%v", err)
		return
	}
	code := http.StatusOK
	if isNew {
		code = http.StatusCreated
	}
	writeJSON(w, code, map[string]any{"suggestion": got, "new": isNew})
}

// changeSuggestion is POST /suggestions/{id}/{accept|reject}: a person decides,
// and an accepted edge becomes part of the map (audited like a config change).
func (a *API) changeSuggestion(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Reason string `json:"reason"`
		Who    string `json:"who"`
	}
	if err := decodeBody(r, &body); err != nil {
		fail(w, http.StatusBadRequest, "%v", err)
		return
	}
	id, op := r.PathValue("id"), r.PathValue("op")
	if op != "accept" && op != "reject" {
		fail(w, http.StatusBadRequest, "op is accept or reject, not %q", op)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	list, err := LoadSuggestions(a.store)
	if err != nil {
		fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	var cur *Suggestion
	for i := range list {
		if list[i].ID == id {
			cur = &list[i]
			break
		}
	}
	if cur == nil {
		fail(w, http.StatusNotFound, "no suggestion %q", id)
		return
	}
	if cur.State != SugPending {
		fail(w, http.StatusBadRequest, "%s is already %s", id, cur.State)
		return
	}
	old := *cur
	now := time.Now()
	if op == "accept" && cur.Edge != nil {
		sess, err := OpenSession(a.store.Dir())
		if err != nil {
			fail(w, http.StatusInternalServerError, "%v", err)
			return
		}
		sess.Graph.AddEdge(*cur.Edge, now)
		if err := SaveGraph(a.store, sess.Graph, now); err != nil {
			fail(w, http.StatusInternalServerError, "saving the map: %v", err)
			return
		}
	}
	if op == "accept" {
		cur.State = SugAccepted
	} else {
		cur.State = SugRejected
	}
	cur.At, cur.By, cur.Reason = now, userName(), body.Reason
	if _, err := SaveSuggestion(a.store, now, *cur); err != nil {
		fail(w, http.StatusInternalServerError, "saving the suggestion: %v", err)
		return
	}
	if err := appendConfigChange(a.store.Dir(), userName(), "suggestions", body.Reason, body.Who, old, *cur); err != nil {
		w.Header().Set("X-Radar-Audit-Error", err.Error())
	}
	writeJSON(w, http.StatusOK, *cur)
}

// triage is POST /triage: one failure packet goes through the loop (one
// incident, the commitment alerts) and both are saved. The loop is rebuilt from
// the folder each call, so the raised alert keys come from the alert log and a
// restart does not alert twice.
func (a *API) triage(w http.ResponseWriter, r *http.Request) {
	var p TriagePacket
	if err := decodeBody(r, &p); err != nil {
		fail(w, http.StatusBadRequest, "%v", err)
		return
	}
	if p.Run == "" {
		fail(w, http.StatusBadRequest, "run is required")
		return
	}
	var cf CommitFile
	if err := LoadConfig(filepath.Join(a.store.Dir(), "config", "commitments.json"), &cf); err != nil {
		fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	sess, err := OpenSession(a.store.Dir())
	if err != nil {
		fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	tg, err := LoadTriage(a.store, a.inc, cf.Commitments, sess.Graph)
	if err != nil {
		fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	tg.Calendar = sess.Holidays
	now := time.Now()
	inc, alerts := tg.Apply(p, now, time.UTC)
	prev, _ := LoadAlerts(a.store) // before this batch is written, for the de-dup
	if _, err := SaveIncident(a.store, now, inc); err != nil {
		fail(w, http.StatusInternalServerError, "saving the incident: %v", err)
		return
	}
	if err := tg.SaveAlerts(a.store, now, alerts); err != nil {
		fail(w, http.StatusInternalServerError, "saving the alerts: %v", err)
		return
	}
	a.pushAlerts(alerts, cf.Commitments, prev, now)
	writeJSON(w, http.StatusOK, map[string]any{"incident": inc, "alerts": alerts})
}

// alertRoutesFile is the part of alerts.json the hub needs.
type alertRoutesFile struct {
	Routes map[string]struct {
		Quiet string `json:"quiet"`
	} `json:"routes"`
}

// pushAlerts shows the new alerts as desktop toasts: the tier rule and the
// de-duplication are the Notifier's, and quiet hours come from the routes of
// the commitment the alert is about.
func (a *API) pushAlerts(alerts []Alert, commits []Commit, prev []Alert, now time.Time) {
	if a.notifier == nil || len(alerts) == 0 {
		return
	}
	var routes alertRoutesFile
	_ = LoadConfig(filepath.Join(a.store.Dir(), "config", "alerts.json"), &routes)
	var quietFree []Alert
	for _, al := range alerts {
		quiet := false
		for _, c := range commits {
			if c.ID != al.Commit {
				continue
			}
			for _, rn := range c.Notify {
				if r, ok := routes.Routes[rn]; ok && InQuiet(r.Quiet, now, time.UTC) {
					quiet = true
				}
			}
		}
		if !quiet {
			quietFree = append(quietFree, al)
		}
	}
	n := NewNotifier(prev)
	for _, al := range n.Take(quietFree, now, time.UTC) {
		_ = a.notifier.Notify(notify.Message{Title: "Radar · " + strings.ToUpper(al.Kind), Text: NotificationText(al)})
	}
}

// listAlerts is GET /alerts: every alert raised, newest first.
func (a *API) listAlerts(w http.ResponseWriter, r *http.Request) {
	list, err := LoadAlerts(a.store)
	if err != nil {
		fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	// The log is append-only and already in time order; the newest first reads best.
	for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
		list[i], list[j] = list[j], list[i]
	}
	writeJSON(w, http.StatusOK, list)
}

// listWarnings is GET /warnings: run-time warnings from the timing runs and
// volume warnings from the update log.
func (a *API) listWarnings(w http.ResponseWriter, r *http.Request) {
	sess, err := a.session()
	if err != nil {
		fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	vol, err := sess.VolumeWarnings()
	if err != nil {
		fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runtime": sess.RuntimeWarnings(time.Now()), "volume": vol})
}

// brief is GET /brief?day=: the morning brief as text.
func (a *API) brief(w http.ResponseWriter, r *http.Request) {
	day := r.URL.Query().Get("day")
	if day == "" {
		day = time.Now().Format("2006-01-02")
	}
	a.mu.Lock()
	list := a.inc.List(day)
	a.mu.Unlock()
	var cf CommitFile
	if err := LoadConfig(filepath.Join(a.store.Dir(), "config", "commitments.json"), &cf); err != nil {
		fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"brief": Brief(list, cf.Commitments, time.Now())})
}

// colReply is the column view: the columns and edges, and the walks of one
// column when an id was asked for.
type colReply struct {
	Columns    []Column  `json:"columns"`
	Edges      []ColEdge `json:"edges"`
	Upstream   []string  `json:"upstream,omitempty"`
	Downstream []string  `json:"downstream,omitempty"`
}

// mapColumns is GET /map/columns?ds=&id=: the column graph, or one column's
// upstream and downstream trace.
func (a *API) mapColumns(w http.ResponseWriter, r *http.Request) {
	cg, err := LoadColumns(a.store)
	if err != nil {
		fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	rep := colReply{Columns: cg.Columns(r.URL.Query().Get("ds")), Edges: cg.Edges()}
	if id := r.URL.Query().Get("id"); id != "" {
		if _, ok := cg.Column(id); !ok {
			fail(w, http.StatusNotFound, "no column %q", id)
			return
		}
		rep.Upstream = cg.Upstream(id, 0)
		rep.Downstream = cg.Downstream(id, 0)
	}
	writeJSON(w, http.StatusOK, rep)
}

// ingestMap is POST /map/ingest: the compact rows a harvester sent
// ({"kind":"adf"|"observed","rows":[...]}) become map nodes and edges.
func (a *API) ingestMap(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Kind string   `json:"kind"`
		Rows []MapRow `json:"rows"`
	}
	if err := decodeBody(r, &body); err != nil {
		fail(w, http.StatusBadRequest, "%v", err)
		return
	}
	if body.Kind != "adf" && body.Kind != "observed" {
		fail(w, http.StatusBadRequest, "kind is adf or observed, not %q", body.Kind)
		return
	}
	if len(body.Rows) == 0 {
		fail(w, http.StatusBadRequest, "rows is empty")
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	sess, err := OpenSession(a.store.Dir())
	if err != nil {
		fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	now := time.Now()
	used := 0
	if body.Kind == "adf" {
		used = IngestADF(sess.Graph, body.Rows, now)
	} else {
		used = IngestObserved(sess.Graph, body.Rows, now)
	}
	if err := SaveGraph(a.store, sess.Graph, now); err != nil {
		fail(w, http.StatusInternalServerError, "saving the map: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"used": used, "nodes": len(sess.Graph.Nodes()), "edges": len(sess.Graph.Edges())})
}

// validateConfigValue checks the typed value, not only that it is JSON.
func validateConfigValue(name string, v any) error {
	switch x := v.(type) {
	case *CommitFile:
		for _, c := range x.Commitments {
			if err := c.Validate(); err != nil {
				return err
			}
		}
	case *Overrides:
		return x.Validate()
	}
	return nil
}

// appendConfigChange adds one line to config/changes.jsonl: who really did it
// (the Windows user), when, what, before, after, and why. A claim in the body is
// kept apart as claimed_by.
func appendConfigChange(dir, who, name, reason, claimed string, before, after any) error {
	rec := map[string]any{
		"who": who, "at": time.Now().UTC().Format(time.RFC3339), "file": name + ".json",
		"reason": reason, "before": before, "after": after,
	}
	if claimed != "" && claimed != who {
		rec["claimed_by"] = claimed
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dir, "config"), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "config", "changes.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(append(b, '\n'))
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}

// decodeBody reads one small JSON body, and refuses trailing data.
func decodeBody(r *http.Request, v any) error {
	b, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
	if err != nil {
		return err
	}
	if len(b) > 1<<20 {
		return fmt.Errorf("the body is larger than 1 MB")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("the body is not the expected JSON: %v", err)
	}
	if dec.More() {
		return fmt.Errorf("unexpected data after the JSON body")
	}
	return nil
}
