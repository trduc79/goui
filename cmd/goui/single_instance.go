package main

// One helper per Windows session. A helper stamps its billboard with its build,
// so a new one can tell what already runs: the same or a newer build stays and
// the new one refuses to start; an older one is stopped.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"goui/internal/w32"
)

const (
	billboardClass = "GouiBillboard"
	propBuildID    = "goui.build"      // hash of buildCommit()
	propBuildTime  = "goui.build.time" // commit time, Unix seconds

	// envReplaces holds the process ID of the helper a restarted one replaces.
	envReplaces = "GOUI_HELPER_REPLACES"

	helperStartMutex = `Local\goui-helper-start` // Local: one per session
	helperStopWait   = 5 * time.Second
)

// helperStamp identifies a helper build. The zero value is a helper from before
// builds were stamped.
type helperStamp struct {
	ID   uintptr
	Time int64
}

// refusal says why a helper of build mine must not replace a running one of
// build other; nil means the running one is older and is to be stopped. Two
// builds that cannot be ordered count as the newcomer being newer: it is the
// one a person or an update just started.
func refusal(mine, other helperStamp) error {
	switch {
	case other.ID == 0:
		return nil
	case other.ID == mine.ID:
		return errors.New("a helper of this same build is already running in this session")
	case other.Time != 0 && mine.Time != 0 && other.Time > mine.Time:
		return errors.New("a newer helper is already running in this session")
	}
	return nil
}

func myStamp() helperStamp {
	// FNV-1a; never 0, which means "no stamp".
	h := uint32(2166136261)
	for _, c := range []byte(buildCommit()) {
		h = (h ^ uint32(c)) * 16777619
	}
	s := helperStamp{ID: uintptr(h | 1)}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, kv := range bi.Settings {
			if kv.Key == "vcs.time" {
				if t, err := time.Parse(time.RFC3339, kv.Value); err == nil {
					s.Time = t.Unix()
				}
			}
		}
	}
	return s
}

var (
	siKernel32 = syscall.NewLazyDLL("kernel32.dll")
	siUser32   = syscall.NewLazyDLL("user32.dll")

	siCreateMutex = siKernel32.NewProc("CreateMutexW")
	siImageName   = siKernel32.NewProc("QueryFullProcessImageNameW")
	siSetProp     = siUser32.NewProc("SetPropW")
	siGetProp     = siUser32.NewProc("GetPropW")
)

func siName(s string) uintptr {
	p, _ := syscall.UTF16PtrFromString(s) // constants without NUL
	return uintptr(unsafe.Pointer(p))
}

// stampHelper marks the billboard window with this build.
func stampHelper(hwnd uintptr) {
	s := myStamp()
	siSetProp.Call(hwnd, siName(propBuildID), s.ID)
	siSetProp.Call(hwnd, siName(propBuildTime), uintptr(s.Time))
}

func stampOf(hwnd uintptr) helperStamp {
	id, _, _ := siGetProp.Call(hwnd, siName(propBuildID))
	t, _, _ := siGetProp.Call(hwnd, siName(propBuildTime))
	return helperStamp{ID: id, Time: int64(t)}
}

// runningHelpers returns the billboard windows of other goui processes in this
// session, by process.
func runningHelpers() map[uint32][]uintptr {
	out := map[uint32][]uintptr{}
	w32.EnumTopLevel(func(h uintptr) bool {
		if w32.ClassName(h) == billboardClass {
			if pid := w32.WindowPID(h); pid != uint32(os.Getpid()) {
				out[pid] = append(out[pid], h)
			}
		}
		return true
	})
	return out
}

// claimHelper makes this process the session's only helper, stopping older
// ones, or says why it may not start. Call done once the billboard is stamped.
func claimHelper(logf func(string, ...any)) (done func(), err error) {
	if pid, err := strconv.ParseUint(os.Getenv(envReplaces), 10, 32); err == nil {
		os.Unsetenv(envReplaces)
		waitProcess(uint32(pid), 2*helperStopWait) // the helper that restarted into us
	}
	m, _, callErr := siCreateMutex.Call(0, 0, siName(helperStartMutex))
	if m == 0 {
		return nil, fmt.Errorf("single instance check: %v", callErr)
	}
	done = sync.OnceFunc(func() { syscall.CloseHandle(syscall.Handle(m)) })
	if errors.Is(callErr, syscall.ERROR_ALREADY_EXISTS) {
		done()
		return nil, errors.New("another helper is starting in this session right now")
	}
	mine := myStamp()
	others := runningHelpers()
	// Decide about all of them before stopping any, so a refusal changes nothing.
	for pid, windows := range others {
		if !isGoui(pid) {
			delete(others, pid)
			continue
		}
		for _, h := range windows {
			if err := refusal(mine, stampOf(h)); err != nil {
				done()
				return nil, fmt.Errorf("%w (process %d); stop it first to replace it", err, pid)
			}
		}
	}
	for pid, windows := range others {
		logf("helper: stopping the older helper (process %d)", pid)
		if err := stopHelper(pid, windows); err != nil {
			done()
			return nil, fmt.Errorf("an older helper (process %d) is running and could not be stopped: %w; close its window or run as the same user and elevation", pid, err)
		}
	}
	return done, nil
}

// isGoui reports whether the process runs a goui executable; one that cannot be
// asked is taken to, as its window says so.
func isGoui(pid uint32) bool {
	const queryLimited = 0x1000
	h, err := syscall.OpenProcess(queryLimited, false, pid)
	if err != nil {
		return true
	}
	defer syscall.CloseHandle(h)
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	if r, _, _ := siImageName.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); r == 0 {
		return true
	}
	return strings.HasPrefix(strings.ToLower(filepath.Base(syscall.UTF16ToString(buf[:n]))), "goui")
}

func waitProcess(pid uint32, d time.Duration) (gone bool) {
	const synchronize = 0x00100000
	h, err := syscall.OpenProcess(synchronize, false, pid)
	if err != nil {
		return errors.Is(err, syscall.Errno(87)) // ERROR_INVALID_PARAMETER: no such process
	}
	defer syscall.CloseHandle(h)
	ev, err := syscall.WaitForSingleObject(h, uint32(d.Milliseconds()))
	return err == nil && ev == syscall.WAIT_OBJECT_0
}

// stopHelper closes the helper's windows, which ends it, and terminates a
// process that does not exit (a hung window never reads the message).
func stopHelper(pid uint32, windows []uintptr) error {
	const wmClose = 0x0010
	for _, h := range windows {
		w32.PostMessage(h, wmClose, 0, 0)
	}
	if waitProcess(pid, helperStopWait) {
		return nil
	}
	h, err := syscall.OpenProcess(syscall.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(h)
	if err := syscall.TerminateProcess(h, 1); err != nil {
		return err
	}
	if !waitProcess(pid, helperStopWait) {
		return errors.New("it did not exit")
	}
	return nil
}
