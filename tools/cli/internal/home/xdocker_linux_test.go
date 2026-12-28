package home

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/powerx-plugin/cli/internal/buildjob"
)

type observationFixture struct {
	*project
	home string
	reg  *registration
	old  *release
}

func observeFixture(t *testing.T) *observationFixture {
	t.Helper()
	if os.Getenv("XDOCKER_JOB_ID") == "" {
		t.Skip("XDOCKER_JOB_ID")
	}
	p, profile := fixture(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local/state"))
	t.Setenv("PX_PLUGIN_XDOCKER_BACKEND_CLIENT", "")
	t.Setenv("PX_PLUGIN_XDOCKER_WEB_ADMIN_CLIENT", "")
	writeFixture(t, filepath.Join(home, "fixture-only"), "")
	p.state = filepath.Join(home, ".local/state/px-plugin/home", p.id)
	writeFixture(t, filepath.Join(p.root, profileFile), strings.Split(profile, "  web-admin:")[0])
	if err := p.load(); err != nil {
		t.Fatal(err)
	}
	if err := privateDir(p.versions(backend), true); err != nil {
		t.Fatal(err)
	}
	if err := privateDir(p.state, false); err != nil {
		t.Fatal(err)
	}
	if o, err := p.observer(backend); err != nil || o != nil {
		t.Fatal("implicit_grant", err)
	}
	writeFixture(t, filepath.Join(home, ".config/xdocker/artifact-"+p.id+"-home-backend.json"), "{}")
	if o, err := p.observer(admin); err != nil || o != nil {
		t.Fatal("other_component", err)
	}
	makeRelease := func(value string) *release {
		dir := filepath.Join(home, "stage-"+value)
		writeFixture(t, filepath.Join(dir, "binary"), value)
		sha, _, err := treeDigest(dir)
		if err != nil {
			t.Fatal(err)
		}
		rel := &release{SHA: sha, Source: digest([]byte(value)), Version: "1"}
		if err = os.Rename(dir, p.versionPath(backend, rel)); err != nil {
			t.Fatal(err)
		}
		j := buildjob.Job{Project: p.id, Purpose: "home-backend", ID: sha, Path: filepath.Join(home, "job."+sha)}
		if err = os.Chmod(home, 0700); err != nil {
			t.Fatal(err)
		}
		if err = j.Create(1); err != nil {
			t.Fatal(err)
		}
		if err = j.RecordSource(rel.Source); err != nil {
			t.Fatal(err)
		}
		if _, err = j.Environment(nil); err != nil {
			t.Fatal(err)
		}
		tr, err := j.Trace(p.state, "")
		if err != nil || tr.Resource == "" || tr.Cache == "" {
			t.Fatal(err)
		}
		if err = j.Remove(); err != nil {
			t.Fatal(err)
		}
		tr.Artifact = sha
		if err = tr.Finish("succeeded", nil); err != nil {
			t.Fatal(err)
		}
		return rel
	}
	s := &slot{Current: makeRelease("now"), Previous: makeRelease("prev"), Private: digest(nil), Container: digest([]byte("container")), Image: "sha256:" + digest(nil)}
	old := makeRelease("old")
	if err := p.link(backend, s.Current); err != nil {
		t.Fatal(err)
	}
	reg := &registration{Schema: 1, Plugin: p.id, Root: p.root, Host: p.Host, Token: digest(nil), Guards: digest(nil), Config: p.configSHA, Components: map[string]*slot{backend: s}}
	if err := p.save(reg); err != nil {
		t.Fatal(err)
	}
	return &observationFixture{p, home, reg, old}
}
func (f *observationFixture) mode(t *testing.T, mode string) {
	writeFixture(t, filepath.Join(f.home, "fixture-only"), mode)
}
func (f *observationFixture) requests(t *testing.T, kind string) []mutation {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.home, "requests"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var requests []mutation
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var r mutation
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatal(err)
		}
		if r.Action == kind {
			requests = append(requests, r)
		}
	}
	return requests
}

