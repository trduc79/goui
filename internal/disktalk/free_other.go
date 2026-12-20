//go:build !windows

package disktalk

import "syscall"

func freeBytes(dir string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

// FreeBytes is the exported form for the host collector.
func FreeBytes(dir string) (int64, error) { return freeBytes(dir) }
