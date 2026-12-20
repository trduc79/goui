//go:build windows

package edgehub

import (
	"os/exec"
	"syscall"
)

// hide keeps a console window from flashing up for the child process.
func hide(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}
