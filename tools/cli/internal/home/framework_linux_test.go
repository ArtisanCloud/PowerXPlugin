package home

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/powerx-plugin/cli/internal/buildjob"
)

func TestLocalFrameworkRejectsUnreviewedReferences(t *testing.T) {
	p := loadFixture(t)
	p.Framework = &localFramework{Root: t.TempDir(), Mode: "auto", Backend: true}
	wantCode(t, p.validateFramework(), "RUNTIME_FRAMEWORK")
	p.Framework.Mode = "local"
	p.Components[backend].Build = []string{"true"}
	wantCode(t, p.validateFramework(), "RUNTIME_FRAMEWORK")
	p.Components[backend].Build = nil
	path := filepath.Join(p.root, "backend")
	writeFixture(t, filepath.Join(path, "go.mod"), "module example.org/test\ngo 1.24.0\nreplace example.org/a => ../a\n")
	if _, err := p.module(path, t.TempDir()); err == nil {
		t.Fatal("unexpected_replace")
	}
	if _, err := p.Framework.identity(context.Background(), backend); err == nil {
		t.Fatal("non_git_sdk")
	}
}

func TestHomeStandaloneGoReadOnly(t *testing.T) {
	p := loadFixture(t)
	dir := filepath.Join(p.root, backend)
	writeFixture(t, filepath.Join(dir, "go.mod"), "module example.org/main\n\ngo 1.24.0\n")
	writeFixture(t, filepath.Join(dir, "cmd/plugin/main.go"), "package main\nfunc main(){}\n")
	writeFixture(t, filepath.Join(dir, "bin/plugin"), "preserve")
	token := digest([]byte(p.root))
	job, err := p.job(backend, token)
	if err != nil {
		t.Fatal(err)
	}
	err = p.build(context.Background(), backend, token, func(_ *release, dir string) error {
		requireAbsent(t, job.Path)
		_, err := buildinfo.ReadFile(filepath.Join(dir, "backend/bin/plugin"))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(filepath.Join(dir, "bin/plugin"))
	if err != nil || string(original) != "preserve" {
		t.Fatal("original_binary", err)
	}
	requireAbsent(t, filepath.Join(dir, "go.sum"), filepath.Join(dir, ".cache"))
	writeFixture(t, filepath.Join(dir, "cmd/plugin/.env"), "PRIVATE=fixture")
	writeFixture(t, filepath.Join(dir, "cmd/plugin/main.go"), "package main\nimport _ \"embed\"\n//go:embed .env\nvar secret string\nfunc main(){println(secret)}\n")
	err = p.build(context.Background(), backend, token, func(*release, string) error { t.Fatal("private_embed"); return nil })
	wantCode(t, err, "RUNTIME_UNSAFE_FILE")
	requireAbsent(t, job.Path)
}

// Explicit integration with a real reviewed checkout; no plugin, service,
// registry, credentials or Docker daemon is needed.
func TestHomeLocalFrameworkCheckout(t *testing.T) {
	root := os.Getenv("PX_TEST_FRAMEWORK_CHECKOUT")
	if root == "" {
		t.Skip("PX_TEST_FRAMEWORK_CHECKOUT")
	}
	p, profile := fixture(t)
	writeFixture(t, filepath.Join(p.root, profileFile), profile+"\nframework:\n  mode: local\n  root: "+root+"\n  backend: true\n  frontend: true\n")
	if err := p.load(); err != nil {
		t.Fatal(err)
	}
	if err := privateDir(p.state, true); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(p.root, backend)
	sdk := filepath.Join(root, "framework/backend/go")
	data, err := os.ReadFile(filepath.Join(sdk, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	module := strings.Replace(string(data), "module "+goSDK, "module example.org/test", 1) + "\nrequire " + goSDK + " v0.0.0\n"
	writeFixture(t, filepath.Join(dir, "go.mod"), module)
	if err = cloneFile(filepath.Join(sdk, "go.sum"), filepath.Join(dir, "go.sum"), 0600, false); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(dir, "cmd/plugin/main.go"), "package main\nimport \""+goSDK+"/manifest\"\nfunc main(){println(manifest.ValidatePluginID(\"com.example.fixture\")==nil)}\n")
	token := digest([]byte(p.root))
	for attempt := 0; attempt < 2; attempt++ {
		before, err := sourceHash(p.root, backend)
		if err != nil {
			t.Fatal(err)
		}
		err = p.build(context.Background(), backend, token, func(rel *release, out string) error {
			if rel.Framework == nil || !hashID.MatchString(rel.Framework.SHA) {
				t.Fatal("sdk_provenance")
			}
			info, err := buildinfo.ReadFile(filepath.Join(out, "backend/bin/plugin"))
			if err != nil {
				return err
			}
			for _, dep := range info.Deps {
				if dep.Path == goSDK && dep.Replace != nil {
					t.Logf("commit=%s dirty=%t sdk=%s artifact=%s", rel.Framework.Commit, rel.Framework.Dirty, rel.Framework.SHA, rel.SHA)
					return nil
				}
			}
			return errors.New("sdk_not_linked")
		})
		if err != nil {
			t.Fatal(err)
		}
		after, err := sourceHash(p.root, backend)
		if err != nil || before != after {
			t.Fatal("mutated_backend", err)
		}
	}
	// npm ci with a no-network fixture. The install hook creates the two locked
	// package slots; the build script must see real, byte-identical SDK files.
	frontend := filepath.Join(p.root, admin)
	writeFixture(t, filepath.Join(frontend, "package-lock.json"), "{\"lockfileVersion\":3,\"packages\":{\"\":{}}}")
	manifest := map[string]any{"scripts": map[string]string{"postinstall": "node install.cjs", "build": "node build.cjs"}}
	pkg, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(frontend, "package.json"), string(pkg))
	writeFixture(t, filepath.Join(frontend, "install.cjs"), "const fs=require('fs');for(const s of ['admin','client']){const name='@artisan-cloud/plugin-framework-'+s;const path='node_modules/'+name;fs.mkdirSync(path,{recursive:true});fs.writeFileSync(path+'/package.json',JSON.stringify({name}))}")
	script := "const fs=require('fs');const hash=p=>require('crypto').createHash('sha256').update(fs.readFileSync(p)).digest('hex');\n"
	for _, short := range []string{"admin", "client"} {
		file, err := os.ReadFile(filepath.Join(root, "framework/frontend/nuxt/framework-"+short, "index.ts"))
		if err != nil {
			t.Fatal(err)
		}
		script += fmt.Sprintf("if(hash('node_modules/@artisan-cloud/plugin-framework-%s/index.ts')!=='%x')process.exit(2);\n", short, sha256.Sum256(file))
	}
	script += "fs.mkdirSync('.output/server',{recursive:true});fs.writeFileSync('.output/server/index.mjs','export default {}')"
	writeFixture(t, filepath.Join(frontend, "build.cjs"), script)
	before, err := sourceHash(p.root, admin)
	if err != nil {
		t.Fatal(err)
	}
	err = p.build(context.Background(), admin, token, func(rel *release, out string) error {
		if rel.Framework == nil || !localFile(filepath.Join(out, "web-admin/.output/server/index.mjs")) {
			t.Fatal("frontend_output")
		}
		t.Logf("frontend_commit=%s dirty=%t sdk=%s", rel.Framework.Commit, rel.Framework.Dirty, rel.Framework.SHA)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	after, err := sourceHash(p.root, admin)
	if err != nil || before != after {
		t.Fatal("mutated_frontend", err)
	}
	requireAbsent(t, filepath.Join(frontend, "node_modules"), filepath.Join(frontend, ".output"))
}

func TestHomeRecoversOnlyOwnedJob(t *testing.T) {
	p := loadFixture(t)
	token := digest([]byte(p.root))
	j, err := p.job(backend, token)
	if err != nil {
		t.Fatal(err)
	}
	if err = j.Create(1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := j.Remove(); err != nil {
			t.Error(err)
		}
	})
	if err = p.cleanupBuild(admin, token); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(j.Path); err != nil {
		t.Fatal("other_component", err)
	}
	if err = p.cleanupBuild(backend, token); err != nil {
		t.Fatal(err)
	}
	requireAbsent(t, j.Path)
	if _, err := buildjob.GoCache(); err != nil {
		t.Fatal(err)
	}
}
