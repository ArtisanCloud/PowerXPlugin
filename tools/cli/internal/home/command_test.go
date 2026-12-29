package home

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestHomeCommand(t *testing.T) {
	for _, args := range [][]string{
		{"sync", "backend"}, {"configure", "--check", "--file", "deploy/home.next.yaml"}, {"init"}, {"start", "backend"}, {"start", "--create", "web-admin"}, {"update", "web-admin", "--entry", "."},
		{"status", "--entry", "./plugin", "backend"}, {"rollback", "web-admin"}, {"rollback"},
	} {
		r, err := parse(args)
		if err != nil || r.action != args[0] || r.create != strings.Contains(strings.Join(args, " "), "--create") {
			t.Errorf("%q: %v", args, err)
		}
	}
	for _, args := range [][]string{
		nil, {"sync"}, {"sync", "--create", "backend"}, {"configure", "--file", "file"}, {"configure", "--check", "--apply", "--file", "file"}, {"configure", "--apply"}, {"init", "backend"}, {"init", "--force"}, {"update"}, {"update", "--create", "backend"},
		{"status", "--create"}, {"start", "--create", "--create"}, {"status", "--entry", "/a", "--entry", "/b"},
		{"start", "backend", "web-admin"}, {"restart"}, {"status", "--entry"}, {"update", "admin"}, {"rollback", "--create"}, {"start", "--entry", "--create"},
	} {
		if _, err := parse(args); err == nil {
			t.Errorf("%q", args)
		}
	}
	for _, locale := range []string{"zh_CN.UTF-8", "en"} {
		var buf bytes.Buffer
		if e := Run(context.Background(), []string{"--help"}, &buf, locale); e != nil || !strings.Contains(buf.String(), "--create") {
			t.Fatal(e)
		}
		if e := Run(context.Background(), nil, &buf, locale); e == nil || !strings.Contains(e.Error(), Text(locale, "RUNTIME_USAGE")) {
			t.Fatal(e)
		}
	}
	for lang, entries := range catalog {
		for key := range entries {
			if Text("zh", key) == "" || Text("en", key) == "" || Text("en", key) == Text("zh", key) {
				t.Errorf("%s %s", lang, key)
			}
		}
	}
}

func TestMigrationReviewArguments(t *testing.T) {
	id := strings.Repeat("a", 64)
	for _, args := range [][]string{
		{"--target", "office", "migration", "--check"},
		{"migration", "--apply", "--confirm", id, "--target", "home"},
	} {
		r, err := parse(args)
		if err != nil || r.action != "migration" || r.target == "" || (r.mode == "--apply") != (r.confirm == id) {
			t.Fatal(args, err)
		}
	}
	for _, args := range [][]string{
		{"migration"}, {"migration", "--apply"}, {"migration", "--apply", "--confirm", "yes"},
		{"migration", "--apply", "--confirm", id, "--confirm", id},
		{"migration", "--check", "--apply", "--confirm", id},
		{"migration", "--check", "--confirm", id}, {"migration", "--check", backend},
		{"migration", "--check", "--file", "x"}, {"migration", "--check", "--force"},
		{"migration", "--apply", "--create", "--confirm", id}, {"init", "--confirm", id},
		{"status", "--check"}, {"configure", "--apply", "--file", "x", "--confirm", id},
	} {
		if _, err := parse(args); err == nil {
			t.Fatal(args)
		}
	}
}
