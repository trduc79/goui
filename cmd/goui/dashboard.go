package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"goui/internal/audit"
	"goui/internal/jobs"
	"goui/internal/jobstore"
	"goui/internal/plugin"
	"goui/internal/portal"
	"goui/internal/rdpbridge"
)

// dashSource is one side's run record as the page shows it.
type dashSource struct {
	Name     string              `json:"name"`
	Updated  time.Time           `json:"updated"`
	AgeSec   float64             `json:"age_sec"`
	Snapshot *rdpbridge.Snapshot `json:"snapshot,omitempty"`
	Logs     []dashLog           `json:"logs"`
}

type dashLog struct {
	T   time.Time `json:"t"`
	Msg string    `json:"m"`
}

const (
	dashTailBytes = 512 << 10
	dashMaxLogs   = 120
)

// readSource parses the tail of one record file.
func readSource(path string) (dashSource, error) {
	var s dashSource
	st, err := os.Stat(path)
	if err != nil {
		return s, err
	}
	f, err := os.Open(path)
	if err != nil {
		return s, err
	}
	defer f.Close()
	if st.Size() > dashTailBytes {
		if _, err := f.Seek(st.Size()-dashTailBytes, 0); err != nil {
			return s, err
		}
	}
	s.Name = strings.TrimSuffix(filepath.Base(path), ".jsonl")
	s.Updated = st.ModTime()
	s.AgeSec = time.Since(st.ModTime()).Seconds()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var e rdpbridge.Event
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue // the first line of a tail may be cut
		}
		switch e.Kind {
		case "metrics":
			s.Snapshot = e.Snap
		case "log":
			s.Logs = append(s.Logs, dashLog{T: e.T, Msg: e.Msg})
		}
	}
	if len(s.Logs) > dashMaxLogs {
		s.Logs = s.Logs[len(s.Logs)-dashMaxLogs:]
	}
	return s, nil
}

func dashState(dir string) []dashSource {
	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	sort.Strings(files)
	out := []dashSource{}
	for _, p := range files {
		if s, err := readSource(p); err == nil {
			out = append(out, s)
		}
	}
	return out
}

