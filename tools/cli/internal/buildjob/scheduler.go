//go:build linux || darwin

package buildjob

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"
)

const Runner = "/data/workspace/X/XDocker/scripts/workstation-run.py"

var ErrSchedule = errors.New("BUILD_SCHEDULE_INVALID")
var keyPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

func inScope(id, groups string) bool {
	if !keyPattern.MatchString(id) {
		return false
	}
	for _, line := range strings.Split(groups, "\n") {
		if strings.HasSuffix(line, "/xdockerwork.slice/xdjob-"+id+".scope") {
			return true
		}
	}
	return false
}

// Environment alone is not proof of admission. Never retry outside XDocker.
func NeedsSchedule() (bool, error) {
	if !onHome() {
		return false, nil
	}
	id := os.Getenv("XDOCKER_JOB_ID")
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return false, err
	}
	if id == "" && !strings.Contains(string(data), "/xdockerwork.slice/xdjob-") {
		return true, nil
	}
	if !inScope(id, string(data)) {
		return false, ErrSchedule
	}
	return false, nil
}

func Schedule(ctx context.Context, project, kind string, out io.Writer, args ...string) error {
	need, err := NeedsSchedule()
	if err != nil || !need {
		return ErrSchedule
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	argv := []string{"-IB", Runner, "--project", project, "--kind", kind, "--source", "px-plugin", "--", exe}
	cmd := exec.CommandContext(ctx, "python3", append(argv, args...)...)
	cmd.Stdout = out
	cmd.Stderr = os.Stderr
	// The runner execs systemd-run --scope and forwards TERM to its child.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 30 * time.Second
	return cmd.Run()
}
