//go:build windows

package disktalk

import (
	"errors"
	"syscall"
)

// threadHandle is a real handle to the worker's OS thread, which
// CancelSynchronousIo needs.
type threadHandle uintptr

var (
	kernel32              = syscall.NewLazyDLL("kernel32.dll")
	procOpenThread        = kernel32.NewProc("OpenThread")
	procGetCurrentThread  = kernel32.NewProc("GetCurrentThreadId")
	procCancelSynchronous = kernel32.NewProc("CancelSynchronousIo")
)

const threadTerminate = 0x0001 // the access CancelSynchronousIo asks for

func currentThread() threadHandle {
	id, _, _ := procGetCurrentThread.Call()
	h, _, _ := procOpenThread.Call(threadTerminate, 0, id)
	return threadHandle(h)
}

func cancelSyncIO(h threadHandle) {
	if h != 0 {
		procCancelSynchronous.Call(uintptr(h))
	}
}

// Windows error numbers that mean the drive is not there (plan 7.2).
func IsDown(err error) bool {
	var en syscall.Errno
	if errors.As(err, &en) {
		switch en {
		case 53, 1231, 5, 55, 67, 64, 1219: // BAD_NETPATH, NETWORK_UNREACHABLE, ACCESS_DENIED, DEV_NOT_EXIST, BAD_NET_NAME, NETNAME_DELETED, SESSION_CREDENTIAL_CONFLICT
			return true
		}
	}
	return false
}

// IsDiskFull reports ERROR_DISK_FULL / ERROR_HANDLE_DISK_FULL.
func IsDiskFull(err error) bool {
	var en syscall.Errno
	return errors.As(err, &en) && (en == 112 || en == 39)
}

// IsPathNotFound reports ERROR_PATH_NOT_FOUND / ERROR_FILE_NOT_FOUND on a create.
func IsPathNotFound(err error) bool {
	var en syscall.Errno
	return errors.As(err, &en) && (en == 3 || en == 2)
}

// ErrCode is a short text for an error: the Windows error number when there is one.
func ErrCode(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrStalled) {
		return "stalled"
	}
	var en syscall.Errno
	if errors.As(err, &en) {
		return "win32 " + itoa(int(en))
	}
	return shortErr(err)
}
