//go:build windows

package shellx

import (
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

// A Job Object with KILL_ON_JOB_CLOSE: when the helper is done with a command (or
// gives up on it) the whole process tree it started goes with it. powershell.exe
// starts children, and az starts a Python process; killing only the first would
// leave the rest running in the remote session.

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	pCreateJobObject         = kernel32.NewProc("CreateJobObjectW")
	pSetInformationJobObject = kernel32.NewProc("SetInformationJobObject")
	pAssignProcessToJob      = kernel32.NewProc("AssignProcessToJobObject")
	pTerminateJobObject      = kernel32.NewProc("TerminateJobObject")
)

const (
	jobObjectExtendedLimitInformation = 9
	jobLimitKillOnJobClose            = 0x2000
	processSetQuota                   = 0x0100
	processTerminate                  = 0x0001
	createNoWindow                    = 0x08000000
)

type ioCounters struct {
	ReadOperationCount, WriteOperationCount, OtherOperationCount uint64
	ReadTransferCount, WriteTransferCount, OtherTransferCount    uint64
}

type jobBasicLimit struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type jobExtendedLimit struct {
	Basic                 jobBasicLimit
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

type procJob struct{ h syscall.Handle }

// newJob returns a job that kills its processes when closed, or nil when one
// cannot be made (the caller then falls back to killing the process alone).
func newJob() *procJob {
	h, _, _ := pCreateJobObject.Call(0, 0)
	if h == 0 {
		return nil
	}
	info := jobExtendedLimit{}
	info.Basic.LimitFlags = jobLimitKillOnJobClose
	r, _, _ := pSetInformationJobObject.Call(h, jobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if r == 0 {
		syscall.CloseHandle(syscall.Handle(h))
		return nil
	}
	return &procJob{h: syscall.Handle(h)}
}

// assign puts the started process in the job. A child it starts before this call
// returns (a few milliseconds) is not in the job; the job is for the long-lived
// children a command starts later.
func (j *procJob) assign(p *os.Process) {
	if j == nil || p == nil {
		return
	}
	ph, err := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(p.Pid))
	if err != nil {
		return
	}
	defer syscall.CloseHandle(ph)
	pAssignProcessToJob.Call(uintptr(j.h), uintptr(ph))
}

func (j *procJob) kill() {
	if j != nil {
		pTerminateJobObject.Call(uintptr(j.h), 1)
	}
}

func (j *procJob) close() {
	if j != nil {
		syscall.CloseHandle(j.h) // KILL_ON_JOB_CLOSE ends anything still running
	}
}

// prepare hides the console window and applies a raw command line if given.
func prepare(cmd *exec.Cmd, s procSpec) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	if s.RawCmdLine != "" {
		cmd.SysProcAttr.CmdLine = s.RawCmdLine
	}
}
