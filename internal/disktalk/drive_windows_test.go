//go:build windows

package disktalk

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// pipeFS "creates" files by opening a named pipe whose server never reads, so a
// write blocks in the kernel, like a call to a dead redirector.
type pipeFS struct {
	OSFS
	path string
}

func (p pipeFS) Create(string) (File, error) { return os.OpenFile(p.path, os.O_WRONLY, 0) }

func TestWatchdogFreesAThreadBlockedInTheKernel(t *testing.T) {
	name := fmt.Sprintf(`\\.\pipe\goui-disktalk-test-%d`, time.Now().UnixNano())
	np := syscall.NewLazyDLL("kernel32.dll").NewProc("CreateNamedPipeW")
	pn, _ := syscall.UTF16PtrFromString(name)
	// PIPE_ACCESS_INBOUND, byte mode, 1 instance, tiny buffers
	h, _, e := np.Call(uintptr(unsafe.Pointer(pn)), 1, 0, 1, 64, 64, 0, 0)
	if h == uintptr(syscall.InvalidHandle) {
		t.Skipf("cannot create a named pipe: %v", e)
	}
	defer syscall.CloseHandle(syscall.Handle(h))

	d := NewDrive(pipeFS{path: name}, DriveConfig{OpTimeout: 300 * time.Millisecond, Grace: 3 * time.Second, IOBlock: 1 << 20})
	defer d.Close()
	d.Health.rate = 1e9 // the write deadline is 4x what the rate predicts, at least OpTimeout
	t0 := time.Now()
	_, err := d.WriteFile("ignored", make([]byte, 1<<20)) // far more than the pipe holds, and nobody reads
	took := time.Since(t0)
	if !errors.Is(err, ErrStalled) {
		t.Fatalf("err = %v after %v", err, took)
	}
	if took > 3*time.Second {
		t.Errorf("the blocked write was freed after %v; CancelSynchronousIo did not work", took)
	}
	if d.Health.Info().Stuck != 0 {
		t.Error("the worker was abandoned instead of freed")
	}
}
