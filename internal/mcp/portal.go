package mcp

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime"
	"sync"
	"time"

	"goui/internal/audit"
	"goui/internal/jobstore"
	"goui/internal/portal"
)

// portalSources is the portal's view of this process: the caller's sources
// (hub, plugins, logs) plus the live queue, which the page can submit to and
// cancel from.
func (q *queueState) portalSources(opts ServeOptions) portal.Sources {
	s := opts.PortalSources
	// A caller that does not supply a log still gets its actions recorded:
	// silently unaudited mutations are worse than a default file.
	if s.Audit == nil || s.AuditLog == nil {
		al := audit.New(audit.DefaultPath())
		if s.Audit == nil {
			s.Audit = func(e audit.Entry) { _ = al.Append(e) }
		}
		if s.AuditLog == nil {
			s.AuditLog = al.Tail
		}
	}
	started := time.Now()
	if s.Status == nil {
		s.Status = func() portal.Status {
			return portal.Status{
				Version:   Version,
				Platform:  runtime.GOOS + "/" + runtime.GOARCH,
				Started:   started.Format(time.RFC3339),
				UptimeSec: time.Since(started).Seconds(),
			}
		}
	}
	s.Jobs = func() []jobstore.Record {
		st := q.sched.Status()
		var rs []jobstore.Record
		for _, i := range st.Running {
			rs = append(rs, recordFromInfo(i))
		}
		for _, i := range st.ForegroundQueued {
			rs = append(rs, recordFromInfo(i))
		}
		for _, i := range st.BackgroundQueued {
			rs = append(rs, recordFromInfo(i))
		}
		return rs
	}
	if q.store != nil {
		s.History = func(limit int) []jobstore.Record {
			rs, _ := q.store.History(limit)
			return rs
		}
	}
	s.Submit = func(a map[string]any) (any, error) { return q.submit(args(a)) }
	s.Cancel = func(id uint64) (any, error) { return q.cancel(args{"job_id": float64(id)}) }
	s.Input = func(id uint64, data string) (any, error) {
		return q.input(args{"job_id": float64(id), "input": data})
	}
	return s
}

// servePortal starts the web portal for this queue on opts.PortalAddr and
// returns a function that stops it (safe to call more than once).
func (q *queueState) servePortal(opts ServeOptions) (func(), error) {
	mux := portal.New(q.portalSources(opts))
	if !portal.Loopback(opts.PortalAddr) {
		if opts.Token == "" {
			fmt.Fprintf(os.Stderr, "goui portal: warning: %s is reachable from other machines and the portal has no authentication\n", opts.PortalAddr)
		} else {
			fmt.Fprintf(os.Stderr, "goui portal: warning: %s is reachable from other machines; actions need the token, but reads are unauthenticated and the connection is plain HTTP\n", opts.PortalAddr)
		}
	}
	ln, err := net.Listen("tcp", opts.PortalAddr)
	if err != nil {
		return nil, fmt.Errorf("portal: %w", err)
	}
	srv := &http.Server{Handler: portal.TokenAuth(opts.Token, mux), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			fmt.Fprintf(os.Stderr, "goui portal: %v\n", err)
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = srv.Shutdown(ctx)
		})
	}, nil
}
