package disktalk

import (
	"io"
	"os"
	"path/filepath"
)

// File is a file being created on the shared folder.
type File interface {
	Write(p []byte) (int, error)
	Close() error
}

// FS is every operation the helper does on the drive. It is small and fixed on
// purpose (rule R7): create new files, write them, read one small file, check that
// the root is there. The remote never lists, renames or deletes on the drive.
type FS interface {
	Stat(path string) error
	MkdirAll(path string) error
	// Create makes a new file; it fails if the name exists (the names are unique).
	Create(path string) (File, error)
	// ReadSmall reads a small file (the ack), at most max bytes.
	ReadSmall(path string, max int) ([]byte, error)
}

// OSFS uses the os package: the real drive on Windows (from a locked thread, see
// drive.go), a plain folder in tests and on other systems.
type OSFS struct{}

func (OSFS) Stat(path string) error {
	_, err := os.Stat(path)
	return err
}

func (OSFS) MkdirAll(path string) error { return os.MkdirAll(path, 0o700) }

func (OSFS) Create(path string) (File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}

func (OSFS) ReadSmall(path string, max int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, int64(max)))
}

func join(parts ...string) string { return filepath.Join(parts...) }
