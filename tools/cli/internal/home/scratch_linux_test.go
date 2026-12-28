package home

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func requireAbsent(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(path, err)
		}
	}
}

func TestHomeBuildFreesSourceBeforeActivation(t *testing.T) {
	p := loadFixture(t)
	token := digest(nil)
	dir := p.buildDir(backend, token)
	writeFixture(t, filepath.Join(p.root, backend, "example"), "candidate")
	p.Components[backend].Build = []string{"install", "-D", "-m", "700", "example", "bin/plugin"}
	called := false
	err := p.build(context.Background(), backend, token, func(rel *release, artifact string) error {
		called = true
		requireAbsent(t, filepath.Join(dir, "source"), filepath.Join(dir, "tmp"))
		if !localFile(filepath.Join(artifact, "backend/bin/plugin")) || rel.SHA == "" {
			t.Fatal(rel)
		}
		return nil
	})
	if err != nil || !called {
		t.Fatal(err, called)
	}
	requireAbsent(t, dir)
}

func TestHomeBuildCleanupRequiresOwnership(t *testing.T) {
	p := loadFixture(t)
	token := digest(nil)
	dir := p.buildDir(backend, token)
	if dir == p.buildDir(admin, token) || dir == p.buildDir(backend, digest([]byte("other"))) {
		t.Fatal(dir)
	}
	other := t.TempDir()
	sentinel := filepath.Join(other, "keep")
	writeFixture(t, sentinel, "keep")
	if err := os.Symlink(other, dir); err != nil {
		t.Fatal(err)
	}
	wantCode(t, removeBuildDir(dir), "RUNTIME_STATE")
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := createBuildDir(dir); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(dir, "unknown")
	writeFixture(t, extra, "keep")
	wantCode(t, removeBuildDir(dir), "RUNTIME_STATE")
	if !localFile(extra) || !localFile(filepath.Join(dir, ".owner")) {
		t.Fatal(dir)
	}
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(dir, "artifact")
	if err := os.Symlink(other, artifact); err != nil {
		t.Fatal(err)
	}
	wantCode(t, removeBuildDir(dir), "RUNTIME_STATE")
	if err := os.Remove(artifact); err != nil {
		t.Fatal(err)
	}
	archived := dir + ".old"
	if err := os.Rename(dir, archived); err != nil {
		t.Fatal(err)
	}
	marker, err := os.ReadFile(filepath.Join(archived, ".owner"))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "source", "user-file")
	writeFixture(t, file, "keep")
	wantCode(t, removeBuildDir(dir), "RUNTIME_STATE")
	writeFixture(t, filepath.Join(dir, ".owner"), string(marker))
	wantCode(t, removeBuildDir(dir), "RUNTIME_STATE")
	for _, name := range []string{file, sentinel, filepath.Join(archived, ".owner")} {
		if !localFile(name) {
			t.Fatal(name)
		}
	}
}

func TestHomeBuildChildKeepsLease(t *testing.T) {
	p := loadFixture(t)
	dir := p.buildDir(backend, digest(nil))
	if err := createBuildDir(dir); err != nil {
		t.Fatal(err)
	}
	lease, err := lockBuildDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	childCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	child := exec.CommandContext(childCtx, "cat")
	child.ExtraFiles = []*os.File{lease}
	pipe, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if child.ProcessState == nil {
			pipe.Close()
			_ = child.Wait()
		}
	}()
	if err = lease.Close(); err != nil {
		t.Fatal(err)
	}
	wantCode(t, removeBuildDir(dir), "RUNTIME_BUSY")
	pipe.Close()
	if err = child.Wait(); err != nil {
		t.Fatal(err)
	}
	if err = removeBuildDir(dir); err != nil {
		t.Fatal(err)
	}
	requireAbsent(t, dir)
}
