//go:build !windows

package shellx

import (
	"os"
	"os/exec"
)

// On other systems only the process itself is killed; goui's helper runs on
// Windows, this keeps the package building and its pure parts testable.
type procJob struct{}

func newJob() *procJob                { return nil }
func (j *procJob) assign(*os.Process) {}
func (j *procJob) kill()              {}
func (j *procJob) close()             {}

func prepare(cmd *exec.Cmd, s procSpec) {}
