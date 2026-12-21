package buildjob

import (
	"os"
	"path/filepath"
	"strings"
)

// Check for surviving writers which closed inherited FDs, and nested mounts.
// Ownership is established separately by the private receipt and directory lock.
func idle(path string) error {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 4 && (strings.HasPrefix(fields[4]+"/", path+"/") || strings.HasPrefix(fields[3]+"/", path+"/")) {
			return ErrBusy
		}
	}
	procs, err := filepath.Glob("/proc/[0-9]*")
	if err != nil {
		return err
	}
	pid, err := os.Readlink("/proc/self")
	if err != nil {
		return err
	}
	for _, p := range procs {
		if filepath.Base(p) == pid {
			continue
		}
		paths, _ := filepath.Glob(p + "/fd/*")
		for _, item := range append(paths, p+"/cwd", p+"/exe") {
			if dest, err := os.Readlink(item); err == nil && strings.HasPrefix(dest+"/", path+"/") {
				return ErrBusy
			}
		}
	}
	return nil
}
