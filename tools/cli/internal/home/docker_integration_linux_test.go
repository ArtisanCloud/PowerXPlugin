//go:build home_integration

package home

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var binary = flag.String("home.cli", "", "px-plugin")

func ephemeralPort(t *testing.T) int {
	t.Helper()
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestHomeDockerLifecycle(t *testing.T) {
	if !filepath.IsAbs(*binary) {
		t.Fatal("-home.cli")
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	root := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	token := make([]byte, 8)
	if _, err := rand.Read(token); err != nil {
		t.Fatal(err)
	}
	id := "com.example.px-home-" + hex.EncodeToString(token)
	root = filepath.Join(root, id)
	bp, wp := ephemeralPort(t), ephemeralPort(t)
	for wp == bp {
		wp = ephemeralPort(t)
	}
	write := func(rel, data string) {
		t.Helper()
		dest := filepath.Join(root, rel)
		if e := os.MkdirAll(filepath.Dir(dest), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(dest, []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write("plugin.yaml", fmt.Sprintf(`id: %s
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
`, id))
	write("backend/go.mod", "module example.com/test\n\ngo 1.24\n")
	write("backend/.env", "NOT_IN_OUTPUT=1")
	write("backend/logs/latest.log", "NOT_IN_OUTPUT")
	write("backend/internal/migrations/001.sql", "-- 1")
	goService := func(v string) {
		write("backend/cmd/plugin/main.go", fmt.Sprintf(`package main
import("fmt";"net/http";"os")
func main(){
 if os.Getenv("POWERX_PROXY")!=""||os.Getenv("POWERX_PLUGIN_REGISTRATION_MODE")!=""||os.Getenv("TEST_ENV")!="private"{os.Exit(2)}
 http.HandleFunc("/healthz",func(w http.ResponseWriter,_ *http.Request){w.WriteHeader(204)})
 http.HandleFunc("/version",func(w http.ResponseWriter,_ *http.Request){fmt.Fprint(w,%q)})
 panic(http.ListenAndServe(":"+os.Getenv("PORT"),nil))
}
`, v))
	}
	goService("ready-a")
	write("web-admin/build.mjs", `import {mkdirSync,copyFileSync,existsSync} from 'node:fs'
if (existsSync('.env')||existsSync('node_modules')||process.env.TEST_ENV) process.exit(1)
mkdirSync('.output/server',{recursive:true})
copyFileSync('service.mjs','.output/server/index.mjs')`)
	write("web-admin/.env", "TEST_ENV=private")
	nodeService := func(v string) {
		write("web-admin/service.mjs", fmt.Sprintf(`import http from 'node:http'
http.createServer((q,r)=>r.end(q.url==='/version'?%q:'ok')).listen(Number(process.env.PORT),'0.0.0.0')
`, v))
	}
	nodeService("ready-front1")
	run := func(code string, args ...string) result {
		t.Helper()
		cmd := exec.Command(*binary, append([]string{"home"}, args...)...)
		cmd.Dir = root
		var stderr strings.Builder
		cmd.Stderr = &stderr
		b, e := cmd.Output()
		if code == "" && e != nil || code != "" && (e == nil || !strings.Contains(stderr.String(), "["+code+"]")) {
			t.Fatalf("%v: expected %s got %v: %s %s", args, code, e, stderr.String(), b)
		}
		var out result
		if len(b) != 0 && json.Unmarshal(b, &out) != nil {
			t.Fatalf("%q", b)
		}
		t.Logf("cmd=%s home %s cwd=%s code=%s", *binary, strings.Join(args, " "), root, code)
		for name, r := range out.Components {
			t.Logf("component=%s status=%s cause=%s id=%s pid=%d port=%d started=%s current=%v restored=%t", name, r.Status, r.Cause, r.Container, r.PID, r.Port, r.StartedAt, r.Current, r.Recovered)
		}
		return out
	}
	if run("", "init").Message == "" {
		t.Fatal("draft")
	}
	run("RUNTIME_MIGRATION_REVIEW_REQUIRED", "init")
	profile := fmt.Sprintf(`version: 1
host: %s
startup: code-only
timeout_seconds: 5
components:
  backend: {image: "alpine:3.22", port: %d, container_port: 8080, readback: /version, expect: ready-, use_env_file: true}
  web-admin: {image: "node:22-alpine", port: %d, container_port: 3000, readback: /version, expect: ready-, build: [node,build.mjs]}
`, host, bp, wp)
	write(profileFile, profile)
	p, e := resolve(root)
	if e != nil {
		t.Fatal(e)
	}
	if e = p.load(); e != nil {
		t.Fatal(e)
	}
	if e = os.MkdirAll(filepath.Dir(p.private(backend)), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(p.private(backend)+".env", []byte("TEST_ENV=private\n"), 0600); e != nil {
		t.Fatal(e)
	}
	run("", "init")
	st, e := p.read()
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		// No prune, no Compose down, no cleanup by a shared name or wildcard.
		for _, name := range []string{backend, admin} {
			free, err := p.vacant(ctx, name)
			if err != nil {
				t.Error(err)
				continue
			}
			if !free {
				info, err := p.inspect(ctx, name, st)
				if err != nil {
					t.Error(err)
					continue
				}
				if _, err = docker(ctx, "container", "rm", "--force", info.ID); err != nil {
					t.Error(err)
					continue
				}
			}
			if free, e := p.vacant(ctx, name); e != nil || !free {
				t.Errorf("cleanup %s", name)
			}
			addr := fmt.Sprintf("127.0.0.1:%d", p.Components[name].Port)
			l, err := net.Listen("tcp4", addr)
			if err != nil {
				t.Error(err)
			} else {
				l.Close()
				t.Logf("released=%s", addr)
			}
		}
	})
	if s := run("", "status").Components[backend]; s.Status != "registered" || s.Container != "" {
		t.Fatal(s)
	}
	run("RUNTIME_NOT_STARTED", "update", admin)
	nodeService("unhealthy")
	run("RUNTIME_CREATE_REQUIRED", "start", admin)
	run("RUNTIME_START_FAILED", "start", admin, "--create")
	nodeService("ready-front1")
	first := run("", "start", "--create").Components
	if len(first) != 2 || !first[backend].Readback || !first[admin].Readback {
		t.Fatal(first)
	}
	if s := run("", "start").Components[backend]; s.StartedAt != first[backend].StartedAt || s.Restarted {
		t.Fatal(s)
	}
	run("RUNTIME_NO_ROLLBACK", "rollback", backend)
	if s := run("", "update", backend).Components[backend]; s.Status != "unchanged" || s.Restarted {
		t.Fatal(s)
	}
	goService("ready-b")
	b := run("", "update", backend).Components[backend]
	if !b.Restarted || !b.Readback || b.Previous.SHA != first[backend].Current.SHA || b.Container != first[backend].Container || !probe(ctx, bp, "/version", "ready-b") {
		t.Fatal(b)
	}
	if s := run("", "status", admin).Components[admin]; s.StartedAt != first[admin].StartedAt {
		t.Fatal(s)
	}
	nodeService("ready-front2")
	a := run("", "update", admin).Components[admin]
	if !a.Restarted || !probe(ctx, wp, "/version", "ready-front2") {
		t.Fatal(a)
	}
	if s := run("", "status", backend).Components[backend]; s.StartedAt != b.StartedAt {
		t.Fatal(s)
	}
	write("backend/cmd/plugin/main.go", "invalid")
	run("RUNTIME_BUILD", "update", backend)
	if s := run("", "status", backend).Components[backend]; s.StartedAt != b.StartedAt {
		t.Fatal(s)
	}
	goService("wrong")
	restored := run("RUNTIME_RESTORED", "update", backend).Components[backend]
	if !restored.Recovered || !restored.Readback || restored.Current.SHA != b.Current.SHA || restored.Cause != "RUNTIME_PROBE" || !probe(ctx, bp, "/version", "ready-b") {
		t.Fatal(restored)
	}
	run("", "rollback", backend)
	if !probe(ctx, bp, "/version", "ready-a") {
		t.Fatal("rollback")
	}
	run("", "rollback", admin)
	if !probe(ctx, wp, "/version", "ready-front1") {
		t.Fatal("rollback")
	}
	goService("ready-c")
	run("", "update", backend)
	if entries, err := os.ReadDir(p.versions(backend)); err != nil || len(entries) != 2 {
		t.Fatal(entries, err)
	}
	write("backend/internal/migrations/001.sql", "-- 2")
	run("RUNTIME_MIGRATION_REVIEW_REQUIRED", "update", backend)
	write("backend/internal/migrations/001.sql", "-- 1")
	// Simulate a process killed after the atomic symlink switch.
	state, e := p.read()
	if e != nil {
		t.Fatal(e)
	}
	slot := state.Components[backend]
	slot.Pending = slot.Previous
	if p.save(state) != nil || p.link(backend, slot.Pending) != nil {
		t.Fatal("journal")
	}
	run("RUNTIME_PENDING", "status", backend)
	run("RUNTIME_RESTORED", "start", backend)
	if !probe(ctx, bp, "/version", "ready-c") {
		t.Fatal("recovery")
	}
	final := run("", "status").Components
	for _, r := range final {
		if r.PID < 1 || !r.Readback || !r.Healthy || r.Pending != nil {
			t.Fatal(r)
		}
	}
	if matches, _ := filepath.Glob(filepath.Join(p.state, ".build-*")); len(matches) > 0 {
		t.Fatal(matches)
	}
	if _, err := os.Stat(filepath.Join(p.versionPath(backend, final[backend].Current), "backend/.env")); !os.IsNotExist(err) {
		t.Fatal("env")
	}
	if _, err := time.Parse(time.RFC3339Nano, final[backend].StartedAt); err != nil {
		t.Error(err)
	}
}
