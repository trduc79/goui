package rdpbridge

import (
	"strings"
	"testing"
)

func TestExecNameKnowsEveryOp(t *testing.T) {
	for _, op := range []uint8{ExecNop, ExecReadFile, ExecWriteFile, ExecClick, ExecType, ExecKey, ExecQuery, ExecScreenshot,
		ExecLinkPing, ExecAppSnapshot, ExecAppList, ExecAppAct, ExecRestart, ExecTeams, ExecPlugin,
		ExecPS, ExecAz, ExecCtx, ExecRecipe, ExecSQL, ExecJob, ExecDisk, ExecPSStream, ExecCmd, ExecProbeFocus, ExecWakeStats} {
		if n := ExecName(op); strings.HasPrefix(n, "op ") {
			t.Errorf("op %#x has no name", op)
		}
	}
	if ExecName(0xEE) != "op 0xee" {
		t.Errorf("unknown op: %q", ExecName(0xEE))
	}
}
