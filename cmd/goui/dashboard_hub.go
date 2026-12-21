//go:build windows

package main

import (
	"errors"
	"fmt"
	"net"
	"time"

	"goui/internal/rdpbridge"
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
