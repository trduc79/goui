package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"goui/internal/notify"
	"goui/internal/radar"
	"goui/internal/rdpbridge"
	"goui/internal/shellx"
)

//go:embed radar.html
var radarHTML []byte

//go:embed radar.js
var radarJS []byte

// cmdRadar: the Radar hub. `serve` runs the one-writer JSON API the dashboard,
// the CLI and the MCP tools use.
func cmdRadar(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: goui radar serve|find|eta|map|config|incident ...")
	}
	if args[0] != "serve" {
		return cmdRadarClient(args)
	}
	fs := flag.NewFlagSet("radar serve", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:8788", "listen address (localhost only)")
	dir := fs.String("dir", "", "the Radar folder (default: %LOCALAPPDATA%\\goui\\radar)")
	token := fs.String("token", "", "API token (default: random, printed at start)")
	diskDir := fs.String("disk-dir", "", "receive sealed Radar events from this redirected drive (exclusive collector; requires GOUI_LINK_KEY)")
	diskRecv := fs.String("disk-recv", "", "collector receive journal (default: host disk receive folder)")
	evaluate := fs.Bool("evaluate", false, "evaluate local Radar commitments every minute without remote reads or notifications")
	zone := fs.String("zone", "", "IANA business time zone for -evaluate (required when enabled)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	var loc *time.Location
	if *evaluate {
		if *zone == "" {
			return errors.New("radar: -evaluate requires -zone <business IANA time zone>")
		}
		var err error
		loc, err = time.LoadLocation(*zone)
		if err != nil {
			return fmt.Errorf("radar: business time zone: %w", err)
		}
	}
	if *dir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			base = os.TempDir()
		}
		*dir = filepath.Join(base, "goui", "radar")
	}
	host, _, err := net.SplitHostPort(*addr)
	if err != nil {
		return fmt.Errorf("radar: %q is not host:port", *addr)
	}
	switch host {
	case "127.0.0.1", "localhost", "::1":
	default:
		return fmt.Errorf("radar: listen on localhost only, not %q", host)
	}
	if *token == "" {
		tok, err := randomToken()
		if err != nil {
			return err
		}
		*token = tok
	}
	api, err := radar.NewAPI(*dir, *token)
	if err != nil {
		return err
	}
	api.SetNotifier(notify.Toast{})
	defer api.Close()
	if *diskDir != "" {
		key, err := linkKey()
		if err != nil {
			return err
		}
		collector, err := startRadarCollector(key, *diskDir, *diskRecv, api)
		if err != nil {
			return err
		}
		defer collector.Close()
	}
	if *evaluate {
		done := make(chan struct{})
		stopped := make(chan struct{})
		defer func() {
			close(done)
			<-stopped
		}()
		go func() {
			defer close(stopped)
			tick := time.NewTicker(time.Minute)
			defer tick.Stop()
			run := func(at time.Time) {
				if _, err := api.EvaluateCommitments(at, loc); err != nil {
					fmt.Fprintln(os.Stderr, "radar: evaluating commitments:", err)
				}
			}
			run(time.Now())
			for {
				select {
				case <-done:
					return
				case at := <-tick.C:
					run(at)
				}
			}
		}()
	}
	srv := &http.Server{Addr: *addr, Handler: radarMux(api, *token),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 60 * time.Second, IdleTimeout: 2 * time.Minute}
	fmt.Printf("radar: serving %s on http://%s (token %s)\n", *dir, *addr, *token)
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			fmt.Println("radar:", err)
		}
	}()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	<-sig
	return srv.Close()
}

func randomToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("radar: no random source for the token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// runRadarWatch is the helper-side entry point: it builds the watch from
// radar.json, opens events.jsonl and runs the loop until ctx ends. control
// carries the host's pause/resume/now. It returns nil on a normal stop.
func runRadarWatch(ctx context.Context, s *shellx.Service, radarJSON, eventsPath string, tick time.Duration, control <-chan shellx.RadarControl) error {
	rw, err := shellx.StartRadarWatch(s, radarJSON, eventsPath, nil)
	if err != nil {
		return err
	}
	defer rw.Close()
	s.SetRadarProbeTest(rw)
	defer s.SetRadarProbeTest(nil)
	if diskHelper != nil {
		sender := &radarDiskSender{helper: diskHelper, watch: rw}
		sendCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			t := time.NewTicker(5 * time.Second)
			defer t.Stop()
			for {
				if err := sender.Step(); err != nil {
					rdpbridge.Logf("radar disk: %s", shellx.Redact(err.Error()))
				}
				select {
				case <-sendCtx.Done():
					return
				case <-t.C:
				}
			}
		}()
		defer func() { cancel(); <-done }()
	}
	return rw.Loop(ctx, tick, control)
}

// radarMux serves the API and the dashboard page on one localhost origin.
func radarMux(api *radar.API, token string) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/api/radar/", api.Handler())
	mux.HandleFunc("GET /radar.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write(radarJS)
	})
	mux.Handle("GET /{$}", radarPage(token))
	return mux
}

// radarPage is the dashboard HTML with the token for the API calls, under a
// strict CSP (this origin only).
func radarPage(token string) http.Handler {
	page := strings.Replace(string(radarHTML), "__TOKEN__", html.EscapeString(token), 1)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; frame-ancestors 'none'")
		io.WriteString(w, page)
	})
}
