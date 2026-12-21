package home

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/powerx-plugin/cli/internal/buildjob"
	"gopkg.in/yaml.v3"
)

// Exclude runtime state even when it is untracked. Symlinks are never followed.
// Keep source packages named e.g. internal/runtime or internal/logs usable.
func forbidden(path string) bool {
	parts := strings.Split(strings.ToLower(filepath.ToSlash(path)), "/")
	for i, s := range parts {
		switch s {
		case ".git", ".hg", ".svn", ".npmrc", ".netrc", ".ssh", ".aws", ".docker", ".gnupg", ".local", ".runtime", ".cache", ".nuxt", ".pnpm-store", "backups", "backup", "uploads", "credentials", "secrets", "credentials.json", "id_rsa", "id_ed25519", "config.yaml", "config.yml", "config.local.yaml", "config.local.yml", "config.json":
			return true
		case "data", "logs", "log", "storage", "tmp", "runtime", "var", "cache":
			if i == 0 || i == 1 && (parts[0] == backend || parts[0] == admin) {
				return true
			}
		}
		if strings.HasPrefix(s, ".env") || strings.Contains(s, ".log.") || strings.HasSuffix(s, ".env") || strings.ContainsAny(s, "\r\n") {
			return true
		}
		for _, suffix := range []string{".log", ".db", ".sqlite", ".sqlite3", ".sqlite-wal", ".sqlite-shm", ".sql.gz", ".dump", ".sql.bz2", ".backup", ".bak.gz", ".sqlite-journal", ".db-wal", ".db-shm", ".db-journal", ".bak", ".key", ".pem", ".pfx", ".p12", ".tar", ".tar.gz", ".tgz", ".zip"} {
			if strings.HasSuffix(s, suffix) {
				return true
			}
		}
	}
	return false
}

func ignoreSource(rel string) bool {
	for _, s := range strings.Split(rel, "/") {
		switch s {
		case ".gocache", ".gomodcache", ".npm", ".px-plugin", ".publisher-out", ".publisher-dependencies", "node_modules", ".output", "coverage", "dist", ".venv", ".turbo":
			return true
		}
	}
	return rel == "backend/bin" || forbidden(rel)
}

func skip(d fs.DirEntry) error {
	if d.IsDir() {
		return filepath.SkipDir
	}
	return nil
}

// Length-delimited paths, modes and sizes keep the digest unambiguous.
func hashFile(w io.Writer, root, path string, info fs.FileInfo) error {
	rel, e := filepath.Rel(root, path)
	if e != nil {
		return e
	}
	if !info.Mode().IsRegular() {
		return errors.New("HOME_UNSAFE_FILE")
	}
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	actual, e := f.Stat()
	if e != nil || !os.SameFile(info, actual) {
		return errors.New("HOME_UNSAFE_FILE")
	}
	fmt.Fprintf(w, "%d:%s:%o:%d:", len(rel), rel, info.Mode().Perm(), info.Size())
	size, e := io.Copy(w, f)
	if e != nil || size != info.Size() {
		return errors.New("HOME_UNSAFE_FILE")
	}
	return nil
}
func treeDigest(root string) (string, int64, error) {
	h := sha256.New()
	var size int64
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		if d.IsDir() {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "dir:%d:%s:%o:", len(rel), rel, info.Mode().Perm())
			return nil
		}
		size += info.Size()
		return hashFile(h, root, path, info)
	})
	return hex.EncodeToString(h.Sum(nil)), size, err
}

// This guard catches changed migration/seed inputs. The operator must also
// review startup code for automatic data changes before declaring code-only.
func (p *project) guards() (string, error) {
	h := sha256.New()
	b, e := os.ReadFile(filepath.Join(p.root, "plugin.yaml"))
	if e != nil {
		return "", e
	}
	var manifest map[string]yaml.Node
	if yaml.Unmarshal(b, &manifest) != nil {
		return "", errors.New("HOME_MANIFEST")
	}
	for _, key := range []string{"migrations", "data_lifecycle", "install"} {
		item, err := yaml.Marshal(manifest[key])
		if err != nil {
			return "", err
		}
		h.Write(item)
	}
	e = filepath.WalkDir(p.root, func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		rel, err := filepath.Rel(p.root, path)
		if err != nil {
			return err
		}
		if ignoreSource(rel) || rel == admin {
			return skip(d)
		}
		if d.IsDir() {
			return nil
		}
		sensitive := false
		for _, s := range strings.Split(strings.ToLower(rel), "/") {
			if strings.Contains(s, "migrat") || strings.HasPrefix(s, "seed") || strings.HasSuffix(s, ".sql") {
				sensitive = true
			}
		}
		if !sensitive {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return hashFile(h, p.root, path, info)
	})
	return hex.EncodeToString(h.Sum(nil)), e
}

func cloneFile(src, dst string, mode fs.FileMode, durable bool) error {
	return cloneReserved(src, dst, mode, durable, 512)
}
func cloneReserved(src, dst string, mode fs.FileMode, durable bool, reserve int) error {
	if !localFile(src) {
		return errors.New("HOME_UNSAFE_FILE")
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("HOME_UNSAFE_FILE")
	}
	remaining := info.Size()
	check := func() error {
		if buildjob.Space(filepath.Dir(dst), uint64(reserve)+(uint64(remaining)+(1<<20)-1)>>20) != nil {
			return errors.New("HOME_SPACE")
		}
		return nil
	}
	if err = check(); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	for remaining > 0 {
		var n int64
		n, err = io.CopyN(out, in, min(remaining, 4<<20))
		if err != nil {
			break
		}
		remaining -= n
		if remaining > 0 {
			if err = check(); err != nil {
				break
			}
		}
	}
	if err == nil && durable {
		err = out.Sync()
	}
	return errors.Join(err, out.Close())
}

// source selects a bounded snapshot. Runtime copying fails closed instead
// of publishing a partially filtered or stale artifact.
func copyPart(src, dst, part string, source bool, reserve int) error {
	base := filepath.Join(src, part)
	real, err := filepath.EvalSymlinks(base)
	if err != nil || real != base || !inside(src, base) {
		return errors.New("HOME_UNSAFE_FILE")
	}
	return filepath.WalkDir(base, func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if source && ignoreSource(rel) {
			return skip(d)
		}
		if forbidden(rel) {
			return errors.New("HOME_UNSAFE_FILE")
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("HOME_UNSAFE_FILE")
		}
		return cloneReserved(path, target, 0600|info.Mode().Perm()&0100, !source, reserve)
	})
}
