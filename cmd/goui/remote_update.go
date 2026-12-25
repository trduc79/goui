//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"goui/internal/rdpbridge"
)

// goui remote update: bring the helper in the remote session to a given goui
// build (this goui.exe by default) over the disk path, then wait until the
// new helper answers and say which build it runs. It is disk put -install goui
// with the checks around it: which build the helper runs now, that the file is
// a goui, that the helper came back, and on which build.

// updateRestartGrace is how long after the install the old helper may still
// answer: it restarts 3 s after its reply (installUpload) at the earliest, and a
// few seconds after our goodbye (WaitHostDone), so a ping before this could
// reach it.
const updateRestartGrace = 10 * time.Second

// updatePingTimeout bounds one ping while waiting for the new helper.
const updatePingTimeout = 60 * time.Second

// remoteUpdate runs goui remote update [options] [file].
func remoteUpdate(args []string, cli shellCLI, c remoteConn) error {
	if len(args) > 1 {
		return errors.New("usage: goui remote update [-check] [-force] [-target goui|plugin:<name>] [-restart-wait 2m] [-disk-dir DIR] [file]  (options before the file)")
	}
	target := cli.target
	if target == "" || target == "helper" {
		target = "goui"
	}
	if target != "goui" && !strings.HasPrefix(target, "plugin:") {
		return fmt.Errorf("-target %q: use goui or plugin:<name>", target)
	}
	own := buildCommit()

	if strings.HasPrefix(target, "plugin:") {
		// A plugin has its own versions: no build to compare, no restart to wait
		// for (it takes effect when the plugin restarts).
		if cli.check {
			return errors.New("-check compares goui builds; it has nothing to say about a plugin")
		}
		if len(args) == 0 {
			return fmt.Errorf("give the file to install as %s", target)
		}
		cli.install = target
		return putUpload(args, cli, c)
	}
	// What would be installed is checked before anything reaches the session.
	file, want := "", own
	if !cli.check {
		if cli.diskDir == "" {
			return errors.New("update: give -disk-dir or set GOUI_DISK_DIR (the shared folder on this machine that the RDP client redirects, e.g. G:\\goui-disk)")
		}
		var err error
		if len(args) == 1 {
			if file, err = filepath.Abs(args[0]); err != nil {
				return err
			}
			if want, err = fileBuild(file); err != nil {
				return err
			}
		} else if file, err = os.Executable(); err != nil {
			return err
		}
	}

	before, err := askHelperBuild(c)
	if err != nil {
		return err
	}
	if before == "" {
		return errors.New("the running hub is an older goui that does not report the helper's build: stop it (goui remote hub -stop) and run this again")
	}
	if cli.check {
		fmt.Println(updateCheckLine(before, own))
		return nil
	}
	fmt.Printf("helper: goui %s; installing %s (goui %s)\n", describeHelper(before), filepath.Base(file), want)
	if before == want && want != "unknown" && !cli.force {
		fmt.Println("the helper already runs this build; nothing to do (-force installs it again)")
		return nil
	}

	cli.install = "goui"
	if err := putUpload([]string{file}, cli, c); err != nil {
		return err
	}
	t0 := time.Now()
	if !c.direct {
		// The old helper is about to restart. Close the hub's session to it now,
		// while it can still hear the goodbye, so the next ping connects to the
		// new helper instead of waiting on the old session.
		closeHubSession()
	}
	after, err := waitHelperBuild(c, before, want, cli.upWait)
	if err != nil {
		return err
	}
	switch {
	case after == want:
		fmt.Printf("helper: goui %s after %s: updated\n", after, time.Since(t0).Round(time.Second))
	default:
		// The helper is back but on another build than the one sent: say so,
		// it is not what was asked.
		return fmt.Errorf("the helper came back on goui %s, not %s: the install did not take (the billboard in the session shows the build it runs)", describeHelper(after), want)
	}
	return nil
}

// closeHubSession asks the hub to close its helper session, so the next command
// reconnects ("reload", which also re-reads the credentials). Best effort: a
// hub that does not answer just keeps the session until it finds it gone.
func closeHubSession() {
	key, err := linkKey()
	if err != nil {
		return
	}
	_, _ = hubExchange(hubRequest{Cmd: "reload", Auth: rdpbridge.LinkAuth(key)}, 30*time.Second)
}

// askHelperBuild pings the helper and returns the goui build it reported:
// helperUnreported for one from before builds were reported, "" when the hub
// is too old to say.
func askHelperBuild(c remoteConn) (string, error) {
	var build string
	q := c
	q.showStats = false
	q.helper = &build
	if _, err := callRemoteData(remoteCall{op: rdpbridge.ExecLinkPing}, q); err != nil {
		return "", err
	}
	return build, nil
}

// waitHelperBuild waits until the restarted helper answers, and returns its
// build. A reply still on the old build (when it differs from the new one) is
// the old helper before it exited, so the wait goes on.
func waitHelperBuild(c remoteConn, before, want string, wait time.Duration) (string, error) {
	if wait <= 0 {
		wait = 2 * time.Minute
	}
	deadline := time.Now().Add(wait)
	time.Sleep(updateRestartGrace)
	q := c
	q.timeout = min(c.timeout, updatePingTimeout)
	var last error
	for time.Now().Before(deadline) {
		build, err := askHelperBuild(q)
		switch {
		case err != nil:
			last = err
		case build == before && before != want:
			last = fmt.Errorf("the helper still answers on the old build %s", describeHelper(build))
		default:
			return build, nil
		}
		time.Sleep(3 * time.Second)
	}
	return "", fmt.Errorf("the helper did not come back on the new build within %s (%v): open the session and start it again; the old goui.exe is kept next to it as goui.exe.<time>.old", wait, last)
}

// updateCheckLine compares the helper's build with this goui's.
func updateCheckLine(helper, own string) string {
	switch {
	case helper == own:
		return fmt.Sprintf("helper: goui %s, the same build as this goui", helper)
	case helper == helperUnreported:
		return fmt.Sprintf("helper: an older goui that does not report its build; this goui is %s: goui remote update installs it there", own)
	}
	return fmt.Sprintf("helper: goui %s, this goui is %s: goui remote update installs this build there", helper, own)
}

// describeHelper names a helper build for a message.
func describeHelper(build string) string {
	if build == helperUnreported {
		return "(an older build that does not report it)"
	}
	return build
}

// fileBuild asks a goui.exe for its build ("goui 0.1.0 (32c050b2) ..."), and
// refuses a file that does not answer like goui: it would replace the helper.
func fileBuild(path string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "version").Output()
	if err != nil {
		return "", fmt.Errorf("%s does not answer \"version\" like goui (%v): it is not installed as the helper", filepath.Base(path), err)
	}
	build, ok := parseVersionBuild(string(out))
	if !ok {
		return "", fmt.Errorf("%s does not answer \"version\" like goui: it is not installed as the helper", filepath.Base(path))
	}
	return build, nil
}

// parseVersionBuild reads the build from goui's version line,
// "goui 0.1.0 (32c050b2) windows/amd64 go1.24.0".
func parseVersionBuild(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "goui ") {
		return "", false
	}
	_, rest, ok := strings.Cut(s, "(")
	if !ok {
		return "", false
	}
	build, _, ok := strings.Cut(rest, ")")
	if !ok || build == "" {
		return "", false
	}
	return build, true
}
