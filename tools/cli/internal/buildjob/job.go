//go:build linux || darwin

// Package buildjob owns transient CLI build inputs. Persistent artifacts and
// runtime versions never belong to a Job.
package buildjob

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

var ErrUnsafe = errors.New("BUILD_JOB_UNSAFE")
var ErrBusy = errors.New("BUILD_JOB_BUSY")
var ErrSpace = errors.New("BUILD_JOB_SPACE")

const marker = ".home-task.json"

type Job struct {
	Project string `json:"project"`
	Purpose string `json:"purpose"`
	ID      string `json:"task_id"`
	Path    string `json:"path"`
}
type receipt struct {
	Execution string `json:"execution_id"`
	Job
	UID       int       `json:"uid"`
	Scheduled string    `json:"xdocker_job_id,omitempty"`
	Created   time.Time `json:"created_at"`
	Identity  string    `json:"identity"`
	Source    string    `json:"source_sha256,omitempty"`
}

func onHome() bool { host, _ := os.Hostname(); return host == "home-pc-ubuntu" }

func root() (string, error) {
	if onHome() {
		return fmt.Sprintf("/data/runtime/home-build-%d", os.Getuid()), nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "px-plugin", "builds"), nil
}

// The random build ID (or registration secret) is bound to a single project
// and purpose. No path from a saved receipt is ever used for deletion.
func New(project, purpose, key string) (Job, error) {
	base, err := root()
	if err != nil {
		return Job{}, err
	}
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(project+"\x00"+purpose+"\x00"+key)))
	return Job{project, purpose, id, filepath.Join(base, "job."+id)}, nil
}

func private(path string) (string, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real != path || !filepath.IsAbs(path) {
		return "", ErrUnsafe
	}
	var st unix.Stat_t
	if unix.Lstat(path, &st) != nil || int(st.Uid) != os.Getuid() || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&0077 != 0 {
		return "", ErrUnsafe
	}
	return fmt.Sprintf("%d:%d", st.Dev, st.Ino), nil
}

func Space(dir string, mib uint64) error {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return err
	}
	if uint64(st.Bavail)*uint64(st.Bsize) < mib<<20 {
		return ErrSpace
	}
	return nil
}
func (j Job) Src() string    { return filepath.Join(j.Path, "src") }
func (j Job) Tmp() string    { return filepath.Join(j.Path, "tmp") }
func (j Job) Output() string { return filepath.Join(j.Path, "output") }
func (j Job) Create(mib uint64) (err error) {
	base := filepath.Dir(j.Path)
	if !onHome() {
		if err = os.MkdirAll(base, 0700); err != nil {
			return err
		}
	}
	if _, err = private(base); err != nil {
		return err
	}
	if err = Space(base, mib); err != nil {
		return err
	}
	if err = os.Mkdir(j.Path, 0700); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			for _, p := range []string{j.Src(), j.Tmp(), j.Output(), filepath.Join(j.Path, marker), j.Path} {
				_ = os.Remove(p)
			}
		}
	}()
	identity, err := private(j.Path)
	if err != nil {
		return err
	}
	r := receipt{Execution: uuid.NewString(), Job: j, UID: os.Getuid(), Scheduled: os.Getenv("XDOCKER_JOB_ID"), Created: time.Now().UTC(), Identity: identity}
	if err = j.write(r); err != nil {
		return err
	}
	for _, p := range []string{j.Src(), j.Tmp(), j.Output()} {
		if err = os.Mkdir(p, 0700); err != nil {
			return err
		}
	}
	return nil
}
func (j Job) write(r receipt) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	name := filepath.Join(j.Path, ".receipt.tmp")
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer os.Remove(name)
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(name, filepath.Join(j.Path, marker)); err != nil {
		return err
	}
	d, err := os.Open(j.Path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
func (j Job) read() (receipt, error) {
	var r receipt
	identity, err := private(j.Path)
	if err != nil {
		return r, err
	}
	name := filepath.Join(j.Path, marker)
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 || info.Mode().Perm()&0077 != 0 {
		return r, ErrUnsafe
	}
	data, err := os.ReadFile(name)
	if err != nil || json.Unmarshal(data, &r) != nil || r.Job != j || r.UID != os.Getuid() || r.Identity != identity || r.Created.IsZero() {
		return r, ErrUnsafe
	}
	return r, nil
}
func (j Job) RecordSource(hash string) error {
	r, err := j.read()
	if err != nil {
		return err
	}
	r.Source = hash
	return j.write(r)
}
func (j Job) lease() (*os.File, error) {
	if _, err := j.read(); err != nil {
		return nil, err
	}
	f, err := os.Open(j.Path)
	if err != nil {
		return nil, err
	}
	if unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		f.Close()
		return nil, ErrBusy
	}
	return f, nil
}

