//go:build !windows

package disktalk

// watchDir does nothing here: the collector's timer is the only scan.
func watchDir(dir string, onChange func(), stop <-chan struct{}) {}
