//go:build linux || darwin

package buildjob

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"
)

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
	w, err := settings()
	if err != nil {
		return false, err
	}
	var data []byte
	if runtime.GOOS == "linux" {
		data, err = os.ReadFile("/proc/self/cgroup")
		if err != nil && (w.Scheduler == "xdocker" || os.Getenv("XDOCKER_JOB_ID") != "") {
			return false, ErrSchedule
		}
	}
	if os.Getenv("PX_PLUGIN_SCHEDULED_CHILD") != "" && os.Getenv("XDOCKER_JOB_ID") == "" {
		return false, ErrSchedule
	}
	return admission(w, os.Getenv("XDOCKER_JOB_ID"), string(data))
}

func admission(w workstation, id, groups string) (bool, error) {
	if id != "" || strings.Contains(groups, "/xdockerwork.slice/xdjob-") {
		if !inScope(id, groups) {
			return false, ErrSchedule
		}
		return false, nil
	}
	if w.Scheduler == "none" {
		return false, nil
	}
	if w.Scheduler != "xdocker" || validateRunner(w.Runner) != nil {
		return false, ErrSchedule
	}
	return true, nil
}

// A worker must have been admitted even if local policy permits unscheduled builds.
func Admitted() bool {
	need, err := NeedsSchedule()
	return err == nil && !need && os.Getenv("XDOCKER_JOB_ID") != ""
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
	w, err := settings()
	if err != nil || w.Scheduler != "xdocker" || validateRunner(w.Runner) != nil {
		return ErrSchedule
	}
	argv := []string{"-IB", w.Runner, "--project", project, "--kind", kind, "--source", "px-plugin"}
	if w.State != "" {
		argv = append(argv, "--state", w.State)
	}
	argv = append(argv, "--", exe)
	cmd := exec.CommandContext(ctx, "python3", append(argv, args...)...)
	cmd.Env = append(os.Environ(), "PX_PLUGIN_SCHEDULED_CHILD=1")
	cmd.Stdout = out
	cmd.Stderr = os.Stderr
	// The runner execs systemd-run --scope and forwards TERM to its child.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 30 * time.Second
	return cmd.Run()
}
