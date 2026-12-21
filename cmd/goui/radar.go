package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"goui/internal/radar"
)

// cmdRadar: the Radar hub. `serve` runs the one-writer JSON API the dashboard,
// the CLI and the MCP tools use.
func cmdRadar(args []string) error {
	if len(args) == 0 || args[0] != "serve" {
		return errors.New("usage: goui radar serve [-addr 127.0.0.1:8788] [-dir <folder>] [-token <token>]")
	}
	fs := flag.NewFlagSet("radar serve", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:8788", "listen address (localhost only)")
	dir := fs.String("dir", "", "the Radar folder (default: %LOCALAPPDATA%\\goui\\radar)")
	token := fs.String("token", "", "API token (default: random, printed at start)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *dir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			base = os.TempDir()
		}
		*dir = filepath.Join(base, "goui", "radar")
	}
	if *token == "" {
		*token = randomToken()
	}
	if host, _, err := net.SplitHostPort(*addr); err == nil && host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return fmt.Errorf("radar: listen on localhost only, not %q", host)
	}
	api, err := radar.NewAPI(*dir, *token)
	if err != nil {
		return err
	}
	defer api.Close()
	srv := &http.Server{Addr: *addr, Handler: api.Handler(), ReadHeaderTimeout: 5 * time.Second}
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

func randomToken() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}
