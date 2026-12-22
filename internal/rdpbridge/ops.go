package rdpbridge

import "fmt"

// Exec operation codes the helper's executor may run. The helper refuses anything
// not registered on its Executor, so these are the complete remote surface of
// the app link. They sit in the same Exec namespace as ExecReadFile and friends.
const (
	// ExecLinkPing answers "pong". It checks the whole link without touching
	// any app.
	ExecLinkPing uint8 = 0x10
	// ExecAppSnapshot returns a compact, read-only UI snapshot of one app window
	// in the helper's session. Argument: "<app>" or "<app> <max elements>".
	ExecAppSnapshot uint8 = 0x20
	// ExecAppList returns the JSON list of app names the helper can snapshot.
	ExecAppList uint8 = 0x21
	// ExecAppAct performs one action in an app window: invoke, select, toggle,
	// expand, setvalue, click, key or type. Argument: JSON {app, action, name,
	// type, nth, value}. Gating of content-changing actions is done by the host.
	ExecAppAct uint8 = 0x22
	// ExecRestart starts a fresh helper process with the same arguments and exits
	// this one after replying. Argument: none.
	ExecRestart uint8 = 0x23
	// ExecTeams runs one read or navigation command of the Teams client in the
	// helper's session, like `goui teams` does locally: status, chats, open, read
	// scroll or snapshot. Argument: JSON {args: [...]}, the arguments of `goui teams`. Sending
	// messages is deliberately not available here.
	ExecTeams uint8 = 0x24
	// ExecPlugin runs one allowlisted command of a plugin installed in the helper's
	// session (edgeai for Microsoft Edge is the built-in one), through the plugin's
	// hub, which is started when it is not running. Argument: JSON {plugin, args}.
	ExecPlugin uint8 = 0x25
	ExecEdge   uint8 = 0x25

	// The shell operations exist on a helper only when it was started with -shell
	// (see docs/plan-powershell-helper.md).

	// ExecPS runs one PowerShell script as the helper's user. Argument: JSON
	// shellreq.PSReq. High risk: only with -shell ps.
	ExecPS uint8 = 0x26
	// ExecAz runs one read-only Azure CLI command from the helper's allowlist.
	// Argument: JSON shellreq.AzReq (compact form available).
	ExecAz uint8 = 0x27
	// ExecCtx shows or changes the helper's context values (subscription, resource
	// group, data factory...). Argument: JSON shellreq.CtxReq (compact form available).
	ExecCtx uint8 = 0x2B
	// ExecRecipe runs a built-in recipe (adf.runs, adf.health...). Argument: JSON
	// shellreq.RecipeReq (compact form available).
	ExecRecipe uint8 = 0x29
	// ExecSQL runs one read-only SELECT on a configured SQL Server alias. Argument:
	// JSON shellreq.SQLReq (compact form available). Only with -shell sql.
	ExecSQL uint8 = 0x28
	// ExecJob lists, reads, cancels or drops the helper's background jobs.
	// Argument: JSON shellreq.JobReq (compact form available).
	ExecJob uint8 = 0x2A
	// ExecDisk controls the bulk path over the redirected drive: status, probe,
	// export, resend, cancel, resume. Argument: JSON shellreq.DiskReq. Only with -disk.
	ExecDisk uint8 = 0x2C
	// ExecPSStream runs one PowerShell script with stdin lines available to it
	// (read with [Console]::In.ReadLine()). Argument: JSON shellreq.PSReq. Only
	// with -shell ps; the helper serves it as a stream handler.
	ExecPSStream uint8 = 0x2D
	// ExecCmd runs one command line with cmd.exe as the helper's user, for a
	// session where PowerShell is missing or blocked. Argument: JSON shellreq.CmdReq.
	// High risk: only with -shell cmd.
	ExecCmd uint8 = 0x2E
	// ExecProbeFocus is probe 7b's helper side (plan 13.3): it holds the
	// billboard's focus retake back for the seconds in its argument (at most
	// 15) and gives focus to a small goui window that closes itself then, so
	// the code turns red while the host tries a posted click on it. It touches
	// no other window.
	ExecProbeFocus uint8 = 0x2F
)

// ExecName names an exec operation for logs and the audit log: the name the
// helper registers it under, or its number.
func ExecName(op uint8) string {
	switch op {
	case ExecNop:
		return "nop"
	case ExecReadFile:
		return "readfile"
	case ExecWriteFile:
		return "writefile"
	case ExecClick:
		return "click"
	case ExecType:
		return "type"
	case ExecKey:
		return "key"
	case ExecQuery:
		return "query"
	case ExecScreenshot:
		return "screenshot"
	case ExecLinkPing:
		return "ping"
	case ExecAppSnapshot:
		return "snapshot"
	case ExecAppList:
		return "apps"
	case ExecAppAct:
		return "act"
	case ExecRestart:
		return "restart"
	case ExecTeams:
		return "teams"
	case ExecPlugin:
		return "plugin"
	case ExecPS:
		return "ps"
	case ExecAz:
		return "az"
	case ExecCtx:
		return "ctx"
	case ExecRecipe:
		return "recipe"
	case ExecSQL:
		return "sql"
	case ExecJob:
		return "job"
	case ExecDisk:
		return "disk"
	case ExecPSStream:
		return "ps-stream"
	case ExecCmd:
		return "cmd"
	case ExecProbeFocus:
		return "probe-focus"
	}
	return fmt.Sprintf("op 0x%02x", op)
}

// DrivesWindows reports whether op may drive windows in the helper's session:
// real input, focus, or a window's state (plan 13.9). Such an op turns the
// helper's code yellow and runs alone (Executor.SetWindowOps). The ops listed
// here only start processes, read or write files, or talk to the host, so
// they leave the code black and may overlap. Any other op, a new one
// included, counts as driving windows until it is listed here.
//
// A PowerShell or cmd script can still start a program with a window of its
// own. The billboard then turns red and takes focus back within seconds, as
// it does when anything else takes focus; a script that drives windows on
// purpose belongs in an app op instead.
func DrivesWindows(op uint8) bool {
	switch op {
	case ExecNop, ExecReadFile, ExecWriteFile, ExecLinkPing, ExecAppList,
		ExecPS, ExecPSStream, ExecCmd, ExecAz, ExecCtx, ExecRecipe, ExecSQL, ExecJob, ExecDisk:
		return false
	}
	return true
}

// IsDiskOp reports whether op belongs to the disk (bulk) path.
func IsDiskOp(op uint8) bool { return op == ExecDisk }

// IsStreamOp reports whether op is served by a stream handler, i.e. it can
// consume stdin sent as OpInput messages while it runs.
func IsStreamOp(op uint8) bool { return op == ExecPSStream }

// IsShellOp reports whether op belongs to the shell family of operations.
func IsShellOp(op uint8) bool {
	switch op {
	case ExecPS, ExecPSStream, ExecCmd, ExecAz, ExecCtx, ExecRecipe, ExecSQL, ExecJob:
		return true
	}
	return false
}

// HelloCapShell is the Hello.Caps bit a helper sets when it serves shell operations.
const HelloCapShell uint16 = 2

// HelloCapDisk is the Hello.Caps bit a helper sets when it was started with -disk.
const HelloCapDisk uint16 = 4

// HelloCapLowerLines is the Hello.Caps bit a helper sets when it decodes typed
// lines case-insensitively. Background input needs it: posted unshifted keys
// arrive lowercase.
const HelloCapLowerLines uint16 = 8
