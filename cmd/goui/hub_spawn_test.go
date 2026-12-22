//go:build windows

package main

import "testing"

// The hub must not be spawned with a hidden show-state: its first ShowWindow
// call would then hide the Remote Desktop window it brings forward.
func TestHubSysProcAttrDoesNotHideWindows(t *testing.T) {
	attr := hubSysProcAttr()
	if attr.HideWindow {
		t.Error("HideWindow is set: the hub's first ShowWindow call would hide the session window")
	}
	const detached, newGroup = 0x00000008, 0x00000200
	if attr.CreationFlags&detached == 0 || attr.CreationFlags&newGroup == 0 {
		t.Errorf("CreationFlags = %#x, want DETACHED_PROCESS and CREATE_NEW_PROCESS_GROUP", attr.CreationFlags)
	}
}
