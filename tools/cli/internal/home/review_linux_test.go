package home

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func reviewFixture(t *testing.T) *project {
	t.Helper()
	p, profile := fixture(t)
	writeFixture(t, filepath.Join(p.root, p.profileFile()), profile)
	p.docker = func(_ context.Context, args ...string) (string, error) {
		switch args[0] + " " + args[1] {
		case "info --format":
			return os.Hostname()
		case "container ls":
			return "", nil
		case "image inspect":
			return "sha256:" + digest(nil), nil
		default:
			t.Fatal(args)
			return "", nil
		}
	}
	if _, err := p.apply(context.Background(), request{action: "init"}, result{}); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(p.root, "backend/migrations/001.sql"), "v1")
	return p
}

func reviewRun(t *testing.T, p *project, code string, args ...string) *migrationReview {
	t.Helper()
	req, err := parse(append([]string{"migration"}, args...))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := p.registrationBytes()
	res, err := p.apply(context.Background(), req, result{Action: req.action, Target: p.target})
	if code != "" {
		wantCode(t, err, code)
	} else if err != nil || res.Migration == nil || res.Message == "" {
		t.Fatal(err, res)
	}
	if code != "" || req.mode == "--check" {
		after, _ := p.registrationBytes()
		if !bytes.Equal(after, raw) {
			t.Fatal("registration.json")
		}
	}
	return res.Migration
}

func TestMigrationReviewAndConfirmation(t *testing.T) {
	p := reviewFixture(t)
	st, err := p.read()
	if err != nil {
		t.Fatal(err)
	}
	check := reviewRun(t, p, "", "--check")
	if !check.Changed || check.Current != st.Guards || !hashID.MatchString(check.Review) || !reflect.DeepEqual(check.Files, []string{"backend/migrations/001.sql"}) {
		t.Fatal(check)
	}
	raw, _ := json.Marshal(check)
	if bytes.Contains(raw, []byte(st.Token)) || bytes.Contains(raw, []byte(p.root)) {
		t.Fatal("REVIEW_PRIVATE_INPUT")
	}
	reviewRun(t, p, "RUNTIME_MIGRATION_REVIEW_STALE", "--apply", "--confirm", check.Next)
	writeFixture(t, filepath.Join(p.root, "plugin.yaml"), testManifest+"migrations: {entry: backend/bin/migrate}\n")
	reviewRun(t, p, "RUNTIME_MIGRATION_REVIEW_STALE", "--apply", "--confirm", check.Review)
	check = reviewRun(t, p, "", "--check")
	if !reflect.DeepEqual(check.Sections, []string{"migrations"}) {
		t.Fatal(check)
	}
	writeFixture(t, filepath.Join(p.root, "backend/migrations/001.sql"), "v2")
	reviewRun(t, p, "RUNTIME_MIGRATION_REVIEW_STALE", "--apply", "--confirm", check.Review)
	check = reviewRun(t, p, "", "--check")
	st.Token = digest([]byte("other-instance"))
	if err = p.save(st); err != nil {
		t.Fatal(err)
	}
	reviewRun(t, p, "RUNTIME_MIGRATION_REVIEW_STALE", "--apply", "--confirm", check.Review)
	check = reviewRun(t, p, "", "--check")
	reviewRun(t, p, "", "--apply", "--confirm", check.Review)
	st.Guards = check.Next
	got, err := p.read()
	if err != nil || !reflect.DeepEqual(st, got) || p.validateSource(got) != nil {
		t.Fatal(err)
	}
	reviewRun(t, p, "RUNTIME_MIGRATION_REVIEW_STALE", "--apply", "--confirm", check.Review)
	if noop := reviewRun(t, p, "", "--check"); noop.Changed || noop.Review != "" {
		t.Fatal(noop)
	}
	if err = os.Remove(filepath.Join(p.root, "backend/migrations/001.sql")); err != nil {
		t.Fatal(err)
	}
	wantCode(t, p.validateSource(got), "RUNTIME_MIGRATION_REVIEW_REQUIRED")
}

func TestMigrationReviewLegacyFields(t *testing.T) {
	p := reviewFixture(t)
	data, err := p.registrationBytes()
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	delete(fields, "guard_version")
	delete(fields, "target")
	fields["extra"] = json.RawMessage(`{"value":42}`)
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(p.state, "registration.json"), string(raw))
	check := reviewRun(t, p, "", "--check")
	reviewRun(t, p, "", "--apply", "--confirm", check.Review)
	raw, err = p.registrationBytes()
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err = json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	fields["guard_version"] = json.RawMessage("2")
	fields["guard_sha256"], _ = json.Marshal(check.Next)
	expected, _ := json.Marshal(fields)
	actual, _ := json.Marshal(got)
	if !bytes.Equal(expected, actual) {
		t.Fatal("registration.json")
	}
}

func TestMigrationReviewFailClosed(t *testing.T) {
	p := reviewFixture(t)
	check := reviewRun(t, p, "", "--check")
	apply := func(code string) { reviewRun(t, p, code, "--apply", "--confirm", check.Review) }
	lock, err := p.lock(false, true)
	if err != nil {
		t.Fatal(err)
	}
	apply("RUNTIME_BUSY")
	lock.Close()
	st, err := p.read()
	if err != nil {
		t.Fatal(err)
	}
	save := func() {
		if err := p.save(st); err != nil {
			t.Fatal(err)
		}
	}
	st.Proposed = digest(nil)
	save()
	apply("RUNTIME_CONFIG_PENDING")
	st.Proposed = ""
	st.Target = "office"
	save()
	apply("RUNTIME_CONFIG_DRIFT")
	st.Target = p.target
	st.Components[admin].Pending = &release{SHA: digest(nil), Source: digest(nil), Version: "v1"}
	save()
	apply("RUNTIME_PENDING")
	st.Components[admin].Pending = nil
	st.Components[admin].Private = digest([]byte("changed"))
	save()
	apply("RUNTIME_CONFIG_DRIFT")
	st.Components[admin].Private = digest(nil)
	save()
	if err = os.Symlink(t.TempDir(), filepath.Join(p.root, "backend/migrations/link")); err != nil {
		t.Fatal(err)
	}
	apply("RUNTIME_VALIDATION_FAILED")
	reviewRun(t, p, "RUNTIME_VALIDATION_FAILED", "--check")
	profile := filepath.Join(p.root, p.profileFile())
	data, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, profile, strings.Replace(string(data), "code-only", "review-required", 1))
	apply("RUNTIME_MIGRATION_REVIEW_REQUIRED")
	writeFixture(t, profile, string(data))
	if err = os.Remove(filepath.Join(p.state, "registration.json")); err != nil {
		t.Fatal(err)
	}
	apply("RUNTIME_NOT_REGISTERED")
}
