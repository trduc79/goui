package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

func cmdRadarClient(args []string) error {
	cmd, rest := args[0], args[1:]
	action, name := "", ""
	switch cmd {
	case "map":
		if len(rest) == 0 || (rest[0] != "up" && rest[0] != "down") {
			return errors.New("usage: goui radar map up|down [-token <token>] <node>")
		}
		action, rest = rest[0], rest[1:]
	case "config":
		if len(rest) < 2 || (rest[0] != "export" && rest[0] != "import") {
			return errors.New("usage: goui radar config export|import <name> [-token <token>] -file <path> [-reason <reason>]")
		}
		action, name, rest = rest[0], rest[1], rest[2:]
	case "incident":
		if len(rest) == 0 {
			return errors.New("usage: goui radar incident list|ack|note|resolve [-token <token>] [incident-id]")
		}
		action, rest = rest[0], rest[1:]
		switch action {
		case "list", "ack", "note", "resolve":
		default:
			return fmt.Errorf("radar incident: unknown action %q (list, ack, note, resolve)", action)
		}
	case "find", "eta":
	default:
		return fmt.Errorf("radar: unknown command %q (serve, find, eta, map, config, incident)", cmd)
	}
	fs := flag.NewFlagSet("radar "+cmd, flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:8788", "localhost Radar hub address")
	token := fs.String("token", "", "Radar hub token")
	file := fs.String("file", "", "configuration import/export file")
	reason := fs.String("reason", "", "required reason for configuration import")
	due := fs.String("due", "", "ETA deadline (RFC3339)")
	depth := fs.Int("depth", 3, "maximum lineage depth")
	at := fs.String("at", "", "lineage time (RFC3339)")
	day := fs.String("day", "", "incident list day (YYYY-MM-DD)")
	text := fs.String("text", "", "incident note")
	jira := fs.String("jira", "", "Jira key when resolving an incident")
	if err := fs.Parse(rest); err != nil {
		return err
	}
	if *token == "" {
		return errors.New("radar: -token is required for hub commands")
	}
	host, _, err := net.SplitHostPort(*addr)
	if err != nil {
		return fmt.Errorf("radar: invalid hub address: %w", err)
	}
	switch host {
	case "127.0.0.1", "localhost", "::1":
	default:
		return fmt.Errorf("radar: hub must be on localhost, not %q", host)
	}
	var path string
	query := url.Values{}
	pos := fs.Args()
	switch cmd {
	case "find", "eta", "map":
		if len(pos) != 1 || pos[0] == "" {
			return fmt.Errorf("radar %s: exactly one query or node is required", cmd)
		}
		switch cmd {
		case "find":
			path = "/api/radar/map/find"
			query.Set("q", pos[0])
			query.Set("max", "20")
		case "eta":
			path = "/api/radar/eta"
			query.Set("target", pos[0])
			if *due != "" {
				if _, err := time.Parse(time.RFC3339, *due); err != nil {
					return fmt.Errorf("radar eta: invalid -due: %w", err)
				}
				query.Set("due", *due)
			}
		case "map":
			if *depth < 1 || *depth > 20 {
				return errors.New("radar map: -depth must be 1..20")
			}
			path = "/api/radar/map/lineage"
			query.Set("node", pos[0])
			query.Set("dir", action)
			query.Set("depth", strconv.Itoa(*depth))
			if *at != "" {
				if _, err := time.Parse(time.RFC3339, *at); err != nil {
					return fmt.Errorf("radar map: invalid -at: %w", err)
				}
				query.Set("at", *at)
			}
		}
	case "config":
		if len(pos) != 0 || *file == "" {
			return errors.New("radar config: -file <path> is required and positional arguments are not accepted")
		}
		if !radarCLIConfigName(name) {
			return fmt.Errorf("radar config: unknown name %q", name)
		}
		path = "/api/radar/config/" + name
	case "incident":
		if action == "list" {
			if len(pos) != 0 {
				return errors.New("radar incident list: no incident id is accepted")
			}
			if *day != "" {
				if _, err := time.Parse("2006-01-02", *day); err != nil {
					return fmt.Errorf("radar incident list: invalid -day: %w", err)
				}
				query.Set("day", *day)
			}
			path = "/api/radar/incidents"
		} else {
			if len(pos) != 1 || pos[0] == "" {
				return errors.New("radar incident: exactly one incident id is required")
			}
			if action == "note" && strings.TrimSpace(*text) == "" {
				return errors.New("radar incident note: -text is required")
			}
			path = "/api/radar/incidents/" + url.PathEscape(pos[0]) + "/" + action
		}
	}
	method := http.MethodGet
	var body io.Reader
	if cmd == "incident" && action != "list" {
		payload, err := json.Marshal(map[string]string{"text": *text, "jira": *jira})
		if err != nil {
			return err
		}
		method, body = http.MethodPost, bytes.NewReader(payload)
	}
	if cmd == "config" && action == "import" {
		if strings.TrimSpace(*reason) == "" {
			return errors.New("radar config import: -reason is required")
		}
		b, err := os.ReadFile(*file)
		if err != nil {
			return err
		}
		if len(b) > 1<<20 || !json.Valid(b) {
			return errors.New("radar config import: file must contain at most 1 MiB of valid JSON")
		}
		payload, err := json.Marshal(struct {
			Value  json.RawMessage `json:"value"`
			Reason string          `json:"reason"`
		}{b, *reason})
		if err != nil {
			return err
		}
		method, body = http.MethodPost, bytes.NewReader(payload)
	}
	endpoint := "http://" + *addr + path
	if len(query) != 0 {
		endpoint += "?" + query.Encode()
	}
	req, err := http.NewRequest(method, endpoint, body)
	if err != nil {
		return err
	}
	req.Header.Set("X-Radar-Token", *token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("radar hub: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil {
		return err
	}
	if len(b) > 1<<20 {
		return errors.New("radar hub: response exceeds 1 MiB")
	}
	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(b, &failure) == nil && failure.Error != "" {
			return fmt.Errorf("radar hub: %s (%d)", failure.Error, resp.StatusCode)
		}
		return fmt.Errorf("radar hub: HTTP %d", resp.StatusCode)
	}
	if warning := resp.Header.Get("X-Radar-Audit-Error"); warning != "" {
		fmt.Fprintln(os.Stderr, "radar: configuration saved, but audit failed:", warning)
	}
	if cmd == "config" && action == "export" {
		return os.WriteFile(*file, b, 0o600)
	}
	_, err = os.Stdout.Write(b)
	return err
}

func radarCLIConfigName(name string) bool {
	switch name {
	case "commitments", "overrides", "groups", "alerts", "audience", "holidays":
		return true
	}
	return false
}
