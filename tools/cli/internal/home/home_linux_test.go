package home

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var profileFile = targetFile(legacyTarget)

func resolve(entry string) (*project, error) { return resolveTarget(entry, legacyTarget) }

const testManifest = `id: com.example.fixture
version: 1.0.0
runtime:
  env:
    POWERX_PLUGIN_REGISTRATION_MODE: installed
    POWERX_PROXY: "1"
backend: {entry: backend/bin/plugin, health: /healthz}
frontend:
  admin:
    process:
      entry: node
      args: ["./web-admin/.output/server/index.mjs"]
      health: {http: /healthz}
`

func writeFixture(t *testing.T, file, value string) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(file), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(file, []byte(value), 0600); e != nil {
		t.Fatal(e)
	}
}

func fixture(t *testing.T) (*project, string) {
	t.Helper()
	base := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(base, "state"))
	root := filepath.Join(base, "plugin")
	for _, key := range []string{"POWERX_PLUGIN_ID", "POWERX_SECURITY_JWT_AUDIENCE", "NUXT_PUBLIC_PLUGIN_ID", "NUXT_PUBLIC_POWERX_PLUGIN_ID", "NUXT_APP_BASE_URL"} {
		t.Setenv(key, "")
	}
	writeFixture(t, filepath.Join(root, "plugin.yaml"), testManifest)
	p, err := resolve(root)
	if err != nil {
		t.Fatal(err)
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	profile := strings.NewReplacer(`host: ""`, "host: "+host, "review-required", "code-only", `readback: ""`, "readback: /version").Replace(starter)
	return p, profile
}

func loadFixture(t *testing.T) *project {
	t.Helper()
	p, profile := fixture(t)
	writeFixture(t, filepath.Join(p.root, profileFile), profile)
	if err := p.load(); err != nil {
		t.Fatal(err)
	}
	if err := privateDir(p.versions(backend), true); err != nil {
		t.Fatal(err)
	}
	return p
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil || err.Error() != code {
		t.Fatalf("%v != %s", err, code)
	}
}

func TestHomeInitDraftAndGuards(t *testing.T) {
	p, valid := fixture(t)
	req := request{target: legacyTarget, entry: p.root, action: "init"}
	r, err := execute(context.Background(), req)
	if err != nil || r.Message != "review" {
		t.Fatal(r, err)
	}
	if _, err = os.Lstat(p.state); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	data, e := os.ReadFile(filepath.Join(p.root, "plugin.yaml"))
	if e != nil || string(data) != testManifest {
		t.Fatal(e)
	}
	_, err = execute(context.Background(), req)
	wantCode(t, err, "RUNTIME_MIGRATION_REVIEW_REQUIRED")
	for _, bad := range [][3]string{
		{"code-only", "unknown", "RUNTIME_MIGRATION_REVIEW_REQUIRED"},
		{"host: ", "host: other-", "RUNTIME_HOST"},
		{"18092", "18091", "RUNTIME_CONFIG_INVALID"},
		{"18091", "80", "RUNTIME_CONFIG_INVALID"},
		{"readback: /version", "readback: /healthz/", "RUNTIME_CONFIG_INVALID"},
		{"readback: /version", "readback: //external/", "RUNTIME_CONFIG_INVALID"},
		{"/version", "/a/../b", "RUNTIME_CONFIG_INVALID"},
		{"/version", "/api?q=test", "RUNTIME_CONFIG_INVALID"},
		{"components:", "bad: true\ncomponents:", "RUNTIME_CONFIG_INVALID"},
		{"components:", "---\ncomponents:", "RUNTIME_CONFIG_INVALID"},
		{"  backend:", "  backend:\n    resources: [../private]", "RUNTIME_CONFIG_INVALID"},
	} {
		writeFixture(t, filepath.Join(p.root, profileFile), strings.Replace(valid, bad[0], bad[1], 1))
		cp := *p
		wantCode(t, cp.load(), bad[2])
	}
	writeFixture(t, filepath.Join(p.root, profileFile), valid)
	for _, bad := range []string{"../bin/plugin", "backend/bin/../config", "backend/bin/script.key", "/abs/bin"} {
		writeFixture(t, filepath.Join(p.root, "plugin.yaml"), strings.Replace(testManifest, "backend/bin/plugin", bad, 1))
		cp := *p
		wantCode(t, cp.load(), "RUNTIME_MANIFEST")
	}
	writeFixture(t, filepath.Join(p.root, "plugin.yaml"), testManifest)
	t.Setenv("POWERX_PLUGIN_ID", "com.example.another")
	_, err = resolve(p.root)
	wantCode(t, err, "RUNTIME_MANIFEST")
}

