package home

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/powerx-plugin/cli/internal/buildjob"
	"gopkg.in/yaml.v3"
)

func (p *project) space(extraMiB int) error {
	var stat syscall.Statfs_t
	if e := syscall.Statfs(p.state, &stat); e != nil {
		return e
	}
	if stat.Bavail*uint64(stat.Bsize) < (uint64(p.Reserve)+uint64(extraMiB))<<20 {
		return errors.New("RUNTIME_SPACE")
	}
	return nil
}

func (p *project) command(ctx context.Context, dir, tmp string, stdout io.Writer, argv ...string) error {
	job, ok := buildjob.From(ctx)
	if !ok || tmp != job.Tmp() {
		return errors.New("RUNTIME_STATE")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	// No inherited plugin/host tokens, credentials or Docker configuration.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LANG=C.UTF-8",
		"CGO_ENABLED=0", "GOWORK=off", "GOENV=off", "CI=true", "NUXT_TELEMETRY_DISABLED=1"}
	cmd.Stdout = stdout
	env, err := job.Environment(cmd.Env)
	if err != nil {
		return errors.New("RUNTIME_BUILD_CONFIG")
	}
	cmd.Env = env
	lease, err := job.Attach(cmd)
	if err != nil {
		return err
	}
	defer lease.Close()

	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if cmd.Start() != nil {
		return errors.New("RUNTIME_BUILD")
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case err := <-done:
			if err != nil || ctx.Err() != nil {
				return errors.New("RUNTIME_BUILD")
			}
			return p.buildSpace(job)
		case <-ticker.C:
			if err := p.buildSpace(job); err != nil {
				cancel()
				<-done
				return err
			}
		}
	}
}

func (p *project) buildSpace(job buildjob.Job) error {
	cache, e := buildjob.GoCache()
	if e != nil {
		return errors.New("RUNTIME_BUILD_CONFIG")
	}
	npm, e := buildjob.NPMCache()
	if e != nil {
		return errors.New("RUNTIME_BUILD_CONFIG")
	}
	if buildjob.Space(job.Path, uint64(p.Reserve)) != nil || buildjob.Space(cache, uint64(p.Reserve)) != nil || buildjob.Space(npm, uint64(p.Reserve)) != nil {
		return errors.New("RUNTIME_SPACE")
	}
	return p.space(0)
}

func (p *project) compile(ctx context.Context, name, dir, src, tmp string) error {
	c := p.Components[name]
	run := func(args ...string) error { return p.command(ctx, dir, tmp, nil, args...) }
	if c.Build != nil {
		if c.Build[0] == "make" {
			cache, err := buildjob.GoCache()
			if err != nil {
				return errors.New("RUNTIME_BUILD_CONFIG")
			}
			args := append([]string(nil), c.Build...)
			return run(append(args, buildjob.MakeCacheArgs(cache)...)...)
		}
		return run(c.Build...)
	}
	if name == backend {
		mod, err := p.module(dir, tmp)
		if err != nil {
			return err
		}
		if err = p.inspectPackages(ctx, dir, tmp, mod); err != nil {
			return err
		}
		entry := filepath.Join(src, c.entry)
		if _, err := os.Lstat(entry); !errors.Is(err, os.ErrNotExist) {
			return errors.New("RUNTIME_UNSAFE_FILE")
		}
		if err = os.MkdirAll(filepath.Dir(entry), 0700); err != nil {
			return err
		}
		return run("go", "build", "-buildvcs=false", "-mod=readonly", "-modfile="+mod, "-trimpath", "-o", entry, "./cmd/plugin")
	}
	if !localFile(filepath.Join(dir, "package-lock.json")) {
		return errors.New("RUNTIME_BUILD_CONFIG")
	}
	if err := run("npm", "ci", "--include=dev", "--prefer-offline", "--no-audit", "--no-fund", "--workspaces=false"); err != nil {
		return err
	}
	if p.Framework.enabled(admin) {
		if err := p.Framework.installFrontend(dir, tmp, p.Reserve); err != nil {
			return err
		}
	}
	return run("npm", "run", "build")
}

