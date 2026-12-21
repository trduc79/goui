//go:build !windows

package jobstore

import "os"

// replaceFile renames tmp over path; on Unix that is atomic and works while
// readers have the old file open.
func replaceFile(tmp, path string) error { return os.Rename(tmp, path) }