func TestHomeStateAndCleanup(t *testing.T) {
	p := loadFixture(t)
	l, e := p.lock(false, false)
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	_, e = p.lock(false, true)
	wantCode(t, e, "RUNTIME_BUSY")
	prepare := func(data string) *release {
		dir := t.TempDir()
		if e := os.Chmod(dir, 0700); e != nil {
			t.Fatal(e)
		}
		writeFixture(t, filepath.Join(dir, "bin"), data)
		id, _, e := treeDigest(dir)
		if e != nil {
			t.Fatal(e)
		}
		rel := &release{SHA: id, Source: id, Version: "1"}
		if e = os.Rename(dir, p.versionPath(backend, rel)); e != nil {
			t.Fatal(e)
		}
		return rel
	}
	current, prev, retired := prepare("new"), prepare("prev"), prepare("old")
	if err := p.link(backend, current); err != nil {
		t.Fatal(err)
	}
	if err := p.verify(backend, current, true); err != nil {
		t.Fatal(err)
	}
	wantCode(t, p.verify(backend, prev, true), "RUNTIME_CONFIG_DRIFT")
	s := &slot{Current: current, Previous: prev, Retired: current}
	st := &registration{Components: map[string]*slot{backend: s}}
	wantCode(t, p.cleanup(backend, st), "RUNTIME_STATE")
	s.Retired = retired
	marker := filepath.Join(p.state, backend, "keep-"+retired.SHA)
	writeFixture(t, marker, "")
	if err := p.cleanup(backend, st); err != nil {
		t.Fatal(err)
	}
	if err := p.verify(backend, retired, false); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	s.Retired = retired
	if err := p.cleanup(backend, st); err != nil {
		t.Fatal(err)
	}
	if _, e = os.Lstat(p.versionPath(backend, retired)); !errors.Is(e, os.ErrNotExist) {
		t.Fatal(e)
	}
	writeFixture(t, filepath.Join(p.versionPath(backend, current), "bin"), "changed")
	wantCode(t, p.verify(backend, current, true), "RUNTIME_INTEGRITY")
	if err := p.verify(backend, prev, false); err != nil {
		t.Fatal(err)
	}
}

func TestHomeFilesAndBuildBoundaries(t *testing.T) {
	p := loadFixture(t)
	for _, file := range []string{".env", "db.db", "private.pem", "logs/log.txt", "data/document", "etc/config.yaml", "bin/plugin", "backups/dump.sql", "uploads/file", "x.log.1"} {
		writeFixture(t, filepath.Join(p.root, backend, file), "secret")
	}
	writeFixture(t, filepath.Join(p.root, backend, "internal/runtime/probe.go"), "package runtime")
	writeFixture(t, filepath.Join(p.root, "plugin.d", "events.yaml"), "events: []")
	src := t.TempDir()
	if err := p.snapshot(backend, src); err != nil {
		t.Fatal(err)
	}
	read, err := os.ReadFile(filepath.Join(src, "plugin.yaml"))
	if err != nil || strings.Contains(string(read), "POWERX_PROXY") || !localFile(filepath.Join(src, backend, "internal/runtime/probe.go")) {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(src, backend))
	if err != nil || len(entries) != 2 {
		t.Fatal(entries, err)
	}
	if err = os.Symlink(t.TempDir(), filepath.Join(p.root, backend, "escape")); err != nil {
		t.Fatal(err)
	}
	wantCode(t, p.snapshot(backend, t.TempDir()), "RUNTIME_UNSAFE_FILE")
	if err = os.Remove(filepath.Join(p.root, backend, "escape")); err != nil {
		t.Fatal(err)
	}
	guards, err := p.guards()
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(p.root, backend, "migrations/0001.sql"), "-- migration")
	wantCode(t, p.validateSource(&registration{Guards: guards}), "RUNTIME_MIGRATION_REVIEW_REQUIRED")
	p.Reserve = 1 << 30
	unexpected := func(*release, string) error { t.Fatal("activate"); return nil }
	wantCode(t, p.build(context.Background(), backend, digest(nil), unexpected), "RUNTIME_SPACE")
	p.Reserve = 128
	wantCode(t, p.build(context.Background(), backend, digest(nil), unexpected), "RUNTIME_BUILD_CONFIG")
	p.Components[backend].Build = []string{"true"}
	wantCode(t, p.build(context.Background(), backend, digest(nil), unexpected), "RUNTIME_ARTIFACT")
	if matches, err := filepath.Glob(filepath.Join(p.state, ".stage-*")); err != nil || len(matches) != 0 {
		t.Fatal(matches, err)
	}
}

