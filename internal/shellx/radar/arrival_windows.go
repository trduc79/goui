//go:build windows

package radar

import (
	"os"
	"syscall"
	"time"
)

// arrivalTime is when a file arrived: the later of its creation and last write
// time. A copied file keeps the source's write time but gets a new creation
// time, and a file overwritten in place keeps its creation time but gets a new
// write time, so the max is right in both cases (docs/plan-radar.md 6.11.2).
func arrivalTime(fi os.FileInfo) time.Time {
	mod := fi.ModTime()
	if d, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok {
		created := time.Unix(0, d.CreationTime.Nanoseconds())
		if created.After(mod) {
			return created
		}
	}
	return mod
}