// Standalone code needs its public manifests. The installed runtime's env and
// frontend process env must never become runtime configuration here.
func (p *project) snapshot(name, src string) error {
	if e := copyPart(p.root, src, name, true, p.Reserve); e != nil {
		return e
	}
	return p.publicManifest(src)
}

func (p *project) publicManifest(src string) error {
	b, err := os.ReadFile(filepath.Join(p.root, "plugin.yaml"))
	if err != nil {
		return err
	}
	var doc map[string]any
	if yaml.Unmarshal(b, &doc) != nil || doc["id"] != p.id || doc["version"] != p.version {
		return errors.New("RUNTIME_MANIFEST")
	}
	for _, chain := range [][]string{{"runtime"}, {"frontend", "admin", "process"}} {
		node := doc
		for _, item := range chain {
			node, _ = node[item].(map[string]any)
		}
		delete(node, "env")
	}
	b, err = yaml.Marshal(doc)
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(src, "plugin.yaml"), b, 0600); err != nil {
		return err
	}
	if _, err = os.Lstat(filepath.Join(p.root, "plugin.d")); !errors.Is(err, os.ErrNotExist) {
		return copyPart(p.root, src, "plugin.d", true, p.Reserve)
	}
	return nil
}

func (p *project) collect(name, src, out string) error {
	c := p.Components[name]
	entry := filepath.Join(src, c.entry)
	if !localFile(entry) {
		return errors.New("RUNTIME_ARTIFACT")
	}
	info, e := os.Stat(entry)
	if e != nil || info.Size() == 0 || name == backend && info.Mode()&0100 == 0 {
		return errors.New("RUNTIME_ARTIFACT")
	}
	parts := []string{"web-admin/.output"}
	if name == backend {
		parts = []string{c.entry, "plugin.yaml"}
		if _, err := os.Lstat(filepath.Join(src, "plugin.d")); !errors.Is(err, os.ErrNotExist) {
			parts = append(parts, "plugin.d")
		}
	}
	for _, part := range append(parts, c.Resources...) {
		if err := copyPart(src, out, part, false, p.Reserve); err != nil {
			return err
		}
	}
	return nil
}

func (p *project) job(name, token string) (buildjob.Job, error) {
	return buildjob.New(p.id, p.target+"-"+name, p.root+"\x00"+p.state+"\x00"+token)
}
func (p *project) cleanupBuild(name, token string) error {
	job, err := p.job(name, token)
	if err != nil {
		return err
	}
	if err = job.Recover(p.state, "", nil); errors.Is(err, buildjob.ErrCompletion) {
		return errors.New("RUNTIME_COMPLETION_PENDING")
	} else if errors.Is(err, buildjob.ErrRegistration) {
		return errors.New("RUNTIME_RESOURCE_PENDING")
	} else if errors.Is(err, buildjob.ErrBusy) {
		return errors.New("RUNTIME_BUSY")
	} else if err != nil {
		return errors.New("RUNTIME_STATE")
	}
	return removeBuildDir(p.buildDir(name, token))
}

