//go:build !windows

package radar

import (
	"os"
	"time"
)

// arrivalTime is the modification time where there is no creation time.
func arrivalTime(fi os.FileInfo) time.Time { return fi.ModTime() }
