package home

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Explicit runtime inputs take priority over test-path exclusions. Paths are
// rooted in the checkout; a generated binary is represented by its source.
func (p *project) migrationPaths(manifest map[string]yaml.Node) (map[string]bool, error) {
	paths := map[string]bool{}
	add := func(raw string, required bool) error {
		rel := filepath.Clean(raw)
		if !filepath.IsLocal(rel) || rel == "." || strings.ContainsAny(raw, "\\\x00\r\n") || strings.Contains("/"+raw+"/", "/../") {
			return errors.New("RUNTIME_CONFIG_INVALID")
		}
		if strings.HasPrefix(rel, "backend/bin/") {
			if required {
				return errors.New("RUNTIME_CONFIG_INVALID")
			}
			return nil
		}
		if ignoreSource(rel) || rel == admin || strings.HasPrefix(rel, admin+"/") {
			return errors.New("RUNTIME_CONFIG_INVALID")
		}
		path := filepath.Join(p.root, rel)
		real, err := filepath.EvalSymlinks(path)
		if !required && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || real != path {
			return errors.New("RUNTIME_VALIDATION_FAILED")
		}
		paths[rel] = true
		return nil
	}
	for _, source := range p.MigrationSources {
		if err := add(source, true); err != nil {
			return nil, err
		}
	}
	// Include executable files referenced by lifecycle hooks, even outside
	// conventionally named migration directories. Never execute the hooks.
	for _, key := range []string{"migrations", "data_lifecycle", "install"} {
		node := manifest[key]
		if node.Kind == 0 || key != "migrations" && node.Kind != yaml.MappingNode {
			continue
		}
		if err := migrationCommand(node, add); err != nil {
			return nil, err
		}
	}
	return paths, nil
}

func migrationCommand(m yaml.Node, add func(string, bool) error) error {
	var spec struct {
		Entry   string
		Workdir string
		Args    []string
		Path    string
		Dir     string
		Files   []string
	}
	if m.Decode(&spec) != nil {
		return errors.New("RUNTIME_VALIDATION_FAILED")
	}
	if spec.Workdir != "" && !filepath.IsLocal(spec.Workdir) {
		return errors.New("RUNTIME_VALIDATION_FAILED")
	}
	for _, raw := range append([]string{spec.Entry, spec.Path, spec.Dir}, spec.Files...) {
		if raw == "" {
			continue
		}
		if err := add(raw, false); err != nil {
			return err
		}
		if spec.Workdir != "" && !strings.HasPrefix(filepath.Clean(raw), "backend/bin/") && !strings.HasPrefix(filepath.Clean(raw), filepath.Clean(spec.Workdir)+"/") {
			if err := add(filepath.Join(spec.Workdir, raw), false); err != nil {
				return err
			}
		}
	}
	for _, arg := range spec.Args {
		if _, value, ok := strings.Cut(arg, "="); ok {
			arg = value
		}
		if !strings.HasSuffix(strings.ToLower(arg), ".sql") {
			continue
		}
		if !filepath.IsLocal(arg) {
			return errors.New("RUNTIME_VALIDATION_FAILED")
		}
		if err := add(filepath.Join(spec.Workdir, arg), false); err != nil {
			return err
		}
	}
	return nil
}

func testDirectory(parts []string) bool {
	for _, part := range parts {
		switch part {
		case "test", "tests", "testdata", "__tests__", "fixtures", "fixture", "spec", "specs":
			return true
		}
	}
	return false
}

func testInput(rel string) bool {
	parts := strings.Split(strings.ToLower(filepath.ToSlash(rel)), "/")
	file := parts[len(parts)-1]
	return testDirectory(parts[:len(parts)-1]) || strings.HasSuffix(file, "_test.go") || strings.HasSuffix(file, "_test.py") || strings.HasPrefix(file, "test_") || strings.HasSuffix(file, ".test.sql") || strings.HasSuffix(file, "_test.sql")
}

