package main

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"goui/internal/rdpbridge"
)

//go:embed dashboard.html
var dashboardHTML []byte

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

// cmdDashboard serves a small web page showing the host's and the helper's
// performance and logs. It only reads the record files both sides write under
// ~/goui/metrics, so it can be started at any time, before or after them, and
// on either machine (the helper's record is on the remote machine).
func cmdDashboard(args []string) error {
	var addr, dir string
	fs := newFlagSet("dashboard")
	fs.StringVar(&addr, "addr", "localhost:8787", "address to listen on (local only by default)")
	fs.StringVar(&dir, "dir", rdpbridge.MetricsDir(), "folder holding the run records")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(dashboardHTML)
	})
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{"dir": dir, "sources": dashState(dir)})
	})
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go func() {
		<-ctx.Done()
		sctx, c := context.WithTimeout(context.Background(), 2*time.Second)
		defer c()
		_ = srv.Shutdown(sctx)
	}()
	fmt.Fprintf(os.Stderr, "goui dashboard: http://%s  (reading %s; Ctrl+C to stop)\n", addr, dir)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}