func TestObserverAfterUnlockRetryAndRemoval(t *testing.T) {
	f := observeFixture(t)
	ctx := context.Background()
	lock, err := f.lock(false, false)
	if err != nil {
		t.Fatal(err)
	}
	s := f.reg.Components[backend]
	s.Retired = f.old
	if err = f.cleanup(backend, f.reg); err != nil {
		t.Fatal(err)
	}
	requireAbsent(t, f.versionPath(backend, f.old))
	if err = f.requestSync(backend); err != nil {
		t.Fatal(err)
	}
	t.Run("switch_lock", func(t *testing.T) {
		t.Setenv("XDOCKER_JOB_ID", "")
		if err := f.flushReports(ctx, backend); !errors.Is(err, errReport) {
			t.Fatal("switch_lock", err)
		}
	})
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.syncNow(ctx, backend); !errors.Is(err, errReport) {
		t.Fatal("scheduled_sync", err)
	}
	if len(f.requests(t, "sync")) != 0 {
		t.Fatal("early_sync")
	}
	// Simulate the outer call after scheduling. No command reaches a real node.
	t.Setenv("XDOCKER_JOB_ID", "")
	f.mode(t, "lost-sync")
	if err = f.flushReports(ctx, backend); !errors.Is(err, errReport) {
		t.Fatal(err)
	}
	if len(f.requests(t, "removed")) != 0 {
		t.Fatal("early_removal")
	}
	f.mode(t, "lost-removed")
	if err = f.flushReports(ctx, backend); !errors.Is(err, errReport) {
		t.Fatal(err)
	}
	calls := f.requests(t, "sync")
	if len(calls) != 2 || calls[0] != calls[1] {
		t.Fatal(calls)
	}
	f.mode(t, "")
	if err = f.flushReports(ctx, backend); err != nil {
		t.Fatal(err)
	}
	removed := f.requests(t, "removed")
	if len(removed) != 2 || removed[0] != removed[1] || removed[0].Release != f.old.SHA || removed[0].Resource != f.old.SHA[:32] {
		t.Fatal(removed)
	}
	if err = f.flushReports(ctx, backend); err != nil || len(f.requests(t, "removed")) != 2 {
		t.Fatal("duplicate", err)
	}
	if err = f.verify(backend, s.Current, true); err != nil {
		t.Fatal(err)
	}
	if err = f.verify(backend, s.Previous, false); err != nil {
		t.Fatal(err)
	}
}
func TestObserverRefusesMismatchAndRechecksGeneration(t *testing.T) {
	f := observeFixture(t)
	ctx := context.Background()
	t.Setenv("XDOCKER_JOB_ID", "")
	for _, mode := range []string{"wrong-root", "missing", "ambiguous"} {
		f.mode(t, mode)
		if err := f.syncNow(ctx, backend); !errors.Is(err, errReport) {
			t.Fatal(mode, err)
		}
	}
	reviews := filepath.Join(f.state, backend, "xdocker", "review-*.json")
	if files, err := filepath.Glob(reviews); err != nil || len(files) != 2 {
		t.Fatal("missing_review", err)
	}
	f.mode(t, "conflict")
	res, err := execute(ctx, request{target: legacyTarget, entry: f.root, action: "sync", component: backend})
	if err != nil || res.Message != "report_sent" {
		t.Fatal(err)
	}
	if files, err := filepath.Glob(reviews); err != nil || len(files) != 0 {
		t.Fatal("resolved_review", err)
	}
	calls := f.requests(t, "sync")
	if len(calls) != 4 || calls[2].Generation != 7 || calls[3].Generation != 8 || calls[2].Request == calls[3].Request {
		t.Fatal(calls)
	}
	if len(f.requests(t, "removed")) != 0 {
		t.Fatal("unexpected_removal")
	}
}
func TestObserverNeverReportsMissingOrProtected(t *testing.T) {
	f := observeFixture(t)
	s := f.reg.Components[backend]
	s.Retired = f.old
	writeFixture(t, filepath.Join(f.state, backend, "keep-"+f.old.SHA), "")
	if err := f.cleanup(backend, f.reg); err != nil {
		t.Fatal(err)
	}
	if err := f.verify(backend, f.old, false); err != nil {
		t.Fatal(err)
	}
	s.Retired = &release{SHA: digest(nil), Source: digest(nil), Version: "1"}
	if err := f.cleanup(backend, f.reg); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDOCKER_JOB_ID", "")
	if err := f.syncNow(context.Background(), backend); err != nil {
		t.Fatal(err)
	}
	if len(f.requests(t, "removed")) != 0 {
		t.Fatal("unexpected_removal")
	}
}

func TestObserverKeepsUnverifiedHistory(t *testing.T) {
	f := observeFixture(t)
	t.Setenv("XDOCKER_JOB_ID", "")
	ctx := context.Background()
	f.mode(t, "missing")
	if err := f.syncNow(ctx, backend); !errors.Is(err, errReport) {
		t.Fatal(err)
	}
	s := f.reg.Components[backend]
	previous := s.Previous
	s.Previous = f.old
	if err := f.save(f.reg); err != nil {
		t.Fatal(err)
	}
	f.mode(t, "")
	if err := f.syncNow(ctx, backend); err != nil {
		t.Fatal(err)
	}
	review := filepath.Join(f.state, backend, "xdocker", "review-"+previous.SHA+"-"+previous.Source+".json")
	var e event
	if err := readEvidence(review, &e); err != nil || e.Action != "review" || e.Release != previous.SHA || e.Source != previous.Source {
		t.Fatal("history", err)
	}
	if len(f.requests(t, "removed")) != 0 {
		t.Fatal("unproved_removal")
	}
}
