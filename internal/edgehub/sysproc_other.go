//go:build !windows

package edgehub

import "os/exec"

func hide(c *exec.Cmd) {}
