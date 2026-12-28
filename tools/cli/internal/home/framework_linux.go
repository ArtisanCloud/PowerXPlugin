package home

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/mod/modfile"
)

const goSDK = "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go"

type localFramework struct {
	Mode     string `yaml:"mode"`
	Root     string `yaml:"root"`
	Backend  bool   `yaml:"backend"`
	Frontend bool   `yaml:"frontend"`
}

func (f *localFramework) enabled(name string) bool {
	return f != nil && (name == backend && f.Backend || name == admin && f.Frontend)
}

func (p *project) validateFramework() error {
	f := p.Framework
	if f == nil {
		return nil
	}
	real, err := filepath.EvalSymlinks(f.Root)
	if err != nil || real != f.Root || !filepath.IsAbs(real) || real == "/" || f.Mode != "local" || !f.Backend && !f.Frontend || strings.ContainsAny(real, "\r\n") {
		return errors.New("RUNTIME_FRAMEWORK")
	}
	for _, name := range []string{backend, admin} {
		if f.enabled(name) && (p.Components[name] == nil || p.Components[name].Build != nil) {
			return errors.New("RUNTIME_FRAMEWORK")
		}
	}
	return nil
}

// Hash the exact component inputs, including untracked source. Skip runtime
// files, package managers' caches and build products. Do not follow symlinks.
func sourceHash(root string, parts ...string) (string, error) {
	h := sha256.New()
	for _, part := range parts {
		base := filepath.Join(root, part)
		if real, err := filepath.EvalSymlinks(base); err != nil || real != base || !inside(root, base) {
			return "", errors.New("RUNTIME_UNSAFE_FILE")
		}
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			if ignoreSource(rel) {
				return skip(d)
			}
			if d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			return hashFile(h, root, path, info)
		})
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (f *localFramework) identity(ctx context.Context, name string) (*frameworkSource, error) {
	if !f.enabled(name) {
		return nil, nil
	}
	git := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"--no-optional-locks", "-C", f.Root}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		data, err := cmd.Output()
		return strings.TrimSpace(string(data)), err
	}
	top, err := git("rev-parse", "--show-toplevel")
	if err != nil || top != f.Root {
		return nil, errors.New("RUNTIME_FRAMEWORK")
	}
	head, err := git("rev-parse", "--verify", "HEAD")
	if err != nil || len(head) != 40 && len(head) != 64 {
		return nil, errors.New("RUNTIME_FRAMEWORK")
	}
	parts := []string{"framework/backend/go"}
	if name == admin {
		parts = []string{"framework/frontend/nuxt/framework-admin", "framework/frontend/nuxt/framework-client"}
	}
	dirty, err := git(append([]string{"status", "--porcelain", "--untracked-files=all", "--"}, parts...)...)
	if err != nil {
		return nil, errors.New("RUNTIME_FRAMEWORK")
	}
	hash, err := sourceHash(f.Root, parts...)
	if err != nil {
		return nil, errors.New("RUNTIME_FRAMEWORK")
	}
	return &frameworkSource{Commit: head, SHA: hash, Dirty: dirty != ""}, nil
}