// Child processes inherit the descriptor, including after their CLI dies.
func (j Job) Attach(cmd *exec.Cmd) (*os.File, error) {
	f, err := j.lease()
	if err != nil {
		return nil, err
	}
	cmd.ExtraFiles = append(cmd.ExtraFiles, f)
	return f, nil
}
func (j Job) Remove() error { return j.RemoveAfter(nil) }

// RemoveAfter runs the caller's final ownership checks under the same
// exclusive lease that protects deletion.
func (j Job) RemoveAfter(check func() error) error {
	if _, err := os.Lstat(j.Path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	f, err := j.lease()
	if err != nil {
		return err
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, e := range entries {
		switch e.Name() {
		case marker, ".receipt.tmp":
			if !e.Type().IsRegular() {
				return ErrUnsafe
			}
		case "src", "tmp", "output":
			if !e.IsDir() {
				return ErrUnsafe
			}
		default:
			return ErrUnsafe
		}
	}
	if err = idle(j.Path); err != nil {
		return err
	}
	if _, err = j.read(); err != nil {
		return err
	}
	current, err := os.Lstat(j.Path)
	pinned, statErr := f.Stat()
	if err != nil || statErr != nil || !os.SameFile(current, pinned) {
		return ErrUnsafe
	}
	if check != nil {
		if err = check(); err != nil {
			return err
		}
	}
	for _, p := range []string{j.Src(), j.Tmp(), j.Output()} {
		if err = os.RemoveAll(p); err != nil {
			return err
		}
	}
	if err = os.Remove(filepath.Join(j.Path, ".receipt.tmp")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err = os.Remove(filepath.Join(j.Path, marker)); err != nil {
		return err
	}
	return os.Remove(j.Path)
}

// Home owns the shared cache. Never accept a caller's project-local cache
// there, and never include a cache in a job's cleanup set.
func GoCache() (string, error) {
	if onHome() {
		base, err := root()
		if err != nil {
			return "", err
		}
		cache := filepath.Join(base, "go-cache")
		if _, err = private(cache); err != nil {
			return "", err
		}
		return cache, nil
	}
	if value := os.Getenv("GOCACHE"); value != "" {
		if !filepath.IsAbs(value) {
			return "", ErrUnsafe
		}
		return value, nil
	}
	base, err := os.UserCacheDir()
	return filepath.Join(base, "go-build"), err
}

func (j Job) Environment(env []string) ([]string, error) {
	cache, err := GoCache()
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	values := map[string]string{
		"GOCACHE": cache, "GO_BUILD_CACHE": cache,
		"BACKEND_GOCACHE": cache, "CLI_BUILD_CACHE": cache,
		"TMPDIR": j.Tmp(), "GOTOOLCHAIN": "local",
		"NPM_CONFIG_CACHE":        filepath.Join(home, ".npm"),
		"NPM_CONFIG_LOGS_DIR":     j.Tmp(),
		"NPM_CONFIG_USERCONFIG":   filepath.Join(j.Tmp(), "npmrc"),
		"NPM_CONFIG_GLOBALCONFIG": "/dev/null",
	}
	if id := os.Getenv("XDOCKER_JOB_ID"); id != "" {
		values["XDOCKER_JOB_ID"] = id
		values["GOMAXPROCS"] = "4"
		values["GOFLAGS"] = "-p=4"
	}
	out := make([]string, 0, len(env)+len(values))
	for _, v := range env {
		k, _, _ := strings.Cut(v, "=")
		if _, ok := values[k]; !ok {
			out = append(out, v)
		}
	}
	for k, v := range values {
		out = append(out, k+"="+v)
	}
	return out, nil
}

type contextKey struct{}

func (j Job) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, contextKey{}, j)
}
func From(ctx context.Context) (Job, bool) { j, ok := ctx.Value(contextKey{}).(Job); return j, ok }

// MakeCacheArgs overrides project-local defaults, including := assignments.
func MakeCacheArgs(cache string) []string {
	return []string{"GO_BUILD_CACHE=" + cache, "BACKEND_GOCACHE=" + cache, "CLI_BUILD_CACHE=" + cache}
}
