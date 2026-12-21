//go:build linux || darwin

package buildjob

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRefuseUnownedOrRedirectedDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	j := Job{Project: "fixture", Purpose: "test", ID: "fixture", Path: filepath.Join(root, "job.fixture")}
	if err := j.Create(1); err != nil {
		t.Fatal(err)
	}
	if err := j.RecordSource("fixture"); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(j.Path, "other")
	if err := os.WriteFile(extra, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(j.Remove(), ErrUnsafe) {
		t.Fatal("unexpected_content")
	}
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	original := j.Path + ".other"
	if err := os.Rename(j.Path, original); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(original, j.Path); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(j.Remove(), ErrUnsafe) {
		t.Fatal("redirected")
	}
	if err := os.Remove(j.Path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(j.Path, 0700); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(original, marker))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(j.Path, marker), data, 0600); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(j.Remove(), ErrUnsafe) {
		t.Fatal("foreign_receipt")
	}
}