// Always use an isolated .mod/.sum pair. Relative local replaces would
// silently depend on the caller's checkout, so only the reviewed SDK is valid.
func (p *project) module(dir, tmp string) (string, error) {
	path := filepath.Join(dir, "go.mod")
	if !localFile(path) {
		return "", errors.New("RUNTIME_BUILD_CONFIG")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	m, err := modfile.Parse(path, data, nil)
	if err != nil {
		return "", errors.New("RUNTIME_BUILD_CONFIG")
	}
	local := p.Framework.enabled(backend)
	for _, r := range m.Replace {
		if r.New.Version == "" && (!local || r.Old.Path != goSDK) {
			return "", errors.New("RUNTIME_FRAMEWORK")
		}
	}
	if local {
		target := filepath.Join(p.Framework.Root, "framework/backend/go")
		file := filepath.Join(target, "go.mod")
		if !localFile(file) {
			return "", errors.New("RUNTIME_FRAMEWORK")
		}
		sdk, err := os.ReadFile(file)
		if err != nil || modfile.ModulePath(sdk) != goSDK {
			return "", errors.New("RUNTIME_FRAMEWORK")
		}
		required := false
		for _, r := range m.Require {
			if r.Mod.Path == goSDK {
				required = true
			}
		}
		if !required {
			return "", errors.New("RUNTIME_FRAMEWORK")
		}
		for _, r := range m.Replace {
			if r.Old.Path == goSDK {
				if err = m.DropReplace(goSDK, r.Old.Version); err != nil {
					return "", err
				}
			}
		}
		m.Cleanup()
		if err = m.AddReplace(goSDK, "", target, ""); err != nil {
			return "", err
		}
		data, err = m.Format()
		if err != nil {
			return "", err
		}
	}
	alternate := filepath.Join(tmp, "plugin.mod")
	if err = os.WriteFile(alternate, data, 0600); err != nil {
		return "", err
	}
	sum := filepath.Join(dir, "go.sum")
	if _, err = os.Lstat(sum); !errors.Is(err, os.ErrNotExist) {
		if err = cloneFile(sum, filepath.Join(tmp, "plugin.sum"), 0600, false); err != nil {
			return "", err
		}
	}
	return alternate, nil
}

// Install the two public package file lists into the disposable npm tree.
// No link to writable Framework sources is exposed to application scripts.
func (f *localFramework) installFrontend(dir, tmp string, reserve int) error {
	for _, short := range []string{"admin", "client"} {
		pkg := "framework-" + short
		want := "@artisan-cloud/plugin-" + pkg
		root := filepath.Join(f.Root, "framework/frontend/nuxt", pkg)
		manifest := filepath.Join(root, "package.json")
		target := filepath.Join(dir, "node_modules", want)
		if !localFile(manifest) || !localFile(filepath.Join(target, "package.json")) {
			return errors.New("RUNTIME_FRAMEWORK")
		}
		var sdk, installed struct {
			Name  string
			Files []string
		}
		data, err := os.ReadFile(manifest)
		if err != nil || json.Unmarshal(data, &sdk) != nil || sdk.Name != want || len(sdk.Files) == 0 {
			return errors.New("RUNTIME_FRAMEWORK")
		}
		data, err = os.ReadFile(filepath.Join(target, "package.json"))
		if err != nil || json.Unmarshal(data, &installed) != nil || installed.Name != want {
			return errors.New("RUNTIME_FRAMEWORK")
		}
		stage := filepath.Join(tmp, pkg)
		if err = os.Mkdir(stage, 0700); err != nil {
			return err
		}
		for _, item := range append([]string{"package.json"}, sdk.Files...) {
			if !filepath.IsLocal(item) || filepath.Clean(item) != item || item == "." || ignoreSource(item) {
				return errors.New("RUNTIME_FRAMEWORK")
			}
			if err = copyPart(root, stage, item, true, reserve); err != nil {
				return err
			}
		}
		if !localFile(filepath.Join(stage, "index.ts")) {
			return errors.New("RUNTIME_FRAMEWORK")
		}
		if err = os.Rename(target, stage+".locked"); err != nil {
			return err
		}
		if err = os.Rename(stage, target); err != nil {
			return err
		}
		if err = os.RemoveAll(stage + ".locked"); err != nil {
			return err
		}
	}
	return nil
}

// Reject private embedded files before allowing Go to compile in place.
func (p *project) inspectPackages(ctx context.Context, dir, tmp, mod string) error {
	path := filepath.Join(tmp, "packages.json")
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	err = p.command(ctx, dir, tmp, out, "go", "list", "-deps", "-mod=readonly", "-modfile="+mod, "-json=Dir,EmbedFiles,Module", "./cmd/plugin")
	if closeErr := out.Close(); err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	input, err := os.Open(path)
	if err != nil {
		return err
	}
	defer input.Close()
	dec := json.NewDecoder(input)
	used := false
	for dec.More() {
		var pkg struct {
			Dir        string
			EmbedFiles []string
			Module     *struct {
				Main      bool
				Path, Dir string
			}
		}
		if err = dec.Decode(&pkg); err != nil {
			return err
		}
		if pkg.Module == nil {
			continue
		}
		sdk := p.Framework.enabled(backend) && pkg.Module.Path == goSDK
		if sdk {
			if pkg.Module.Dir != filepath.Join(p.Framework.Root, "framework/backend/go") {
				return errors.New("RUNTIME_FRAMEWORK")
			}
			used = true
		}
		if !pkg.Module.Main && !sdk {
			continue
		}
		for _, file := range pkg.EmbedFiles {
			name := filepath.Join(pkg.Dir, file)
			rel, err := filepath.Rel(pkg.Module.Dir, name)
			if err != nil || !filepath.IsLocal(rel) || ignoreSource(filepath.Join(backend, rel)) || !localFile(name) {
				return errors.New("RUNTIME_UNSAFE_FILE")
			}
		}
	}
	if p.Framework.enabled(backend) && !used {
		return errors.New("RUNTIME_FRAMEWORK")
	}
	return nil
}

func sourceID(plugin string, fw *frameworkSource) string {
	if fw == nil {
		return plugin
	}
	return digest([]byte(fmt.Sprintf("%s\x00%s\x00%s", plugin, fw.Commit, fw.SHA)))
}