func migrationInput(rel string, paths map[string]bool) bool {
	for root := range paths {
		if rel == root || strings.HasPrefix(rel, root+"/") {
			return true
		}
	}
	rel = strings.ToLower(filepath.ToSlash(rel))
	parts := strings.Split(rel, "/")
	file := parts[len(parts)-1]
	// A runner may glob every SQL file in a migration directory. A name
	// like test_seed.sql alone is not evidence that the file is a fixture.
	if testDirectory(parts[:len(parts)-1]) || !strings.HasSuffix(file, ".sql") && testInput(rel) || parts[0] == "docs" || parts[0] == ".codex" || parts[0] == ".specify" {
		return false
	}
	// Go cmd/database, EF Core migrations, Alembic, SQL runners and seed packages.
	if strings.HasPrefix(rel, "backend/cmd/database/") || strings.HasPrefix(rel, "backend/go-gin/cmd/database/") {
		return true
	}
	for _, part := range parts {
		switch part {
		case "migration", "migrations", "migrate", "seed", "seeds", "seeders", "alembic", "changelog", "initdb", "docker-entrypoint-initdb.d":
			return true
		}
	}
	if testInput(rel) {
		return false
	}
	stem := strings.TrimSuffix(file, filepath.Ext(file))
	if stem == "migrate" || stem == "migration" || stem == "seed" || stem == "seeder" || strings.HasPrefix(stem, "migrate_") || strings.HasPrefix(stem, "migration_") || strings.HasPrefix(stem, "seed_") || strings.HasSuffix(stem, "_migration") || strings.HasSuffix(file, ".up.sql") || strings.HasSuffix(file, ".down.sql") {
		return true
	}
	if strings.HasSuffix(file, ".sql") {
		for _, part := range parts {
			if part == "db" || part == "database" || part == "schema" || part == "init" {
				return true
			}
		}
		return file == "schema.sql" || file == "init.sql"
	}
	return false
}

// The old aggregate cannot tell a changed test fixture from a real migration.
// Only an exact old digest can authorize conversion of an existing registration.
func legacyInput(rel string) bool {
	for _, part := range strings.Split(strings.ToLower(rel), "/") {
		if strings.Contains(part, "migrat") || strings.HasPrefix(part, "seed") || strings.HasSuffix(part, ".sql") {
			return true
		}
	}
	return false
}

type guardMode int

const (
	runtimeInputs guardMode = iota
	legacyInputs
	legacyWithoutTestSQL
)

func (p *project) guards() (string, error) { return p.guardDigest(runtimeInputs) }
func (p *project) guardDigest(mode guardMode) (string, error) {
	return p.scanGuard(mode, nil)
}

// Collect review paths in the same traversal that computes the existing v2 guard.
func (p *project) scanGuard(mode guardMode, review *migrationReview) (string, error) {
	h := sha256.New()
	file := filepath.Join(p.root, "plugin.yaml")
	if !localFile(file) {
		return "", errors.New("RUNTIME_VALIDATION_FAILED")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	var manifest map[string]yaml.Node
	if yaml.Unmarshal(b, &manifest) != nil {
		return "", errors.New("RUNTIME_MANIFEST")
	}
	for _, key := range []string{"migrations", "data_lifecycle", "install"} {
		item, err := yaml.Marshal(manifest[key])
		if err != nil {
			return "", err
		}
		h.Write(item)
		if review != nil && manifest[key].Kind != 0 {
			review.Sections = append(review.Sections, key)
		}
	}
	paths, err := p.migrationPaths(manifest)
	if err != nil {
		return "", err
	}
	err = filepath.WalkDir(p.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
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
		if mode == legacyWithoutTestSQL && strings.HasSuffix(strings.ToLower(rel), ".sql") && testInput(rel) && !migrationInput(rel, paths) {
			return nil
		}
		if mode != runtimeInputs && !legacyInput(rel) || mode == runtimeInputs && !migrationInput(rel, paths) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if review != nil {
			review.Files = append(review.Files, filepath.ToSlash(rel))
		}
		return hashFile(h, p.root, path, info)
	})
	return hex.EncodeToString(h.Sum(nil)), err
}

func (p *project) validateSource(st *registration) error {
	guard, err := p.guards()
	if err != nil {
		return errors.New("RUNTIME_VALIDATION_FAILED")
	}
	if guard != st.Guards {
		if st.GuardVersion != 0 || st.Target != legacyTarget {
			return errors.New("RUNTIME_MIGRATION_REVIEW_REQUIRED")
		}
		old, err := p.guardDigest(legacyInputs)
		if err != nil {
			return errors.New("RUNTIME_VALIDATION_FAILED")
		}
		if old != st.Guards {
			// A test script may have been added since registration. Prove it by
			// reproducing the pinned digest, retaining all other legacy inputs.
			old, err = p.guardDigest(legacyWithoutTestSQL)
			if err != nil {
				return errors.New("RUNTIME_VALIDATION_FAILED")
			}
			if old != st.Guards {
				return errors.New("RUNTIME_MIGRATION_REVIEW_REQUIRED")
			}
		}
	}
	// Read-only commands never persist. An authorized registration write pins v2.
	st.GuardVersion, st.Guards = 2, guard
	return nil
}