// tailFile returns the last n lines of path, reading only the end of a large
// file. It is used for logs written by other processes.
func tailFile(path string, n int) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	const maxTail = 256 << 10
	cut := false
	if st.Size() > maxTail {
		if _, err := f.Seek(st.Size()-maxTail, io.SeekStart); err != nil {
			return nil, err
		}
		cut = true
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	var lines []string
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if cut && len(lines) > 0 {
		lines = lines[1:] // the first line starts mid-record
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines, nil
}

// metricLogLines returns the log lines of one side's run record.
func metricLogLines(dir, name string, n int) ([]string, error) {
	for _, s := range dashState(dir) {
		if s.Name != name {
			continue
		}
		out := make([]string, 0, len(s.Logs))
		for _, l := range s.Logs {
			out = append(out, l.T.Format(time.RFC3339)+" "+l.Msg)
		}
		if len(out) > n {
			out = out[len(out)-n:]
		}
		return out, nil
	}
	return nil, fmt.Errorf("no %q record in %s", name, portal.ShortPath(dir))
}

// portalLogs resolves the portal's log sources: the hub's own log and the
// host/helper run records.
func portalLogs(dir string) func(string, int) ([]string, error) {
	return func(source string, n int) ([]string, error) {
		switch source {
		case "hub":
			lines, err := hubLogLines(n)
			if err != nil {
				var pe *os.PathError
				if errors.As(err, &pe) {
					return nil, fmt.Errorf("%s %s: %v", pe.Op, portal.ShortPath(pe.Path), pe.Err)
				}
				return nil, err
			}
			return lines, nil
		case "host", "helper":
			return metricLogLines(dir, source, n)
		default:
			return nil, fmt.Errorf("unknown log source %q (use hub, host or helper)", source)
		}
	}
}

// portalPlugins lists the plugin manifests with their commands and opt-in
// capabilities for the portal's plugins tab.
func portalPlugins() []portal.Plugin {
	reg, _ := plugin.Load(plugin.DefaultDirs()...)
	disabled, _ := plugin.LoadBlocklist()
	out := []portal.Plugin{}
	for _, name := range reg.Names() {
		m, err := reg.Get(name)
		if err != nil {
			continue
		}
		p := portal.Plugin{Name: m.Name, Source: portal.ShortPath(reg.Sources[name]), Description: m.Description, Disabled: disabled[m.Name]}
		for _, c := range m.Commands {
			s := c.Name
			if len(c.Subs) > 0 && !c.Positional {
				s += " {" + strings.Join(c.Subs, "|") + "}"
			}
			p.Commands = append(p.Commands, s)
		}
		for capName, cp := range m.Capabilities {
			p.Capabilities = append(p.Capabilities, portal.Capability{Name: capName, Description: cp.Description, Risk: cp.Risk})
		}
		sort.Slice(p.Capabilities, func(i, j int) bool { return p.Capabilities[i].Name < p.Capabilities[j].Name })
		out = append(out, p)
	}
	return out
}

// portalPluginChecks looks for each plugin's program and running hub. It is a
// separate request because it touches the disk and dials ports.
func portalPluginChecks() []portal.PluginCheck {
	reg, _ := plugin.Load(plugin.DefaultDirs()...)
	out := []portal.PluginCheck{}
	for _, name := range reg.Names() {
		m, err := reg.Get(name)
		if err != nil {
			continue
		}
		c := portal.PluginCheck{Name: m.Name}
		if exe, err := m.FindExe(""); err != nil {
			c.Error = err.Error()
		} else {
			c.Program = portal.ShortPath(exe)
			if m.Hub != nil {
				if port, ok := m.Alive(); ok {
					c.HubRunning, c.HubPort = true, port
				}
			}
		}
		out = append(out, c)
	}
	return out
}

// portalPluginSet enables or disables a known plugin through the blocklist;
// manifests are left untouched.
func portalPluginSet(name string, enabled bool) error {
	reg, _ := plugin.Load(plugin.DefaultDirs()...)
	if _, err := reg.Get(name); err != nil {
		return fmt.Errorf("%w: %v", portal.ErrNotFound, err)
	}
	return plugin.SetDisabled(name, !enabled)
}

// portalDisk lists the results the disk collector has received on this machine.
func portalDisk() portal.Disk {
	d := portal.Disk{Dir: portal.ShortPath(filepath.Join(diskStateDir(), "recv")), Items: []portal.DiskItem{}}
	key, err := linkKey()
	if err != nil {
		d.Error = err.Error()
		return d
	}
	c, err := openCollector(key, os.Getenv("GOUI_DISK_DIR"), "")
	if err != nil {
		d.Error = err.Error()
		return d
	}
	for _, it := range c.List() {
		state := fmt.Sprintf("%d/%d chunks", it.Upto+1, it.Chunks)
		if it.Chunks == 0 {
			state = fmt.Sprintf("%d chunks, no manifest", it.Upto+1)
		}
		if it.Done {
			state = "done"
		}
		d.Items = append(d.Items, portal.DiskItem{
			Job: it.Job, ID: it.XID, Name: it.Name, State: state, Rows: it.Rows, Bytes: it.Gz, Error: it.Err,
		})
	}
	return d
}

// portalAlerts flags what an operator should look at now: failed jobs from
// the last few minutes, metrics records that stopped updating, and - as a
// note - a hub that is not running, which is normal since it starts on demand.
func portalAlerts(store *jobstore.Store, dir, hub string) []portal.Alert {
	out := []portal.Alert{}
	if hub == "hub not running" {
		out = append(out, portal.Alert{Level: "info", Text: "no hub is running; remote commands start one on demand"})
	}
	if store != nil {
		cutoff := time.Now().Add(-10 * time.Minute)
		hist, _ := store.Recent(200)
		failed := 0
		var newest jobstore.Record
		for _, j := range hist {
			if j.State != jobs.Failed || j.Finished.IsZero() || j.Finished.Before(cutoff) {
				continue
			}
			failed++
			if j.Finished.After(newest.Finished) {
				newest = j
			}
		}
		if failed > 0 {
			msg := newest.Error
			if len(msg) > 300 {
				msg = msg[:300] + "..."
			}
			what := fmt.Sprintf("%d jobs failed", failed)
			if failed == 1 {
				what = "1 job failed"
			}
			out = append(out, portal.Alert{Level: "error", Text: fmt.Sprintf("%s in the last 10 minutes; newest: #%d %s: %s", what, newest.ID, newest.Name, msg)})
		}
	}
	// Only the file's age matters here, so do not parse the records.
	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	sort.Strings(files)
	for _, p := range files {
		st, err := os.Stat(p)
		if err != nil || time.Since(st.ModTime()) < 3*time.Minute {
			continue
		}
		out = append(out, portal.Alert{Level: "warn", Text: fmt.Sprintf("%s metrics are %v old (has it stopped?)",
			strings.TrimSuffix(filepath.Base(p), ".jsonl"), time.Since(st.ModTime()).Round(time.Second))})
	}
	return out
}

// radarURL is the running Radar hub: $GOUI_RADAR_URL, else the default
// localhost address `goui radar serve` prints.
func radarURL() string {
	if u := strings.TrimSpace(os.Getenv("GOUI_RADAR_URL")); u != "" {
		return strings.TrimSuffix(u, "/")
	}
	return "http://127.0.0.1:8788"
}

// portalRadar reads the Radar hub over its token-guarded HTTP API. The hub is
// the only writer of the Radar folder, so the portal never opens the store.
// Each endpoint is independent: one failing is reported as a warning and the
// rest is still shown.
func portalRadar() portal.Radar {
	out := portal.Radar{URL: radarURL(), Incidents: []map[string]any{}, Alerts: []map[string]any{}}
	token := os.Getenv("GOUI_RADAR_TOKEN")
	if token == "" {
		out.Error = "set GOUI_RADAR_TOKEN to the token printed by `goui radar serve`"
		return out
	}
	u, err := url.Parse(out.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		out.Error = fmt.Sprintf("%q is not an http(s) URL", out.URL)
		return out
	}
	if !portal.Loopback(u.Host) {
		out.Warnings = append(out.Warnings, "the Radar URL is not loopback: the token goes to that host in cleartext over http")
	}
	// One deadline for the whole view, so a hanging hub cannot hold it for
	// four separate timeouts.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client := &http.Client{
		// The token header must never follow a redirect to another host.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 0 && (req.URL.Host != via[0].URL.Host || req.URL.Scheme != via[0].URL.Scheme) {
				return errors.New("refusing a redirect to another host")
			}
			return nil
		},
	}
	get := func(path string, v any) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, out.URL+path, nil)
		if err != nil {
			return err
		}
		req.Header.Set("X-Radar-Token", token)
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
			var e struct {
				Error string `json:"error"`
			}
			if json.Unmarshal(b, &e) == nil && e.Error != "" {
				return fmt.Errorf("%s: %s", path, e.Error)
			}
			return fmt.Errorf("%s: %s", path, resp.Status)
		}
		dec := json.NewDecoder(io.LimitReader(resp.Body, 16<<20))
		dec.UseNumber() // ids and epochs must not lose precision
		return dec.Decode(v)
	}
	if err := get("/api/radar/incidents", &out.Incidents); err != nil {
		out.Error = err.Error()
	}
	if err := get("/api/radar/alerts", &out.Alerts); err != nil {
		out.Warnings = append(out.Warnings, err.Error())
	}
	var brief struct {
		Brief string `json:"brief"`
	}
	if err := get("/api/radar/brief", &brief); err != nil {
		out.Warnings = append(out.Warnings, err.Error())
	} else {
		out.Brief = brief.Brief
	}
	var m struct {
		Columns []any `json:"columns"`
		Edges   []any `json:"edges"`
	}
	if err := get("/api/radar/map/columns", &m); err != nil {
		out.Warnings = append(out.Warnings, err.Error())
	} else {
		out.Columns, out.Edges = len(m.Columns), len(m.Edges)
	}
	return out
}

