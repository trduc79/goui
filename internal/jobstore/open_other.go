//go:build !windows

package jobstore

import "os"

// openShared opens path for reading; on Unix a rename over an open file is
// already allowed, so this is just os.Open.
func openShared(path string) (*os.File, error) { return os.Open(path) }
