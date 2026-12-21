//go:build windows

package main

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"goui/internal/portal"
	"goui/internal/rdpbridge"
	"goui/internal/w32"
)

// hubState says whether the hub's socket accepts connections.
func hubState() string {
	c, err := net.DialTimeout("unix", hubSocketPath(), 300*time.Millisecond)
	if err != nil {
		return "hub not running"
	}
	c.Close()
	return "hub running"
}

// portalSessions reports the hub's own state and the remote desktop windows
// open on this machine.
func portalSessions() []portal.Session {
	out := []portal.Session{}
	if key, err := linkKey(); err != nil {
		out = append(out, portal.Session{Kind: "hub", Title: "hub", State: "unknown", Detail: err.Error()})
	} else if rep, err := hubExchange(hubRequest{Cmd: "status", Auth: rdpbridge.LinkAuth(key)}, 2*time.Second); err != nil {
		out = append(out, portal.Session{Kind: "hub", Title: "hub", State: "not running"})
	} else if rep.Err != "" {
		out = append(out, portal.Session{Kind: "hub", Title: "hub", State: "error", Detail: rep.Err})
	} else {
		out = append(out, portal.Session{Kind: "hub", Title: "hub", State: "running", Detail: rep.Status})
	}
	return append(out, rdpSessions()...)
}

// rdpSessions lists the open remote desktop session windows: real top-level
// windows of mstsc or the Windows App, not the hidden placeholder the class
// also has before a connection.
func rdpSessions() []portal.Session {
	out := []portal.Session{}
	w32.EnumTopLevel(func(h uintptr) bool {
		if !strings.EqualFold(w32.ClassName(h), "TscShellContainerClass") || !w32.IsWindowVisible(h) {
			return true
		}
		exe := strings.ToLower(w32.ProcessName(w32.WindowPID(h)))
		if exe != "mstsc.exe" && exe != "msrdc.exe" {
			return true
		}
		title := w32.WindowCaption(h)
		if title == "" {
			return true
		}
		state := "visible"
		if w32.IsIconic(h) {
			state = "minimized"
		}
		out = append(out, portal.Session{Kind: "rdp", Title: title, State: state, Detail: fmt.Sprintf("%s, window %#x", exe, h)})
		return true
	})
	return out
}

// hubLogLines returns the tail of the hub's log file.
func hubLogLines(n int) ([]string, error) { return tailFile(hubLogPath(), n) }

// portalControl performs one portal action on the hub. Starting or restarting
// the hub needs the same link key and RDP session the `goui remote hub`
// command uses.
func portalControl(action string) (any, error) {
	switch action {
	case "hub-status":
		return hubState(), nil
	}
	key, err := linkKey()
	if err != nil {
		return nil, err
	}
	auth := rdpbridge.LinkAuth(key)
	switch action {
	case "hub-start":
		if err := startHub(); err != nil {
			return nil, err
		}
		return "hub started", nil
	case "hub-stop":
		rep, err := hubExchange(hubRequest{Cmd: "stop", Auth: auth}, 5*time.Second)
		if err != nil {
			return nil, errors.New("hub is not running")
		}
		if rep.Err != "" {
			return nil, errors.New(rep.Err)
		}
		return rep.Status, nil
	case "hub-restart":
		var stopErr string
		if rep, err := hubExchange(hubRequest{Cmd: "stop", Auth: auth}, 5*time.Second); err == nil {
			stopErr = rep.Err
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			c, err := net.DialTimeout("unix", hubSocketPath(), 200*time.Millisecond)
			if err != nil {
				break // the old hub is gone
			}
			c.Close()
			if time.Now().After(deadline) {
				return nil, fmt.Errorf("the old hub did not stop (%s); not starting a second one", stopErr)
			}
			time.Sleep(100 * time.Millisecond)
		}
		if err := startHub(); err != nil {
			return nil, err
		}
		return "hub restarted", nil
	default:
		return nil, fmt.Errorf("unknown action %q (use hub-status, hub-start, hub-stop or hub-restart)", action)
	}
}