// portalSources builds the portal data shared by the dashboard and the MCP
// server's own portal: status, plugins, logs, hub control and metrics. store
// may be nil when the caller supplies its own job views.
func portalSources(started time.Time, dir string, store *jobstore.Store) portal.Sources {
	al := audit.New(audit.DefaultPath())
	s := portal.Sources{
		Status: func() portal.Status {
			return portal.Status{
				Version:   version,
				Platform:  runtime.GOOS + "/" + runtime.GOARCH,
				Started:   started.Format(time.RFC3339),
				UptimeSec: time.Since(started).Seconds(),
				Hub:       hubState(),
				Note:      "run records: " + portal.ShortPath(dir),
			}
		},
		Plugins:     portalPlugins,
		PluginCheck: portalPluginChecks,
		PluginSet:   portalPluginSet,
		Logs:        portalLogs(dir),
		Control:     portalControl,
		Metrics:     func() any { return map[string]any{"dir": portal.ShortPath(dir), "sources": dashState(dir)} },
		Sessions:    portalSessions,
		Disk:        portalDisk,
		Alerts:      func() []portal.Alert { return portalAlerts(store, dir, hubState()) },
		Radar:       portalRadar,
		Audit: func(e audit.Entry) {
			if err := al.Append(e); err != nil {
				fmt.Fprintf(os.Stderr, "goui: audit: %v\n", err)
			}
		},
		AuditLog: al.Tail,
	}
	if store != nil {
		s.Jobs = func() []jobstore.Record { rs, _ := store.Active(); return rs }
		s.History = func(limit int) []jobstore.Record { rs, _ := store.History(limit); return rs }
	}
	return s
}

