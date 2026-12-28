package home

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestConfigureFrameworkOnly(t *testing.T) {
	fw := os.Getenv("PX_TEST_FRAMEWORK_CHECKOUT")
	if fw == "" {
		t.Skip("PX_TEST_FRAMEWORK_CHECKOUT")
	}
	p, profile := fixture(t)
	path := filepath.Join(p.root, profileFile)
	writeFixture(t, path, profile)
	p.docker = func(ctx context.Context, args ...string) (string, error) {
		switch args[0] + " " + args[1] {
		case "info --format":
			return os.Hostname()
		case "image inspect":
			return "sha256:" + digest(nil), nil
		case "container ls":
			return "", nil
		default:
			t.Fatal(args)
			return "", nil
		}
	}
	run := func(code string, args ...string) result {
		req, err := parse(args)
		if err != nil {
			t.Fatal(err)
		}
		res, err := p.apply(context.Background(), req, result{Action: req.action})
		if code != "" {
			wantCode(t, err, code)
		} else if err != nil {
			t.Fatal(err)
		}
		return res
	}
	run("", "init")
	old, err := p.read()
	if err != nil {
		t.Fatal(err)
	}
	next := "deploy/home.next.yaml"
	candidate := filepath.Join(p.root, next)
	writeFixture(t, candidate, strings.Replace(profile, "18091", "19091", 1))
	run("RUNTIME_CONFIG_SCOPE", "configure", "--apply", "--file", next)
	data := profile + "\nframework:\n  mode: local\n  root: " + fw + "\n  backend: true\n  frontend: true\n"
	writeFixture(t, candidate, data)
	file := filepath.Join(p.state, "registration.json")
	before, _ := os.ReadFile(file)
	check := run("", "configure", "--check", "--file", next)
	after, _ := os.ReadFile(file)
	if !bytes.Equal(before, after) || check.CurrentConfig != old.Config || check.NextConfig == old.Config {
		t.Fatal(check)
	}
	run("", "configure", "--apply", "--file", next)
	st, err := p.read()
	if err != nil || st.Config != check.NextConfig || st.Token != old.Token || !reflect.DeepEqual(st.Components, old.Components) || !p.Framework.enabled(admin) || !p.Framework.enabled(backend) {
		t.Fatal(err)
	}
	writeFixture(t, candidate, profile)
	// Power loss after the YAML rename and before the final registration write.
	st.Proposed = old.Config
	if err = p.save(st); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, path, profile)
	run("RUNTIME_CONFIG_PENDING", "status")
	run("", "configure", "--apply", "--file", next)
	restored, err := p.read()
	if err != nil || !reflect.DeepEqual(restored, old) {
		t.Fatal(err)
	}
	writeFixture(t, path, data)
	run("RUNTIME_CONFIG_DRIFT", "configure", "--apply", "--file", next)
}