func TestHomeContainerIdentityAndPrivateSettings(t *testing.T) {
	p := loadFixture(t)
	c := p.Components[backend]
	c.EnvFile = true
	for _, line := range []string{"POWERX_PLUGIN_REGISTRATION_MODE=installed", "APP_ENV=prod", "POWERX_PROXY=1", "PORT=10000", "POWERX_PLUGIN_ID=com.other", "API_KEY", "A=1\nA=2"} {
		writeFixture(t, p.private(backend)+".env", line)
		_, err := p.privateInputs(backend)
		wantCode(t, err, "RUNTIME_PRIVATE")
	}
	writeFixture(t, p.private(backend)+".env", "POWERX_PROVIDER_MODE=delegated\n")
	if _, e := p.privateInputs(backend); e != nil {
		t.Fatal(e)
	}
	raw := fmt.Sprintf(`{"Id":"%s","Image":"test","Name":"/%s","Path":"%s/current/backend/bin/plugin",
 "Config":{"User":"%s","WorkingDir":"%s/current","Labels":{"io.powerx.home.token":"abc","io.powerx.home.component":"backend","io.powerx.home.plugin":"%s"}},
 "HostConfig":{"ReadonlyRootfs":true,"PortBindings":{"8080/tcp":[{"HostIP":"127.0.0.1","HostPort":"18091"}]}},
 "Mounts":[{"Type":"bind","Source":%q,"Destination":"%s","RW":false}]}`, digest(nil), p.name(backend), mountPoint, userID(), mountPoint, p.id, p.mount(backend), mountPoint)
	st := &registration{Token: "abc", Components: map[string]*slot{backend: {Container: digest(nil), Image: "test"}}}
	for _, pair := range [][2]string{{"", ""}, {"127.0.0.1", "0.0.0.0"}, {"18091", "18090"}, {"abc", "xyz"}, {digest(nil), digest([]byte("other"))}, {"\"RW\":false", "\"RW\":true"}, {p.mount(backend), "/tmp/other"}, {"test", "wrong"}} {
		var info containerInfo
		if err := json.Unmarshal([]byte(strings.Replace(raw, pair[0], pair[1], 1)), &info); err != nil {
			t.Fatal(err)
		}
		if p.owned(&info, backend, st) != (pair[0] == "") {
			t.Fatalf("%v", pair)
		}
	}
}

func TestHomeInitUsesDeclaredProcesses(t *testing.T) {
	p, _ := fixture(t)
	ctx := context.Background()
	_, e := execute(ctx, request{target: legacyTarget, entry: p.root, action: "status"})
	wantCode(t, e, "RUNTIME_NOT_REGISTERED")
	_, e = os.Stat(p.state)
	if !errors.Is(e, os.ErrNotExist) {
		t.Fatal(e)
	}
	writeFixture(t, filepath.Join(p.root, "plugin.yaml"), strings.Split(testManifest, "frontend:")[0])
	if _, e = execute(ctx, request{target: legacyTarget, entry: p.root, action: "init"}); e != nil {
		t.Fatal(e)
	}
	draft, e := os.ReadFile(filepath.Join(p.root, profileFile))
	if e != nil || strings.Contains(string(draft), "web-admin:") || !strings.Contains(string(draft), "backend:") {
		t.Fatal(string(draft), e)
	}
}