// cmdDashboard serves the goui web portal: the agent's status, running jobs and
// history, the loaded plugins, the hub's log, and controls for the hub, plus
// the performance records both sides write under ~/goui/metrics. It only reads
// files and talks to the hub socket, so it can be started at any time, before
// or after the agent, and on either machine.
func cmdDashboard(args []string) error {
	var addr, dir, token string
	fs := newFlagSet("dashboard")
	fs.StringVar(&addr, "addr", "localhost:8787", "address to listen on (local only by default)")
	fs.StringVar(&dir, "dir", rdpbridge.MetricsDir(), "folder holding the run records")
	fs.StringVar(&token, "token", "", "require this bearer token for actions (default: env GOUI_PORTAL_TOKEN)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if token == "" {
		token = os.Getenv("GOUI_PORTAL_TOKEN")
	}
	if !portal.Loopback(addr) {
		if token == "" {
			fmt.Fprintf(os.Stderr, "goui portal: warning: %s is reachable from other machines and the portal has no authentication\n", addr)
		} else {
			fmt.Fprintf(os.Stderr, "goui portal: warning: %s is reachable from other machines; actions need the token, but reads are unauthenticated and the connection is plain HTTP\n", addr)
		}
	}
	started := time.Now()
	store := jobstore.New(jobstore.DefaultDir())
	mux := portal.New(portalSources(started, dir, store))
	// The metrics page also has this shortcut for the raw record state.
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{"dir": portal.ShortPath(dir), "sources": dashState(dir)})
	})
	srv := &http.Server{Addr: addr, Handler: portal.TokenAuth(token, mux), ReadHeaderTimeout: 5 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go func() {
		<-ctx.Done()
		sctx, c := context.WithTimeout(context.Background(), 2*time.Second)
		defer c()
		_ = srv.Shutdown(sctx)
	}()
	fmt.Fprintf(os.Stderr, "goui portal: http://%s  (jobs %s, records %s; Ctrl+C to stop)\n", addr, store.Dir(), dir)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}
