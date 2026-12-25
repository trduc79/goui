package rdpbridge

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
		ExecPS, ExecPSStream, ExecCmd, ExecAz, ExecCtx, ExecRecipe, ExecSQL, ExecJob, ExecDisk, ExecWakeStats:
		return false
	}
	return true
}
