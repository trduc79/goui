//go:build !windows

package plugin

import "os/exec"

func hide(c *exec.Cmd) {}