// Only the validated runtime files are staged next to the version store.
// The build volume and state directory can be on different filesystems.
func (p *project) build(ctx context.Context, name, token string, accept func(*release, string) error) (resultErr error) {
	if need, err := buildjob.NeedsSchedule(); err != nil || need {
		return errors.New("RUNTIME_SCHEDULE")
	}
	c := p.Components[name]
	if err := p.space(c.BuildMiB); err != nil {
		return err
	}
	job, err := p.job(name, token)
	if err != nil {
		return err
	}
	if err = job.Create(uint64(p.Reserve) + uint64(c.BuildMiB)); err != nil {
		if errors.Is(err, buildjob.ErrRegistration) {
			return errors.New("RUNTIME_RESOURCE_PENDING")
		}
		if errors.Is(err, buildjob.ErrSpace) {
			return errors.New("RUNTIME_SPACE")
		}
		return errors.New("RUNTIME_STATE")
	}
	trace, err := job.Trace(p.state, "")
	defer func() {
		if trace != nil {
			if _, err := os.Lstat(job.Path); err == nil && trace.Refresh() != nil {
				resultErr = errors.New("RUNTIME_STATE")
			}
		}
		cleanErr := resultErr
		if !errors.Is(cleanErr, buildjob.ErrCompletion) {
			cleanErr = job.Remove()
		}
		if errors.Is(cleanErr, buildjob.ErrCompletion) {
			resultErr = errors.New("RUNTIME_COMPLETION_PENDING")
		} else if errors.Is(cleanErr, buildjob.ErrRegistration) {
			resultErr = errors.New("RUNTIME_RESOURCE_PENDING")
		} else if errors.Is(cleanErr, buildjob.ErrBusy) {
			resultErr = errors.New("RUNTIME_BUSY")
		} else if cleanErr != nil {
			resultErr = errors.New("RUNTIME_STATE")
		}
		if trace != nil {
			status := "succeeded"
			if resultErr != nil {
				status = "failed"
			}
			if ctx.Err() != nil {
				status = "cancelled"
			}
			if trace.Finish(status, cleanErr) != nil {
				resultErr = errors.New("RUNTIME_STATE")
			}
		}
	}()
	if err != nil {
		return errors.New("RUNTIME_STATE")
	}
	ctx = job.Context(ctx)
	src, tmp := job.Src(), job.Tmp()
	dir := filepath.Join(src, name)
	direct := name == backend && c.Build == nil
	var live string
	if direct {
		dir = filepath.Join(p.root, backend)
		if !localFile(filepath.Join(dir, "go.mod")) {
			return errors.New("RUNTIME_BUILD_CONFIG")
		}
		live, err = sourceHash(p.root, backend)
		if err != nil {
			return err
		}
		if err = p.publicManifest(src); err != nil {
			return err
		}
		for _, part := range c.Resources {
			if ignoreSource(part) {
				return errors.New("RUNTIME_UNSAFE_FILE")
			}
			if err = copyPart(p.root, src, part, true, p.Reserve); err != nil {
				return err
			}
		}
	} else if err = p.snapshot(name, src); err != nil {
		return err
	}
	source, _, err := treeDigest(src)
	if err != nil {
		return err
	}
	if direct {
		source = digest([]byte(source + live))
	}
	fw, err := p.Framework.identity(ctx, name)
	if err != nil {
		return err
	}
	source = sourceID(source, fw)
	trace.Source = source
	if err = trace.Save(); err != nil {
		return errors.New("RUNTIME_STATE")
	}
	if err = job.RecordSource(source); err != nil {
		return err
	}
	if err = p.buildSpace(job); err != nil {
		return err
	}
	if err = p.compile(ctx, name, dir, src, tmp); err != nil {
		return err
	}
	if direct {
		now, err := sourceHash(p.root, backend)
		if err != nil || now != live {
			return errors.New("RUNTIME_CONFIG_DRIFT")
		}
	}
	if fw != nil {
		now, err := p.Framework.identity(ctx, name)
		if err != nil || now == nil || *fw != *now {
			return errors.New("RUNTIME_CONFIG_DRIFT")
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	work := p.buildDir(name, token)
	if err = createBuildDir(work); err != nil {
		return err
	}
	defer func() {
		if err := removeBuildDir(work); err != nil {
			resultErr = err
		}
	}()
	out := filepath.Join(work, "artifact")
	if err = os.Mkdir(out, 0700); err != nil {
		return err
	}
	if err = p.collect(name, src, out); err != nil {
		return err
	}
	if err = trace.Refresh(); err != nil {
		return errors.New("RUNTIME_STATE")
	}
	if err = job.Remove(); err != nil {
		if errors.Is(err, buildjob.ErrCompletion) {
			return err
		}
		if errors.Is(err, buildjob.ErrBusy) {
			return errors.New("RUNTIME_BUSY")
		}
		return errors.New("RUNTIME_STATE")
	}
	id, _, err := treeDigest(out)
	if err != nil {
		return err
	}
	if err = p.space(0); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	trace.Artifact = id
	return accept(&release{SHA: id, Source: source, Framework: fw, Version: p.version}, out)
}
