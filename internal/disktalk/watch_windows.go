//go:build windows

package disktalk

import (
	"syscall"
	"unsafe"
)

var (
	procReadDirChanges = kernel32.NewProc("ReadDirectoryChangesW")
	procCreateEvent    = kernel32.NewProc("CreateEventW")
	procResetEvent     = kernel32.NewProc("ResetEvent")
	procOverlappedRes  = kernel32.NewProc("GetOverlappedResult")
)

const (
	// fileListDirectory is the access a directory watch asks for.
	fileListDirectory = 0x0001
	// errorNotifyEnumDir: the change buffer was too small; names were lost but
	// something did change, so a scan is still due.
	errorNotifyEnumDir = syscall.Errno(1022)
)

// watchDir calls onChange whenever something under dir changes, until stop is
// closed. The read is overlapped, so closing stop cancels the pending read
// (CancelIoEx) instead of waiting for the next change; it returns within half a
// second. It returns at once when dir cannot be watched; the caller's timer is
// the fallback.
func watchDir(dir string, onChange func(), stop <-chan struct{}) {
	p, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return
	}
	h, err := syscall.CreateFile(p, fileListDirectory,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return
	}
	defer syscall.CloseHandle(h)
	ev, _, _ := procCreateEvent.Call(0, 1 /* manual reset */, 0, 0)
	if ev == 0 {
		return
	}
	defer syscall.CloseHandle(syscall.Handle(ev))
	buf := make([]byte, 64<<10)
	filter := uintptr(syscall.FILE_NOTIFY_CHANGE_FILE_NAME | syscall.FILE_NOTIFY_CHANGE_DIR_NAME |
		syscall.FILE_NOTIFY_CHANGE_LAST_WRITE | syscall.FILE_NOTIFY_CHANGE_SIZE)
	for {
		// Checked before every read: a folder that changes all the time signals
		// the event again and again, and the wait below would never time out.
		select {
		case <-stop:
			return
		default:
		}
		var n uint32
		ov := syscall.Overlapped{HEvent: syscall.Handle(ev)}
		r, _, e := procReadDirChanges.Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 1 /* subtree */,
			filter, uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&ov)), 0)
		if r == 0 && e != syscall.ERROR_IO_PENDING {
			return
		}
		// Wait for the event, but look at stop every half second.
		for {
			w, _ := syscall.WaitForSingleObject(syscall.Handle(ev), 500)
			if w == syscall.WAIT_OBJECT_0 {
				break
			}
			select {
			case <-stop:
				_ = syscall.CancelIoEx(h, &ov)
				_, _ = syscall.WaitForSingleObject(syscall.Handle(ev), syscall.INFINITE)
				return
			default:
			}
		}
		done := uint32(0)
		ok, _, err := procOverlappedRes.Call(uintptr(h), uintptr(unsafe.Pointer(&ov)), uintptr(unsafe.Pointer(&done)), 0)
		procResetEvent.Call(ev)
		if ok == 0 {
			if err == errorNotifyEnumDir {
				onChange()
				continue
			}
			return
		}
		if done > 0 {
			onChange()
		}
	}
}
