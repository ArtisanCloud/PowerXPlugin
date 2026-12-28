package home

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRuntimeTargetsAndAlias(t *testing.T) {
	p, _ := fixture(t)
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]bool{}
	for _, name := range []string{"home", "office", "studio-3.internal", "default"} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			args := []string{"init", "--entry", p.root}
			if name != "default" {
				args = append([]string{"--target", name}, args...)
			}
			if err := Run(context.Background(), args, &buf, "en"); err != nil {
				t.Fatal(err)
			}
			var r result
			if json.Unmarshal(buf.Bytes(), &r) != nil || r.Target != name || r.Profile != "deploy/"+name+".yaml" {
				t.Fatal(buf.String())
			}
			f := filepath.Join(p.root, r.Profile)
			data, err := os.ReadFile(f)
			if err != nil || !strings.Contains(string(data), host) {
				t.Fatal(name, err)
			}
			instance, err := resolveTarget(p.root, name)
			if err != nil {
				t.Fatal(err)
			}
			if paths[instance.state] || paths[instance.name(backend)] {
				t.Fatal(name)
			}
			paths[instance.state] = true
			paths[instance.name(backend)] = true
			if name == legacyTarget {
				if instance.state != p.state || instance.name(backend) != "px-home-"+p.id+"-backend" {
					t.Fatal(name)
				}
				err = RunLegacy(context.Background(), []string{"init", "--entry", p.root}, &buf, "zh")
				if err == nil || !strings.Contains(err.Error(), "RUNTIME_MIGRATION_REVIEW_REQUIRED") {
					t.Fatal(err)
				}
			}
			writeFixture(t, f, strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(string(data), "review-required", "code-only"), `readback: ""`, "readback: /version"), "host: "+host, "host: wrong-host"))
			wantCode(t, instance.load(), "RUNTIME_HOST")
		})
	}
	for _, args := range [][]string{{"init", "--target", "../x"}, {"init", "--target", "/tmp"}, {"--target", "x", "init", "--target", "y"}, {"init", "--target", ""}, {"status", "--target", "."}, {"status", "--target", "bad/name"}} {
		if _, err := parse(args); err == nil {
			t.Fatal(args)
		}
	}
}
func TestRuntimeSourceBoundaries(t *testing.T) {
	p := loadFixture(t)
	put := func(path, value string) { writeFixture(t, filepath.Join(p.root, path), value) }
	put("plugin.yaml", testManifest+"migrations:\n  entry: backend/bin/migrate\n  workdir: backend\n  args: [setup, --file=tests/live.sql]\n")
	p.MigrationSources = []string{"fixtures/release"}
	put("fixtures/release/custom.sql", "1")
	put("backend/tests/live.sql", "1")
	current := func() *registration {
		hash, err := p.guards()
		if err != nil {
			t.Fatal(err)
		}
		return &registration{Target: p.target, GuardVersion: 2, Guards: hash}
	}
	st := current()
	for _, path := range []string{"tests/schema.sql", "backend/tests/data.sql", "backend/testdata/migrations/schema.sql", "backend/fixtures/init.sql", "backend/cmd/database/migrate/model_test.go", "backend/cmd/database/seed/fixture_test.go", "docs/demo.sql", "backend/internal/repository/fixture_test.sql", "backend/internal/repository/query.sql"} {
		put(path, "2")
		if err := p.validateSource(st); err != nil {
			t.Fatal(path, err)
		}
	}
	for _, path := range []string{"backend/cmd/database/migrate/schema.go", "backend/cmd/database/seed/data.go", "backend/migrations/0001.sql", "backend/migrations/test_seed.sql", "backend/migrations/release_test.sql", "backend/Migrations/Change.cs", "backend/migrations/versions/v1.py", "fixtures/release/custom.sql", "backend/tests/live.sql", "backend/internal/migrations/seed.sql", "backend/db/init.sql", "backend/internal/services/iam/seeder.go"} {
		st = current()
		put(path, "3")
		wantCode(t, p.validateSource(st), "RUNTIME_MIGRATION_REVIEW_REQUIRED")
		st = current()
		if err := os.Remove(filepath.Join(p.root, path)); err != nil {
			t.Fatal(err)
		}
		wantCode(t, p.validateSource(st), "RUNTIME_MIGRATION_REVIEW_REQUIRED")
	}
	st = current()
	put("plugin.yaml", testManifest+"install: {entry: scripts/install.sh}\ndata_lifecycle: {files: [tests/lifecycle.sql]}\n")
	wantCode(t, p.validateSource(st), "RUNTIME_MIGRATION_REVIEW_REQUIRED")
	for _, file := range []string{"scripts/install.sh", "tests/lifecycle.sql"} {
		put(file, "initial")
		st = current()
		put(file, "changed")
		wantCode(t, p.validateSource(st), "RUNTIME_MIGRATION_REVIEW_REQUIRED")
	}
	st = current()
	if err := os.Symlink(t.TempDir(), filepath.Join(p.root, "backend/migrations/redirect")); err != nil {
		t.Fatal(err)
	}
	wantCode(t, p.validateSource(st), "RUNTIME_VALIDATION_FAILED")
	put("backend/bin/file.sql", "1")
	p.MigrationSources = []string{"backend/bin/file.sql"}
	if _, err := p.migrationPaths(nil); err == nil {
		t.Fatal("ignored source")
	}
	p.MigrationSources = []string{"../outside"}
	if _, err := p.guards(); err == nil {
		t.Fatal("unsafe source")
	}
}
func TestExistingRegistrationRequiresProof(t *testing.T) {
	p := loadFixture(t)
	put := func(rel, s string) { writeFixture(t, filepath.Join(p.root, rel), s) }
	put("backend/migrations/01.sql", "v1")
	put("backend/cmd/database/migrate/check_test.go", "test")
	hash, err := p.guardDigest(legacyInputs)
	if err != nil {
		t.Fatal(err)
	}
	old := registration{Target: legacyTarget, Guards: hash}
	put("scripts/tests/addition.sql", "fixture")
	st := old
	if err = p.validateSource(&st); err != nil || st.GuardVersion != 2 {
		t.Fatal(st, err)
	}
	put("backend/tests/fixture.sql", "new test")
	if err = p.validateSource(&st); err != nil {
		t.Fatal(err)
	}
	put("backend/migrations/01.sql", "v2")
	wantCode(t, p.validateSource(&old), "RUNTIME_MIGRATION_REVIEW_REQUIRED")
	wantCode(t, p.validateSource(&st), "RUNTIME_MIGRATION_REVIEW_REQUIRED")
}

func TestRuntimeHostIdentity(t *testing.T) {
	for _, tc := range []struct{ target, host string }{{"home", "machine-a"}, {"office", "office-workstation"}, {"lab.3", "studio-vm-13"}, {"standalone", "developer-laptop"}} {
		t.Run(tc.target, func(t *testing.T) {
			base, profile := fixture(t)
			actual, _ := os.Hostname()
			p, err := resolveTarget(base.root, tc.target)
			if err != nil {
				t.Fatal(err)
			}
			data := []byte(strings.Replace(profile, "host: "+actual, "host: "+tc.host, 1))
			if err = p.decodeForHost(data, tc.host); err != nil {
				t.Fatal(err)
			}
			p.docker = func(context.Context, ...string) (string, error) { return tc.host, nil }
			if err = p.daemon(context.Background()); err != nil {
				t.Fatal(err)
			}
			p.docker = func(context.Context, ...string) (string, error) { return "remote-daemon", nil }
			wantCode(t, p.daemon(context.Background()), "RUNTIME_HOST")
			wantCode(t, p.decodeForHost(data, "other"), "RUNTIME_HOST")
		})
	}
}
