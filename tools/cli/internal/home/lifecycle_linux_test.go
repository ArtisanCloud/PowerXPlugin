package home

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Exercise the journal, filesystem, build and safety checks without starting
// a daemon, opening a port or depending on the workstation's Docker settings.
func TestHomeSwitchTransaction(t *testing.T) {
	for _, target := range []string{legacyTarget, "office", "lab.3"} {
		t.Run(target, func(t *testing.T) { switchTransaction(t, target) })
	}
}
func switchTransaction(t *testing.T, target string) {
	base, profile := fixture(t)
	p, resolveErr := resolveTarget(base.root, target)
	if resolveErr != nil {
		t.Fatal(resolveErr)
	}
	profile = strings.Split(profile, "  web-admin:")[0] + "    build: [install, -D, -m, '700', example, bin/plugin]\n"
	writeFixture(t, filepath.Join(p.root, p.profileFile()), profile)
	source := func(value string) { writeFixture(t, filepath.Join(p.root, "backend", "example"), value) }
	source("a")
	id, image := digest([]byte("test-container")), "sha256:"+digest(nil)
	var info containerInfo
	var restarts, created, removed int
	var live string
	interrupted := false
	fake := func(ctx context.Context, args ...string) (string, error) {
		t.Helper()
		switch args[0] + " " + args[1] {
		case "info --format":
			return os.Hostname()
		case "image inspect":
			return image, nil
		case "container ls":
			return strings.TrimPrefix(info.Name, "/"), nil
		case "container create":
			created++
			if info.ID != "" || !strings.Contains(strings.Join(args, " "), "--pull=never") || !strings.Contains(strings.Join(args, " "), "127.0.0.1:18091:8080") {
				t.Fatal(args)
			}
			info.ID, info.Image, info.Name = id, image, "/"+p.name(backend)
			info.Config.User, info.Config.WorkingDir = userID(), mountPoint+"/current"
			info.Config.Labels = map[string]string{}
			for i, arg := range args {
				if arg == "--label" {
					k, v, _ := strings.Cut(args[i+1], "=")
					info.Config.Labels[k] = v
				}
			}
			info.HostConfig.ReadonlyRootfs = true
			info.HostConfig.PortBindings = map[string][]struct{ HostIP, HostPort string }{"8080/tcp": {{"127.0.0.1", "18091"}}}
			info.Path = mountPoint + "/current/backend/bin/plugin"
			info.Mounts = append(info.Mounts, struct {
				Source, Destination, Type string
				RW                        bool
			}{p.mount(backend), mountPoint, "bind", false})
			return id, nil
		case "container start", "container restart":
			if args[len(args)-1] != id {
				t.Fatal(args)
			}
			if args[1] == "restart" {
				restarts++
			}
			data, err := os.ReadFile(filepath.Join(p.mount(backend), "current/backend/bin/plugin"))
			if err != nil {
				t.Fatal(err)
			}
			live = string(data)
			info.State.Running = live != "bad"
			info.State.PID = 100 + restarts
			info.State.StartedAt = fmt.Sprint(info.State.PID)
			return id, nil
		case "container inspect":
			if interrupted {
				info.State.Running = false
			}
			data, e := json.Marshal(info)
			return string(data), e
		case "container rm":
			if args[len(args)-1] != id {
				t.Fatal(args)
			}
			info = containerInfo{}
			removed++
			return id, nil
		}
		t.Fatal(args)
		return "", nil
	}
	run := func(code string, args ...string) *report {
		t.Helper()
		req, e := parse(args)
		if e != nil {
			t.Fatal(e)
		}
		real, e := resolveTarget(p.root, target)
		if e != nil {
			t.Fatal(e)
		}
		real.docker = fake
		real.probe = func(ctx context.Context, port int, path, expected string) bool {
			if port != 18091 || path != "/version" && path != "/healthz" {
				t.Fatal(port, path)
			}
			return true
		}
		res, e := real.apply(context.Background(), req, result{Action: req.action})
		if code != "" {
			wantCode(t, e, code)
		} else if e != nil {
			t.Fatal(args, e)
		}
		return res.Components[backend]
	}
	run("RUNTIME_NOT_REGISTERED", "status")
	run("", "init")
	run("", "init")
	run("RUNTIME_CREATE_REQUIRED", "start")
	if created != 0 {
		t.Fatal(created)
	}
	// A command killed before the switch has no Pending release. Reads and
	// registration must leave its staging directory alone. Only a subsequent
	// operation on the same component may reclaim it.
	if e := p.load(); e != nil {
		t.Fatal(e)
	}
	registered, err := p.read()
	if err != nil {
		t.Fatal(err)
	}
	work := p.buildDir(backend, registered.Token)
	legacy := filepath.Join(p.state, ".build-backend-123", "unowned")
	writeFixture(t, legacy, "keep")
	if err = createBuildDir(work); err != nil {
		t.Fatal(err)
	}
	partial := filepath.Join(work, "source", "partial")
	writeFixture(t, partial, "unpublished")
	run("", "status")
	run("", "init")
	if !localFile(partial) {
		t.Fatal(partial)
	}
	source("bad")
	run("RUNTIME_START_FAILED", "start", "--create")
	requireAbsent(t, work)
	if !localFile(legacy) {
		t.Fatal(legacy)
	}
	if removed != 1 || info.ID != "" {
		t.Fatal(removed)
	}
	source("a")
	first := run("", "start", "--create")
	if first.Current == nil || !first.Readback || !first.Healthy || first.Pending != nil || live != "a" {
		t.Fatal(first)
	}
	run("", "start")
	run("", "start", "--create")
	run("", "update", "backend")
	if created != 2 || restarts != 0 {
		t.Fatal(created, restarts)
	}
	source("b")
	second := run("", "update", "backend")
	if live != "b" || second.Previous.SHA != first.Current.SHA || restarts != 1 {
		t.Fatal(second)
	}
	writeFixture(t, filepath.Join(p.root, "deploy/candidate.yaml"), profile+"# reviewed\n")
	run("", "configure", "--apply", "--file", "deploy/candidate.yaml")
	status := run("", "status")
	if status.Current.SHA != second.Current.SHA || status.Previous.SHA != first.Current.SHA || status.Container != id || restarts != 1 || created != 2 {
		t.Fatal(status)
	}
	if e := p.load(); e != nil {
		t.Fatal(e)
	}
	// Review an actual migration with a live mock container and rollback slot.
	p.docker = fake
	writeFixture(t, filepath.Join(p.root, "backend/migrations/001.sql"), "v1")
	run("RUNTIME_MIGRATION_REVIEW_REQUIRED", "status")
	beforeReview, err := p.read()
	if err != nil {
		t.Fatal(err)
	}
	review := reviewRun(t, p, "", "--check")
	info.Config.Labels[p.labelPrefix()+"token"] = "other"
	reviewRun(t, p, "RUNTIME_OWNERSHIP", "--apply", "--confirm", review.Review)
	info.Config.Labels[p.labelPrefix()+"token"] = beforeReview.Token
	reviewRun(t, p, "", "--apply", "--confirm", review.Review)
	afterReview, err := p.read()
	beforeReview.Guards = review.Next
	if err != nil || !reflect.DeepEqual(beforeReview, afterReview) || live != "b" ||
		restarts != 1 || created != 2 || removed != 1 || info.ID != id {
		t.Fatal(err, created, removed, restarts)
	}
	run("", "status")
	source("bad")
	fail := run("RUNTIME_RESTORED", "update", "backend")
	if live != "b" || fail.Cause != "RUNTIME_STOPPED" || !fail.Recovered || fail.Pending != nil || restarts != 2 {
		t.Fatal(fail, restarts)
	}
	run("", "rollback")
	if live != "a" {
		t.Fatal(live)
	}
	source("c")
	run("", "update", "backend")
	if live != "c" {
		t.Fatal(live)
	}
	if entries, e := os.ReadDir(p.versions(backend)); e != nil || len(entries) != 2 {
		t.Fatal(entries, e)
	}
	state, e := p.read()
	if e != nil {
		t.Fatal(e)
	}
	s := state.Components[backend]
	s.Pending = s.Previous
	if p.save(state) != nil || p.link(backend, s.Pending) != nil {
		t.Fatal("journal")
	}
	if err = createBuildDir(work); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(work, "tmp", "abandoned"), "unused")
	before := restarts
	run("RUNTIME_PENDING", "status")
	if !localFile(filepath.Join(work, "tmp", "abandoned")) {
		t.Fatal(work)
	}
	if restarts != before {
		t.Fatal(restarts)
	}
	run("RUNTIME_RESTORED", "start")
	requireAbsent(t, work)
	if !localFile(legacy) {
		t.Fatal(legacy)
	}
	if restarts != before+1 || live != "c" {
		t.Fatal(live)
	}
	before = restarts
	source("d")
	interrupted = true
	run("RUNTIME_STOPPED", "update", "backend")
	interrupted = false
	info.State.Running = true
	info.Config.Labels[p.labelPrefix()+"token"] = "other"
	run("RUNTIME_OWNERSHIP", "start", "--create")
	if restarts != before || created != 2 || removed != 1 {
		t.Fatal(restarts, created, removed)
	}
	writeFixture(t, filepath.Join(p.root, p.profileFile()), profile+"# changed\n")
	run("RUNTIME_CONFIG_DRIFT", "update", "backend")
}
