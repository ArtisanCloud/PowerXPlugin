//go:build linux || darwin

package buildjob

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// Shared with framework-admin/publisher/workstation.ts. Policy belongs to
// the login account, never to a plugin checkout or a browser request.
type workstation struct {
	Scheduler string `json:"scheduler"`
	Root      string `json:"build_root"`
	Go        string `json:"go_cache"`
	NPM       string `json:"npm_cache"`
	Runner    string `json:"runner"`
	Resource  string `json:"resource_cli"`
	State     string `json:"-"`
}

func policyFile(path string, dst any) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	real, e := filepath.EvalSymlinks(path)
	if err != nil || e != nil || real != path || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || int(info.Sys().(*syscall.Stat_t).Uid) != os.Getuid() || info.Size() > 65536 {
		return false, ErrSchedule
	}
	b, err := os.ReadFile(path)
	if err != nil || !bytes.HasPrefix(bytes.TrimSpace(b), []byte("{")) {
		return false, ErrSchedule
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		return false, ErrSchedule
	}
	return true, nil
}

func absolute(s string) bool {
	return filepath.IsAbs(s) && filepath.Clean(s) == s && s != "/" && !strings.ContainsAny(s, "\x00\n\r")
}

func settings() (workstation, error) {
	u, err := user.Current()
	if err != nil || !absolute(u.HomeDir) {
		return workstation{}, ErrSchedule
	}
	return loadWorkstation(u.HomeDir, os.Getenv)
}

func loadWorkstation(home string, env func(string) string) (workstation, error) {
	var w workstation
	var node struct {
		State   string `json:"state"`
		Runtime string `json:"runtime"`
	}
	found, err := policyFile(filepath.Join(home, ".config/xdocker/build-node.json"), &node)
	if err != nil {
		return w, err
	}
	configured, err := policyFile(filepath.Join(home, ".config/px-plugin/workstation.json"), &w)
	if err != nil {
		return w, err
	}
	if configured && w.Scheduler == "" {
		return w, ErrSchedule
	}
	if found {
		if w.Scheduler == "none" || !absolute(node.State) || node.Runtime == "" {
			return w, ErrSchedule
		}
		w.Scheduler = "xdocker"
		w.State = node.State
		if w.Root == "" {
			w.Root = node.Runtime
		}
		// Standard XDocker layout. A relocated control directory needs an explicit runner.
		if w.Runner == "" && strings.HasSuffix(node.State, "/data/native-admin/workstation") {
			w.Runner = filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(node.State))), "scripts/workstation-run.py")
		}
	}
	if mode := env("PX_PLUGIN_SCHEDULER"); mode != "" {
		if w.Scheduler != "" && mode != w.Scheduler {
			return w, ErrSchedule
		}
		w.Scheduler = mode
	}
	if w.Scheduler == "" {
		w.Scheduler = "none"
	}
	if w.Scheduler != "none" && w.Scheduler != "xdocker" {
		return w, ErrSchedule
	}
	uid := strconv.Itoa(os.Getuid())
	expand := func(path string) string { return strings.ReplaceAll(path, "{uid}", uid) }
	for _, pair := range []struct {
		key string
		ptr *string
	}{
		{"PX_PLUGIN_BUILD_ROOT", &w.Root}, {"PX_PLUGIN_GO_CACHE", &w.Go}, {"PX_PLUGIN_NPM_CACHE", &w.NPM},
		{"PX_PLUGIN_XDOCKER_RUNNER", &w.Runner}, {"PX_PLUGIN_XDOCKER_RESOURCE_CLI", &w.Resource},
	} {
		value := expand(*pair.ptr)
		if v := expand(env(pair.key)); v != "" {
			if value != "" && value != v && (configured || found) {
				return w, ErrSchedule
			}
			value = v
		}
		if value != "" && !absolute(value) {
			return w, ErrUnsafe
		}
		*pair.ptr = value
	}
	if found && w.Root != expand(node.Runtime) {
		return w, ErrSchedule
	}
	if w.Scheduler == "xdocker" {
		if w.Root == "" || w.Runner == "" {
			return w, ErrSchedule
		}
		if w.Resource == "" {
			w.Resource = filepath.Join(filepath.Dir(w.Runner), "xdocker-resource")
		}
	}
	if w.Root == "" {
		w.Root = filepath.Join(home, ".cache/px-plugin/builds")
	}
	if w.Go == "" {
		w.Go = filepath.Join(w.Root, "go-cache")
	}
	if w.NPM == "" {
		w.NPM = filepath.Join(home, ".npm")
	}
	return w, nil
}

func validateRunner(path string) error {
	real, err := filepath.EvalSymlinks(path)
	info, e := os.Lstat(path)
	if !absolute(path) || err != nil || real != path || e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 {
		return ErrSchedule
	}
	uid := int(info.Sys().(*syscall.Stat_t).Uid)
	if uid != 0 && uid != os.Getuid() {
		return ErrSchedule
	}
	return nil
}

func root() (string, error) {
	w, err := settings()
	return w.Root, err
}

// Check the nearest existing ancestor before MkdirAll. An invalid path must
// not create directories through a link even if the final check would fail.
func mkdirLocal(path string) error {
	if !absolute(path) {
		return ErrUnsafe
	}
	for parent := path; ; parent = filepath.Dir(parent) {
		info, err := os.Lstat(parent)
		if errors.Is(err, os.ErrNotExist) && parent != "/" {
			continue
		}
		real, e := filepath.EvalSymlinks(parent)
		if err != nil || e != nil || real != parent || !info.IsDir() {
			return ErrUnsafe
		}
		return os.MkdirAll(path, 0700)
	}
}

func GoCache() (string, error) {
	w, err := settings()
	if err != nil {
		return "", err
	}
	if w.Scheduler == "none" {
		if err = mkdirLocal(w.Go); err != nil {
			return "", err
		}
	}
	if _, err = private(w.Go); err != nil {
		return "", err
	}
	return w.Go, nil
}

func NPMCache() (string, error) {
	w, err := settings()
	if err != nil {
		return "", err
	}
	if err = mkdirLocal(w.NPM); err != nil {
		return "", err
	}
	real, e := filepath.EvalSymlinks(w.NPM)
	info, err := os.Lstat(w.NPM)
	if e != nil || real != w.NPM || err != nil || !info.IsDir() || int(info.Sys().(*syscall.Stat_t).Uid) != os.Getuid() || info.Mode().Perm()&0002 != 0 {
		return "", ErrUnsafe
	}
	return w.NPM, nil
}
